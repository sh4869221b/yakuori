package native

import (
	"context"
	"errors"
	"fmt"

	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/inference/native/model"
)

type generationInput struct {
	ids, stops []int
	max        int
}

type generationState struct {
	budget  int
	clamped bool
	err     error
}

type tokenStream struct {
	tokens  <-chan int
	outcome func() generationState
}

type decoderModel struct {
	info   backendInfo
	engine model.Forwarder
	close  func() error
}

func (m *decoderModel) details() backendInfo { return m.info }
func (m *decoderModel) Close() error         { return m.close() }

func loadModel(ctx context.Context, path string, opts loadOptions) (modelBackend, error) {
	w, err := model.Load(ctx, path)
	if err != nil {
		return nil, err
	}
	m := &decoderModel{info: backendInfo{
		modelType: w.Config.ModelType, contextTokens: w.Config.MaxPositions,
		backend: opts.Backend, quant: opts.Quant,
		prefill: inference.PrefillPolicy{Path: opts.Backend, Fast: "off"},
	}}
	// The int4 option selects how to quantize floating point weights. PLaMo
	// GGUFs retain the original K blocks. Report the main feed-forward
	// projection type, which varies with the distribution.
	if w.Config.ModelType == "plamo3" {
		m.info.quant = w.Layers[0].GateUp.Kind().String()
	}
	if opts.Backend == "cpu" {
		m.info.prefill.Batched, m.info.prefill.BatchedCapability, m.info.prefill.Chunk = true, true, model.CPUChunk
		m.engine, m.close = model.NewCPU(w), w.Close
		return m, nil
	}
	m.info.residentCap = min(opts.ResidentContext, w.Config.MaxPositions)
	switch opts.Backend {
	case "webgpu":
		if err = m.loadVulkan(ctx, w); err != nil {
			err = fmt.Errorf("%w: %w", ErrWebGPUResidency, err)
		}
	case "rocm":
		if err = m.loadROCm(ctx, w); err != nil {
			err = fmt.Errorf("%w: %w", ErrROCmResidency, err)
		}
	case "cuda":
		if err = m.loadCUDA(ctx, w); err != nil {
			err = fmt.Errorf("%w: %w", ErrCUDAResidency, err)
		}
	default:
		err = ErrUnsupportedBackend
	}
	// A resident device owns its weights. Release the CPU mapping as soon
	// as the upload has completed, before any generation can start.
	if err = errors.Join(err, w.Close()); err != nil {
		if m.close != nil {
			err = errors.Join(err, m.close())
		}
		return nil, err
	}
	m.info.residentActive, m.info.kvPrecision = true, "f32"
	m.info.prefill.Batched, m.info.prefill.BatchedCapability = true, true
	return m, nil
}

func (m *decoderModel) generate(ctx context.Context, input generationInput) tokenStream {
	tokens := make(chan int)
	state := generationState{budget: input.max}
	go func() {
		defer close(tokens)
		state.err = model.Greedy(ctx, m.engine, input.ids, input.max, input.stops, func(id int) {
			select {
			case tokens <- id:
			case <-ctx.Done():
			}
		})
	}()
	return tokenStream{tokens: tokens, outcome: func() generationState { return state }}
}
