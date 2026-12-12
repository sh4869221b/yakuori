//go:build !gpu || !linux || !amd64

package native

import (
	"context"

	"github.com/sh4869221b/yakuori/internal/inference/native/model"
)

const webGPUBackendPin = ""

func (*decoderModel) loadVulkan(context.Context, *model.Weights) error { return ErrUnsupportedBackend }
