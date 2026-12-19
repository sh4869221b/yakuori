package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/sh4869221b/yakuori/internal/adapter/genericjson"
	textadapter "github.com/sh4869221b/yakuori/internal/adapter/text"
	"github.com/sh4869221b/yakuori/internal/adapter/w3strings"
	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/contextresolve"
	"github.com/sh4869221b/yakuori/internal/glossary"
	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/localize"
	"github.com/sh4869221b/yakuori/internal/prompt"
	"github.com/sh4869221b/yakuori/internal/tm"
	"github.com/sh4869221b/yakuori/internal/unit"
	"github.com/sh4869221b/yakuori/internal/validate"
	"golang.org/x/sys/unix"
)

type selectedEngineOpener func(context.Context, string) (string, inference.Engine, error)

type requestFactory interface {
	NewRequest(context.Context, prompt.Input, inference.GenerationPolicy) (inference.GenerationRequest, error)
}

var errTranslationInput = errors.New("translation requires a bounded regular UTF-8 file")
var errRequestFactory = errors.New("selected engine cannot construct requests")

// Context, output, resolved storage and the selected-model loader have independent lifetimes.
func (command translationCommand) execute(ctx context.Context, stdout io.Writer, paths config.Paths, open selectedEngineOpener) (result localize.Result, err error) {
	return command.executeObserved(ctx, stdout, paths, open, nil, nil)
}

func (command translationCommand) executeObserved(ctx context.Context, stdout io.Writer, paths config.Paths, open selectedEngineOpener, observation *localize.AcceptanceObservation, details *AcceptanceDetails) (result localize.Result, err error) {
	return command.executeWithStoreClose(ctx, stdout, paths, open, observation, details, nil)
}

func (command translationCommand) executeWithStoreClose(ctx context.Context, stdout io.Writer, paths config.Paths, open selectedEngineOpener, observation *localize.AcceptanceObservation, details *AcceptanceDetails, closeStore func(*tm.Store) error) (result localize.Result, err error) {
	limits := config.DefaultLimits()
	var adapter localize.Adapter = textadapter.New(command.sourceLanguage, command.targetLanguage)
	switch command.format {
	case "w3strings":
		table, err := w3strings.NewForSource(command.sourceLanguage, limits)
		if err != nil {
			return result, &localize.Error{Phase: "import", Err: err}
		}
		adapter = table
	case "generic-json":
		exchange, err := genericjson.New(genericjson.Metadata{
			SourceLanguage: command.sourceLanguage, TargetLanguage: command.targetLanguage,
			GameNamespace: command.scope.GameNamespace, ArtifactNamespace: command.scope.ArtifactNamespace,
		}, limits)
		if err != nil {
			return result, &localize.Error{Phase: "import", Err: err}
		}
		adapter = exchange
	}
	selection, err := command.contextOptions.load(command.options.Output)
	if err != nil {
		return result, &localize.Error{Phase: "context", Err: err}
	}
	terms, err := command.terms.load(command.options.Output, &selection, command.termReport, details)
	if err != nil {
		return result, &localize.Error{Phase: "terminology", Err: err}
	}
	if command.reviewedPath != "" {
		bounded := limits
		bounded.ArtifactBytes = localize.ReviewFileBytes
		raw, err := readTranslationInput(command.reviewedPath, bounded)
		if err == nil {
			selection.Reviewed, err = localize.ReadReviewedTranslations(raw)
		}
		if err != nil {
			return result, &localize.Error{Phase: "review", Err: err}
		}
	}
	id, engine, err := open(ctx, command.backend)
	if err != nil {
		return result, &localize.Error{Phase: "model", Err: err}
	}
	defer func() {
		if closeErr := engine.Close(); closeErr != nil {
			err = errors.Join(err, &localize.Error{Phase: "close", Err: closeErr})
		}
	}()
	info, err := engine.Info(ctx)
	if err != nil {
		return result, &localize.Error{Phase: "profile", Err: err}
	}
	if details != nil {
		details.ModelID, details.Info = id, info
		requireResident := command.backend == "cuda" || command.backend == "webgpu" || command.backend == "rocm"
		if id != details.ExpectedModelID || info.ModelSHA256 != details.ExpectedModelSHA256 || info.RequestedBackend != command.backend || info.Backend != command.backend || requireResident && (!info.ResidentActive || info.ResidentContextCap <= 0) {
			return result, &localize.Error{Phase: "profile", Err: errors.New("acceptance model or backend mismatch")}
		}
	}
	core, profile, err := command.prepareCore(ctx, id, engine, info, &selection, terms, details)
	if err != nil {
		return result, err
	}
	if command.reviewTemplate {
		raw, err := readBoundedInput(command.options.Source, limits)
		if err != nil {
			return result, &localize.Error{Phase: "input", Err: err}
		}
		data, err := core.ReviewTemplate(ctx, raw, adapter, profile, command.scope, selection)
		if err == nil {
			err = publishPrivateDocument(ctx, command.options.Output, data, ".review-template-*")
		}
		if err != nil {
			return result, &localize.Error{Phase: "review_template", Err: err}
		}
		return result, nil
	}
	store, err := openTranslationTM(ctx, paths, true)
	if err != nil {
		return result, &localize.Error{Phase: "tm_open", Err: err}
	}
	defer func() {
		if closeStore == nil {
			closeStore = (*tm.Store).Close
		}
		if closeErr := closeStore(store); closeErr != nil {
			err = errors.Join(err, &localize.Error{Phase: "close", Err: closeErr})
		}
	}()
	if observation != nil {
		core = core.WithAcceptanceObservation(observation)
	}
	if command.action == "localize" {
		return core.FileWithTMContext(ctx, command.options, adapter, profile, store, command.scope, selection)
	}
	input, err := readTranslationInput(command.options.Source, limits)
	if err != nil {
		return result, &localize.Error{Phase: "input", Err: err}
	}
	return core.TextWithTMContext(ctx, input, adapter, profile, store, command.scope, selection, stdout)
}

