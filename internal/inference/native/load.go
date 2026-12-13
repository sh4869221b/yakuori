package native

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"

	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/modelbundle"
	"github.com/sh4869221b/yakuori/internal/prompt"
)

type modelConfig struct {
	path, backend, quant string
	contextTokens        int
	expectedSHA256       [32]byte
	checkSHA256          bool
	snapshotDir          string
}

func open(ctx context.Context, config modelConfig, load loaders) (engine *Engine, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if config.quant != "int4" {
		return nil, ErrUnsupportedQuant
	}
	if config.backend != "cpu" && config.backend != "cuda" && config.backend != "webgpu" && config.backend != "rocm" {
		return nil, fmt.Errorf("%w: requested %q; choose cpu, cuda, webgpu or rocm", ErrUnsupportedBackend, config.backend)
	}
	path, digest, err := snapshotModel(ctx, config.path, config.snapshotDir, config.checkSHA256)
	if err != nil {
		return nil, fmt.Errorf("read model identity: %w", err)
	}
	var model modelBackend
	modelPath, bundleDir := path, ""
	defer func() {
		// Linux mappings remain valid after unlink; neither loader can reopen the
		// caller's mutable path once the private snapshot has been created.
		err = errors.Join(err, os.Remove(path))
		if bundleDir != "" {
			err = errors.Join(err, os.RemoveAll(bundleDir))
		}
		if err != nil {
			if model != nil {
				err = errors.Join(err, model.Close())
			}
			engine = nil
		}
	}()
	if config.checkSHA256 && digest != config.expectedSHA256 {
		return nil, fmt.Errorf("model SHA-256 mismatch: expected %x, got %x", config.expectedSHA256, digest)
	}
	bundled, err := modelbundle.Is(path)
	if err != nil {
		return nil, fmt.Errorf("read model format: %w", err)
	}
	if bundled {
		bundleDir, err = modelbundle.Unpack(ctx, path, config.snapshotDir)
		if err != nil {
			return nil, fmt.Errorf("read PLaMo model snapshot: %w", err)
		}
		modelPath = bundleDir
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	options := loadOptions{Backend: config.backend, Quant: config.quant}
	var gpuPin, rocmPin, decodePath string
	var residencyErr error
	switch config.backend {
	case "cuda":
		residencyErr = ErrCUDAResidency
	case "webgpu":
		residencyErr, gpuPin, decodePath = ErrWebGPUResidency, webGPUBackendPin, "vulkan-resident"
	case "rocm":
		residencyErr, rocmPin, decodePath = ErrROCmResidency, rocmBackendPin, "rocm-resident"
	}
	if residencyErr != nil {
		options.ResidentContext = config.contextTokens
	}
	model, err = load.model(modelPath, options)
	if err != nil {
		return nil, fmt.Errorf("load %s model: %w", config.backend, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info := model.details()
	backend, quant := info.backend, info.quant
	if backend != config.backend {
		return nil, fmt.Errorf("%w: requested %s, effective %s", ErrUnsupportedBackend, config.backend, backend)
	}
	if quant == "" || (info.modelType != "plamo3" && quant != config.quant) {
		return nil, ErrUnsupportedQuant
	}
	residentActive, residentCap, residentDecline := info.residentActive, info.residentCap, info.residentDecline
	if residencyErr != nil && (!residentActive || residentCap <= 0 || residentDecline != "") {
		return nil, fmt.Errorf("%w: active=%t cap=%d decline=%s", residencyErr, residentActive, residentCap, residentDecline)
	}
	if decodePath != "" && (info.kvPrecision != "f32" || info.decodePath != decodePath || info.gpuName == "") {
		return nil, residencyErr
	}
	modelContext := info.contextTokens
	if modelContext <= 0 {
		return nil, ErrUnknownContext
	}
	contextTokens := modelContext
	if config.contextTokens > 0 {
		contextTokens = min(contextTokens, config.contextTokens)
	}
	if residencyErr != nil {
		contextTokens = min(contextTokens, residentCap)
	}
	tok, err := load.tokenizer(modelPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDeclinedTokenizer, err)
	}
	source := tok.ChatTemplate()
	plamo := info.modelType == "plamo3"
	var currentPFML bool
	if plamo {
		var known bool
		currentPFML, known = plamoTemplate(source, bundled)
		if !known {
			return nil, ErrUnknownTemplate
		}
	} else if bundled || (source != qwenChatTemplate && source != indexChatTemplate) {
		return nil, ErrUnknownTemplate
	}
	stops := []string{"<|im_end|>"}
	if plamo {
		stops = []string{"<|plamo:bos|>", "<|plamo:tag|>"}
	}
	stopIDs := make([]int, len(stops))
	for i, stop := range stops {
		id, ok := tok.ControlID(stop)
		if !ok {
			return nil, ErrUnknownStop
		}
		stopIDs[i] = id
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	promptIdentity, prefix := prompt.PlainIdentity(), ""
	if source == indexChatTemplate {
		promptIdentity, prefix = prompt.IndexIdentity(), disabledThinkingPrefix
	}
	family := "chatml"
	controls := []string{"<|im_start|>"}
	if source == indexChatTemplate {
		controls = append(controls, "<think>", "</think>")
	}
	if plamo {
		promptIdentity = prompt.Plamo3Identity()
		family = plamo3Family
		controls = []string{"<|plamo:key|>", "<|plamo:val|>", "<|plamo:msg|>", "<|plamo:index|>", "<|plamo:item|>"}
	}
	for _, piece := range controls {
		if _, ok := tok.ControlID(piece); !ok {
			return nil, ErrUnknownTemplate
		}
	}
	kvPrecision := info.kvPrecision
	if backend == "cpu" {
		kvPrecision = "not-applicable"
	}
	return &Engine{
		model: model, tokenizer: tok, stopIDs: stopIDs, currentPFML: currentPFML,
		info: inference.ModelInfo{
			WebGPUBackendPin: gpuPin, ROCmBackendPin: rocmPin, DecodePath: info.decodePath, GPUName: info.gpuName, GPUDriver: info.gpuDriver,
			BackendPin: backendPin, CUDABackendPin: cudaBackendPin, RequestedBackend: config.backend, Backend: backend, ComputeQuant: quant,
			ModelSHA256: digest, ContextTokens: contextTokens, PolicySchema: inference.PolicySchemaV1,
			ModelContextTokens: modelContext, ConfiguredContextTokens: config.contextTokens,
			ResidentActive: residentActive, ResidentContextCap: residentCap, ResidentDecline: residentDecline, KVPrecision: kvPrecision,
			Template:  inference.TemplateIdentity{Family: family, Source: source, RendererVersion: backendPin},
			Tokenizer: inference.TokenizerIdentity{ModelSHA256: digest, BackendPin: backendPin},
			Prefill:   info.prefill,
			Prompt:    promptIdentity, Thinking: inference.ThinkingDisabled, DisabledThinkingPrefix: prefix,
		},
	}, nil
}

// A 31B snapshot spans many GiB. Observe cancellation between reads while
// retaining the digest of the bytes actually copied into the private file.
type snapshotReader struct {
	ctx  context.Context
	file *os.File
}

func (r snapshotReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(p)
}

func snapshotModel(ctx context.Context, path, dir string, noFollow bool) (snapshot string, digest [32]byte, err error) {
	flags := os.O_RDONLY | unix.O_NONBLOCK
	if noFollow {
		flags |= unix.O_NOFOLLOW
	}
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return "", digest, err
	}
	defer func() {
		err = errors.Join(err, f.Close())
		if err != nil && snapshot != "" {
			err = errors.Join(err, os.Remove(snapshot))
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return "", digest, err
	}
	if !info.Mode().IsRegular() {
		return "", digest, errors.New("model must be a regular file")
	}
	copyFile, err := os.CreateTemp(dir, "yakuori-model-*.gguf")
	if err != nil {
		return "", digest, err
	}
	snapshot = copyFile.Name()
	defer func() { err = errors.Join(err, copyFile.Close()) }()
	h := sha256.New()
	if _, err = io.CopyBuffer(io.MultiWriter(copyFile, h), snapshotReader{ctx, f}, make([]byte, 128<<10)); err != nil {
		return snapshot, digest, err
	}
	if err = copyFile.Chmod(0400); err != nil {
		return snapshot, digest, err
	}
	copy(digest[:], h.Sum(nil))
	return snapshot, digest, nil
}
