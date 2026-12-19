//go:build rocm && linux && amd64

package rocm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"unsafe"

	"github.com/sh4869221b/yakuori/internal/inference/native/internal/resident"
	"github.com/sh4869221b/yakuori/internal/inference/native/model"
)

const Batch = 128

// Match the projection tiles and decode workgroup size in kernels.hip.
const (
	projectWidth  = 32
	tileRows      = 4
	tileTokens    = 16
	decodeThreads = 1024
)

// Each shape is captured once. No prompt data or KV state is part of the key.
type pass struct {
	count       int
	final, pick bool
}

type control struct {
	position int32
	ids      [Batch]int32
}

// Control is copied to the module before the first kernel. The selection
// kernel writes its winners directly to the mapped host allocation.
type exchange struct {
	control
	choices [resident.BlockWidth]struct {
		score float32
		index int32
	}
}

type Device struct {
	io *exchange
	*resident.Device
	Driver string
}

type driver struct {
	*hipAPI
	name           string
	stream, module handle
	kernels        map[string]handle
	buffers        []uint64
	input          uint64
	io             *exchange
	choices        uint64
	graphs         map[pass]handle
}

func New(ctx context.Context, w *model.Weights, capacity int) (*Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	api, err := loadHIP()
	if err != nil {
		return nil, err
	}
	h := &driver{hipAPI: api, kernels: make(map[string]handle), graphs: make(map[pass]handle)}
	var count, version int32
	if err := h.check("device count", h.GetDeviceCount(&count)); err != nil {
		return nil, err
	}
	if count != 1 {
		return nil, fmt.Errorf("ROCm requires one visible GPU, found %d", count)
	}
	var name [256]byte
	if err := h.check("device name", h.DeviceGetName(&name[0], int32(len(name)), 0)); err != nil {
		return nil, err
	}
	h.name = string(bytes.TrimRight(name[:], "\x00"))
	if err := h.check("driver version", h.DriverGetVersion(&version)); err != nil {
		return nil, err
	}
	code, err := compile()
	if err != nil {
		return nil, err
	}
	if err := h.init(code); err != nil {
		return nil, errors.Join(err, h.Close())
	}
	d, err := resident.New(ctx, w, capacity, h)
	if err != nil {
		return nil, err
	}
	return &Device{Device: d, io: h.io, Driver: fmt.Sprintf("HIP %d", version)}, nil
}

// ForwardToken reads one winner per workgroup after the stream drains.
func (d *Device) ForwardToken(ctx context.Context, ids []int, pos int) (int, error) {
	if err := d.Run(ctx, ids, pos, false); err != nil {
		return 0, err
	}
	best := int32(-1)
	peak := float32(math.Inf(-1))
	for _, c := range d.io.choices[:] {
		if c.score > peak || c.score == peak && c.index < best {
			best, peak = c.index, c.score
		}
	}
	if best < 0 || math.IsInf(float64(peak), 1) {
		return 0, errors.New("invalid decoder logits")
	}
	return int(best), nil
}

func (h *driver) init(code []byte) error {
	if err := h.check("create stream", h.StreamCreateWithFlags(&h.stream, hipStreamNonBlocking)); err != nil {
		return err
	}
	if err := h.check("load module", h.ModuleLoadData(&h.module, &code[0])); err != nil {
		return err
	}
	var size uintptr
	if err := h.check("find input", h.ModuleGetGlobal(&h.input, &size, h.module, "control")); err != nil {
		return err
	}
	if size != unsafe.Sizeof(control{}) {
		return fmt.Errorf("HIP input: got %d bytes, want %d", size, unsafe.Sizeof(control{}))
	}
	if err := h.check("allocate graph input", h.HostMalloc(&h.io, unsafe.Sizeof(exchange{}), hipHostMallocMapped)); err != nil {
		return err
	}
	if err := h.check("map graph output", h.HostGetDevicePointer(&h.choices, h.io, 0)); err != nil {
		return err
	}
	h.choices += uint64(unsafe.Offsetof(exchange{}.choices))
	names := append(resident.Kernels[:], "select_token", "project_prefill", "residual_norm", "attend_decode",
		"delta_prepare", "delta_scan", "delta_norm")
	for _, name := range names {
		var f handle
		if err := h.check(name, h.ModuleGetFunction(&f, h.module, name)); err != nil {
			return err
		}
		h.kernels[name] = f
	}
	return nil
}

