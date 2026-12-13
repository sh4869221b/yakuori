//go:build cuda && linux && amd64

package cuda

import (
	"context"
	"fmt"

	"github.com/eitamring/gocudrv/cuda"
	"github.com/sh4869221b/yakuori/internal/inference/native/internal/resident"
)

func (d *cudaDriver) Launch(ctx context.Context, name string, x, y, z int, args []resident.Arg) error {
	grid := cuda.LaunchConfig{
		GridX: uint32(x), GridY: uint32(y), GridZ: uint32(z),
		BlockX: resident.BlockWidth, BlockY: 1, BlockZ: 1,
	}
	kernelArgs := make([]cuda.KernelArg, len(args))
	for i, arg := range args {
		kernelArgs[i] = cuda.ArgRaw(arg.Pointer, arg.Size)
	}
	if err := d.kernels[name].LaunchOn(ctx, d.stream, grid, kernelArgs...); err != nil {
		return fmt.Errorf("CUDA %s: %w", name, err)
	}
	return nil
}
