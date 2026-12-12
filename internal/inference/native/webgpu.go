//go:build gpu && linux && amd64

package native

import (
	"context"

	"github.com/sh4869221b/yakuori/internal/inference/native/model"
	"github.com/sh4869221b/yakuori/internal/inference/native/vulkan"
)

// Keep the existing webgpu selector and TM field while running Vulkan directly.
const webGPUBackendPin = "yakuori/vulkan-v1"

func (m *decoderModel) loadVulkan(ctx context.Context, w *model.Weights) error {
	d, err := vulkan.New(ctx, w, m.info.residentCap)
	if err != nil {
		return err
	}
	m.engine, m.close = d, d.Close
	m.info.gpuName, m.info.gpuDriver = d.Name, d.Driver
	m.info.decodePath = "vulkan-resident"
	m.info.prefill.Chunk = vulkan.Batch
	return nil
}
