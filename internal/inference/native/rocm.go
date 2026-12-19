//go:build rocm && linux && amd64

package native

import (
	"context"

	"github.com/sh4869221b/yakuori/internal/inference/native/model"
	"github.com/sh4869221b/yakuori/internal/inference/native/rocm"
)

const rocmBackendPin = "yakuori/rocm-v3"

func (m *decoderModel) loadROCm(ctx context.Context, w *model.Weights) error {
	d, err := rocm.New(ctx, w, m.info.residentCap)
	if err != nil {
		return err
	}
	m.engine, m.close = d, d.Close
	m.info.gpuName, m.info.gpuDriver = d.Name(), d.Driver
	m.info.decodePath = "rocm-resident"
	m.info.prefill.Chunk = rocm.Batch
	return nil
}
