//go:build cuda && linux && amd64

// Package cuda runs the native translation model with device-resident weights and caches.
package cuda

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"unsafe"

	"github.com/eitamring/gocudrv/cuda"
	"github.com/sh4869221b/yakuori/internal/inference/native/internal/resident"
	"github.com/sh4869221b/yakuori/internal/inference/native/model"
)

//go:generate clang++ -x cuda --cuda-device-only --cuda-gpu-arch=sm_52 -Xclang -target-feature -Xclang +ptx60 -nocudainc -nocudalib -O3 -S ../internal/resident/kernels.cu -o kernels.ptx

//go:embed kernels.ptx
var kernelsPTX []byte

// Batch is the largest prefill chunk evaluated in one submission.
const Batch = resident.Batch

// Device belongs to one engine. The engine serializes Forward and Close.
type Device = resident.Device

type cudaDriver struct {
	context *cuda.Context
	stream  *cuda.Stream
	module  *cuda.Module
	kernels map[string]*cuda.Function
	buffers map[uint64]*cuda.Buffer[byte]
	name    string
}

// New loads all model tensors and a context-sized cache on CUDA device zero.
func New(ctx context.Context, w *model.Weights, capacity int) (*Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if capacity <= 0 || w.Config.MaxPositions <= 0 {
		return nil, errors.New("CUDA context capacity must be positive")
	}
	if w.Config.SSMHeadDim > resident.BlockWidth {
		return nil, fmt.Errorf("CUDA recurrent head dimension %d exceeds %d", w.Config.SSMHeadDim, resident.BlockWidth)
	}
	d, err := openDriver()
	if err != nil {
		return nil, err
	}
	return resident.New(ctx, w, capacity, d)
}

func openDriver() (_ *cudaDriver, err error) {
	if err := cuda.Init(); err != nil {
		return nil, fmt.Errorf("initialize CUDA driver: %w", err)
	}
	adapter, err := cuda.GetDevice(0)
	if err != nil {
		return nil, fmt.Errorf("select CUDA device: %w", err)
	}
	name, err := adapter.Name()
	if err != nil {
		return nil, err
	}
	primary, err := adapter.Primary()
	if err != nil {
		return nil, err
	}
	d := &cudaDriver{
		context: primary, name: name,
		kernels: make(map[string]*cuda.Function, len(resident.Kernels)),
		buffers: make(map[uint64]*cuda.Buffer[byte]),
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, d.Close())
		}
	}()
	if d.stream, err = primary.NewStream(); err != nil {
		return nil, err
	}
	if d.module, err = primary.LoadModule(kernelsPTX); err != nil {
		return nil, fmt.Errorf("load native CUDA kernels: %w", err)
	}
	for _, name := range append(resident.Kernels[:], "attention_scores", "store_kv", "add_residual") {
		if d.kernels[name], err = d.module.Function(name); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (d *cudaDriver) Name() string { return d.name }

func (d *cudaDriver) Alloc(ctx context.Context, size int, initial []byte) (uint64, error) {
	buffer, err := cuda.Alloc[byte](d.context, size)
	if err != nil {
		return 0, fmt.Errorf("allocate resident CUDA buffer: %w", err)
	}
	ptr := uint64(buffer.DevicePtr())
	d.buffers[ptr] = buffer
	if initial != nil {
		if err := buffer.CopyFrom(ctx, initial); err != nil {
			return 0, fmt.Errorf("upload resident CUDA tensor: %w", err)
		}
	}
	return ptr, nil
}

func (d *cudaDriver) Read(ctx context.Context, src uint64, dst []float32) error {
	bytes := unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(dst))), 4*len(dst))
	return d.buffers[src].CopyTo(ctx, bytes)
}

func (d *cudaDriver) Synchronize(ctx context.Context) error {
	return d.stream.Synchronize(ctx)
}

func (d *cudaDriver) Close() error {
	var err error
	if d.stream != nil {
		err = d.Synchronize(context.Background())
	}
	for _, buffer := range d.buffers {
		err = errors.Join(err, buffer.Close())
	}
	if d.module != nil {
		err = errors.Join(err, d.module.Close())
	}
	if d.stream != nil {
		err = errors.Join(err, d.stream.Close())
	}
	return errors.Join(err, d.context.Close())
}
