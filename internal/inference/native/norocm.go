//go:build !rocm || !linux || !amd64

package native

import (
	"context"

	"github.com/sh4869221b/yakuori/internal/inference/native/model"
)

const rocmBackendPin = ""

func (*decoderModel) loadROCm(context.Context, *model.Weights) error { return ErrUnsupportedBackend }
