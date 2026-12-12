//go:build cuda && linux && amd64

package native

import (
	"context"

	"github.com/sh4869221b/yakuori/internal/inference/native/cuda"
	"github.com/sh4869221b/yakuori/internal/inference/native/model"
)

const cudaBackendPin = "yakuori/cuda-v1"

func (m *decoderModel) loadCUDA(ctx context.Context, w *model.Weights) error {
	d, err := cuda.New(ctx, w, m.info.residentCap)
	if err != nil {
		return err
	}
	m.engine, m.close = d, d.Close
	m.info.prefill.Chunk = cuda.Batch
	return nil
}
