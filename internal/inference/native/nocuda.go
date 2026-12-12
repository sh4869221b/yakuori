//go:build !cuda || !linux || !amd64

package native

import (
	"context"

	"github.com/sh4869221b/yakuori/internal/inference/native/model"
)

const cudaBackendPin = ""

func (*decoderModel) loadCUDA(context.Context, *model.Weights) error { return ErrUnsupportedBackend }
