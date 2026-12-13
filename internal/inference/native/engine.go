package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/inference/native/tokenizer"
)

const backendPin = "yakuori/native-v1"

var (
	ErrClosed             = errors.New("inference engine is closed")
	ErrForeignRequest     = errors.New("request belongs to another model, tokenizer, or template")
	ErrUnsupportedQuant   = errors.New("unsupported compute quantization")
	ErrUnsupportedBackend = errors.New("unsupported effective backend")
	ErrInvalidContext     = errors.New("context tokens must be positive")
	ErrCUDAResidency      = errors.New("unsupported resident CUDA")
	ErrROCmResidency      = errors.New("unsupported AMD ROCm residency")
	ErrWebGPUResidency    = errors.New("unsupported AMD Vulkan residency")
	ErrUnknownContext     = errors.New("unknown model context")
	ErrDeclinedTokenizer  = errors.New("tokenizer declined model")
	ErrUnknownTemplate    = errors.New("unknown chat template")
	ErrUnknownStop        = errors.New("unresolved template stop token")
	ErrBusy               = errors.New("inference engine is busy")
	ErrContextLimit       = errors.New("generation exceeds model context")
	ErrInvalidOutput      = errors.New("invalid generation output")
)

type modelBackend interface {
	details() backendInfo
	Close() error
	generate(context.Context, generationInput) tokenStream
}

type backendInfo struct {
	modelType, backend, quant      string
	contextTokens, residentCap     int
	residentActive                 bool
	residentDecline, kvPrecision   string
	gpuName, gpuDriver, decodePath string
	prefill                        inference.PrefillPolicy
}

type loadOptions struct {
	Backend, Quant  string
	ResidentContext int
}

type requestTokenizer interface {
	ChatTemplate() string
	ControlID(string) (int, bool)
	EncodeSegments([]tokenizer.Segment, bool) ([]int, error)
	Decode([]int) (string, error)
}

type loaders struct {
	model     func(string, loadOptions) (modelBackend, error)
	tokenizer func(string) (requestTokenizer, error)
}

type Engine struct {
	mu           sync.Mutex
	tokenizerMu  sync.Mutex
	model        modelBackend
	tokenizer    requestTokenizer
	info         inference.ModelInfo
	stopIDs      []int
	currentPFML  bool
	closing      bool
	closeDone    chan struct{}
	closeErr     error
	activeCancel context.CancelFunc
	activeDone   chan struct{}
}

type Options struct {
	Backend             string
	ComputeQuant        string
	ContextTokens       int
	ExpectedModelSHA256 *[32]byte
	SnapshotDir         string
}

func Open(ctx context.Context, modelPath, computeQuant string) (*Engine, error) {
	return open(ctx, modelConfig{path: modelPath, backend: "cpu", quant: computeQuant}, defaultLoaders(ctx))
}

func OpenWithOptions(ctx context.Context, modelPath string, options Options) (*Engine, error) {
	config := modelConfig{
		path: modelPath, backend: options.Backend, quant: options.ComputeQuant,
		contextTokens: options.ContextTokens, snapshotDir: options.SnapshotDir,
	}
	if options.ExpectedModelSHA256 != nil {
		config.expectedSHA256 = *options.ExpectedModelSHA256
		config.checkSHA256 = true
	}
	if options.ContextTokens <= 0 {
		return nil, ErrInvalidContext
	}
	if options.Backend == "cuda" && cudaBackendPin == "" {
		return nil, fmt.Errorf("%w: CUDA backend not built in; build with -tags cuda on linux/amd64", ErrUnsupportedBackend)
	}
	if options.Backend == "rocm" && rocmBackendPin == "" {
		return nil, fmt.Errorf("%w: ROCm backend not built in; build with -tags rocm on linux/amd64", ErrUnsupportedBackend)
	}
	if options.Backend == "webgpu" && webGPUBackendPin == "" {
		return nil, fmt.Errorf("%w: WebGPU backend not built in; build with -tags gpu on linux/amd64", ErrUnsupportedBackend)
	}
	return open(ctx, config, defaultLoaders(ctx))
}

func defaultLoaders(ctx context.Context) loaders {
	return loaders{
		model: func(path string, options loadOptions) (modelBackend, error) {
			return loadModel(ctx, path, options)
		},
		tokenizer: func(path string) (requestTokenizer, error) {
			info, err := os.Stat(path)
			if err != nil {
				return nil, err
			}
			if info.IsDir() {
				return tokenizer.Load(path)
			}
			return tokenizer.LoadGGUF(path)
		},
	}
}

func (e *Engine) Info(ctx context.Context) (inference.ModelInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return inference.ModelInfo{}, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return inference.ModelInfo{}, err
	}
	return e.info, nil
}

func (e *Engine) identity() inference.RequestIdentity {
	return inference.RequestIdentity{
		ModelSHA256: e.info.ModelSHA256, Tokenizer: e.info.Tokenizer,
		Template: e.info.Template, PromptSchema: e.info.Prompt.Schema,
		Prompt: e.info.Prompt, Thinking: e.info.Thinking, DisabledThinkingPrefix: e.info.DisabledThinkingPrefix,
	}
}

var _ inference.Engine = (*Engine)(nil)