func readTranslationInput(path string, limits config.Limits) (raw []byte, err error) {
	raw, err = readBoundedInput(path, limits)
	if err == nil && !utf8.Valid(raw) {
		return nil, errTranslationInput
	}
	return raw, err
}

func readBoundedInput(path string, limits config.Limits) (raw []byte, err error) {
	// O_NONBLOCK prevents a swapped FIFO from blocking between pathname lookup and fstat.
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errTranslationInput
	}
	raw, err = io.ReadAll(io.LimitReader(file, int64(limits.ArtifactBytes)+1))
	if err != nil {
		return nil, err
	}
	if err := limits.CheckArtifactBytes(len(raw)); err != nil {
		return nil, err
	}
	return raw, nil
}

// prepareCore is shared by one-shot translations and a complete batch run.
// The caller owns the engine, store and the immutable terminology snapshot.
func (command translationCommand) prepareCore(ctx context.Context, id string, engine inference.Engine, info inference.ModelInfo, selection *localize.ContextPackOptions, terms glossary.Glossary, details *AcceptanceDetails) (localize.Core, validate.Profile, error) {
	limits := config.DefaultLimits()
	factory, ok := engine.(requestFactory)
	if !ok {
		return localize.Core{}, validate.Profile{}, &localize.Error{Phase: "profile", Err: errRequestFactory}
	}
	policy, err := inference.NewGenerationPolicy(inference.PolicySchemaV1, limits.MaxOutputTokens, limits.RequestTimeout)
	if err != nil {
		return localize.Core{}, validate.Profile{}, &localize.Error{Phase: "profile", Err: err}
	}
	build := func(ctx context.Context, _ unit.UnitID, input localize.RequestInput) (inference.GenerationRequest, error) {
		r, err := factory.NewRequest(ctx, prompt.Input{
			SourceLanguage: command.sourceLanguage, TargetLanguage: command.targetLanguage,
			Text: input.Text, Terms: input.Terms, ResolvedContext: input.ResolvedContext,
		}, policy)
		if err == nil && !input.ResolvedContext.Empty() && len(r.TokenIDs()) > selection.Budget.MaxTokens {
			return inference.GenerationRequest{}, contextresolve.ErrTokenLimit
		}
		return r, err
	}
	if selection.Pack != nil {
		if err := bindTranslationContext(selection, engine, info, policy, build); err != nil {
			return localize.Core{}, validate.Profile{}, &localize.Error{Phase: "context", Err: err}
		}
	}
	request, err := build(ctx, unit.UnitID{}, localize.RequestInput{})
	if err != nil {
		return localize.Core{}, validate.Profile{}, &localize.Error{Phase: "profile", Err: err}
	}
	profile, err := localize.NewCanonicalInferenceProfile(info, request, localize.InferenceProfileInput{
		ModelID: id, Glossary: validate.GlossaryInput(terms), Limits: limits,
	})
	if err != nil {
		return localize.Core{}, validate.Profile{}, &localize.Error{Phase: "profile", Err: err}
	}
	if details != nil {
		details.Profile = profile.Digest()
		details.Policy = request.Policy()
	}
	core := localize.NewCore(localize.NewGlossaryInferenceEngine(engine, build))
	return core, profile, nil
}

func openTranslationTM(ctx context.Context, paths config.Paths, create bool) (*tm.Store, error) {
	limits := config.DefaultLimits()
	var err error
	path := config.ResolveStoragePaths(paths).TMFile
	var store *tm.Store
	_, statErr := os.Lstat(path)
	switch {
	case create && errors.Is(statErr, os.ErrNotExist):
		if err = os.MkdirAll(filepath.Dir(path), 0700); err == nil {
			store, err = tm.Create(ctx, path, limits)
		}
	case statErr != nil:
		err = statErr
	default:
		store, err = tm.Open(ctx, path, limits)
	}
	return store, err
}