func (h *driver) Name() string { return h.name }

func (h *driver) Alloc(_ context.Context, size int, initial []byte) (uint64, error) {
	var ptr uint64
	if err := h.check("allocate buffer", h.Malloc(&ptr, uintptr(size))); err != nil {
		return 0, err
	}
	h.buffers = append(h.buffers, ptr)
	if len(initial) != 0 {
		if err := h.check("upload tensor", h.MemcpyHtoD(ptr, &initial[0], uintptr(len(initial)))); err != nil {
			return 0, err
		}
	}
	return ptr, nil
}

func (h *driver) Read(_ context.Context, src uint64, dst []float32) error {
	return h.check("read logits", h.MemcpyDtoH(&dst[0], src, uintptr(len(dst))*4))
}

func (h *driver) Launch(_ context.Context, name string, x, y, z int, args []resident.Arg) error {
	threads := uint32(resident.BlockWidth)
	params := make([]unsafe.Pointer, len(args), len(args)+1)
	for i, arg := range args {
		params[i] = arg.Pointer
	}
	if name == "select_token" {
		params = append(params, unsafe.Pointer(&h.choices))
	} else if name == "attend" && y == 1 {
		// With a single query there are only as many blocks as heads.
		// Use extra waves to score more cached keys in parallel.
		name = "attend_decode"
		threads = decodeThreads
	} else if name == "project" {
		// A single wave projects one row in decode or a tile in prefill.
		threads = projectWidth
		x *= resident.BlockWidth / projectWidth
		if y > 1 {
			name = "project_prefill"
			x = (x + tileRows - 1) / tileRows
			count := int32(y)
			params = append(params, unsafe.Pointer(&count))
			y = (y + tileTokens - 1) / tileTokens
		}
	}
	return h.check(name, h.ModuleLaunchKernel(h.kernels[name], uint32(x), uint32(y), uint32(z),
		threads, 1, 1, 0, h.stream, &params[0], nil))
}

func (*driver) BatchSize() int { return Batch }

func (h *driver) Submit(ctx context.Context, ids []int, pos int, final, pick bool, record func() error) error {
	key := pass{len(ids), final, pick}
	graph := h.graphs[key]
	if graph == 0 {
		// Relaxed capture allows the goroutine to move between OS threads.
		if err := h.check("begin capture", h.StreamBeginCapture(h.stream, hipStreamCaptureModeRelaxed)); err != nil {
			return err
		}
		// The pinned source is only updated after the preceding stream has drained.
		err := h.check("capture input", h.MemcpyHtoDAsync(h.input, &h.io.control, unsafe.Sizeof(control{}), h.stream))
		if err == nil {
			err = record()
		}
		var captured handle
		err = errors.Join(err, h.check("end capture", h.StreamEndCapture(h.stream, &captured)))
		if err == nil {
			err = h.check("instantiate graph", h.GraphInstantiateWithFlags(&graph, captured, 0))
		}
		if captured != 0 {
			err = errors.Join(err, h.check("destroy graph", h.GraphDestroy(captured)))
		}
		if err != nil {
			if graph != 0 {
				err = errors.Join(err, h.check("destroy executable", h.GraphExecDestroy(graph)))
			}
			return err
		}
		h.graphs[key] = graph
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	h.io.position = int32(pos)
	for i, id := range ids {
		h.io.ids[i] = int32(id)
	}
	return h.check("launch graph", h.GraphLaunch(graph, h.stream))
}

func (h *driver) Synchronize(context.Context) error {
	return h.check("synchronize stream", h.StreamSynchronize(h.stream))
}

func (h *driver) Close() error {
	var err error
	if h.stream != 0 {
		err = h.Synchronize(context.Background())
	}
	for _, graph := range h.graphs {
		err = errors.Join(err, h.check("destroy executable", h.GraphExecDestroy(graph)))
	}
	if h.io != nil {
		err = errors.Join(err, h.check("free input", h.HostFree(h.io)))
	}
	for _, ptr := range h.buffers {
		err = errors.Join(err, h.check("free buffer", h.Free(ptr)))
	}
	if h.module != 0 {
		err = errors.Join(err, h.check("unload module", h.ModuleUnload(h.module)))
	}
	if h.stream != 0 {
		err = errors.Join(err, h.check("destroy stream", h.StreamDestroy(h.stream)))
	}
	return err
}
