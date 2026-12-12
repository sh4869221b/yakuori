//go:build cuda && linux && amd64

// Package cuda runs the native translation model with device-resident weights and caches.
package cuda

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"unsafe"

	"github.com/eitamring/gocudrv/cuda"
	"github.com/eitamring/gocudrv/cudasys"
	"github.com/sh4869221b/yakuori/internal/inference/native/model"
	"github.com/townsendmerino/aikit/v2/linalg"
)

//go:generate clang++ -x cuda --cuda-device-only --cuda-gpu-arch=sm_52 -Xclang -target-feature -Xclang +ptx60 -nocudainc -nocudalib -O3 -S kernels.cu -o kernels.ptx

//go:embed kernels.ptx
var kernelsPTX []byte

// These constants and the kernel argument structs match kernels.cu.
const (
	blockWidth = 128
	warpWidth  = 32
)

// Batch is the largest prefill chunk evaluated in one submission.
const Batch = 16

const (
	formatF32 int32 = iota
	formatF16
	formatBF16
	formatInt8
	formatInt4
	formatQ2K
	formatQ3K
	formatQ4K
	formatQ5K
	formatQ6K
)

type ptr = cudasys.CUdeviceptr

type matrix struct {
	data, scales                   ptr
	cols, rows, format, groupShift int32
}

type layer struct {
	attnNorm, postAttnNorm, ffnNorm, postFFNNorm ptr
	qNorm, kNorm, qBias, kBias, vBias, rope      ptr
	qkv, q, k, v, o, gateUp, gate, up, down      matrix
	ropeScale                                    float32
	capacity                                     int
	cacheK, cacheV                               ptr
	recurrent                                    *recurrentLayer
}

type recurrentLayer struct {
	gate, alpha, beta matrix
	conv, a, dt, norm ptr
	history, state    ptr
}

type activations struct {
	x, norm, projection, attention, sublayer, gateUp ptr
	scores, recurrentGate, alpha, beta               ptr
	logits                                           *cuda.Buffer[float32]
}

// Device belongs to one engine. The engine serializes Forward and Close.
type Device struct {
	cuda     *cuda.Context
	stream   *cuda.Stream
	module   *cuda.Module
	kernels  map[string]*cuda.Function
	buffers  []io.Closer
	name     string
	capacity int
	position int
	config   model.Config
	embed    matrix
	output   matrix
	norm     ptr
	layers   []layer
	work     activations
	logits   []float32
}

// New loads all model tensors and a context-sized cache on CUDA device zero.
func New(ctx context.Context, w *model.Weights, capacity int) (device *Device, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if capacity <= 0 || w.Config.MaxPositions <= 0 {
		return nil, errors.New("CUDA context capacity must be positive")
	}
	capacity = min(capacity, w.Config.MaxPositions)
	if w.Config.SSMHeadDim > blockWidth {
		return nil, fmt.Errorf("CUDA recurrent head dimension %d exceeds %d", w.Config.SSMHeadDim, blockWidth)
	}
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
	d := &Device{
		cuda: primary, name: name, capacity: capacity, position: -1, config: w.Config,
		layers: make([]layer, len(w.Layers)), kernels: make(map[string]*cuda.Function),
		logits: make([]float32, w.Config.Vocab),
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
	for _, name := range []string{
		"embed", "project", "rms_norm", "key_query_norm_rope", "attention_scores", "attend",
		"store_kv", "add_residual", "swiglu", "conv_silu", "store_conv_history", "gated_delta",
	} {
		if d.kernels[name], err = d.module.Function(name); err != nil {
			return nil, err
		}
	}
	if err := d.load(ctx, w); err != nil {
		return nil, err
	}
	return d, nil
}

// Capacity is the number of tokens reserved for resident inference.
func (d *Device) Capacity() int { return d.capacity }

// Name returns the CUDA driver's name for the selected adapter.
func (d *Device) Name() string { return d.name }

func (d *Device) Close() error {
	if d.cuda == nil {
		return nil
	}
	var err error
	if d.stream != nil {
		err = d.stream.Synchronize(context.Background())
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
	err = errors.Join(err, d.cuda.Close())
	d.cuda, d.buffers = nil, nil
	return err
}

type allocator struct {
	ctx context.Context
	d   *Device
	err error
}

func allocate[T cuda.Supported](a *allocator, count int) *cuda.Buffer[T] {
	if a.err != nil {
		return nil
	}
	if a.err = a.ctx.Err(); a.err != nil {
		return nil
	}
	b, err := cuda.Alloc[T](a.d.cuda, count)
	if err != nil {
		a.err = fmt.Errorf("allocate resident CUDA buffer: %w", err)
		return nil
	}
	a.d.buffers = append(a.d.buffers, b)
	return b
}

func upload[T cuda.Supported](a *allocator, src []T) ptr {
	if len(src) == 0 {
		return 0
	}
	b := allocate[T](a, len(src))
	if b == nil {
		return 0
	}
	if err := b.CopyFrom(a.ctx, src); err != nil {
		a.err = fmt.Errorf("upload resident CUDA tensor: %w", err)
		return 0
	}
	return b.DevicePtr()
}

func (a *allocator) floats(count int) ptr {
	if count == 0 {
		return 0
	}
	if b := allocate[float32](a, count); b != nil {
		return b.DevicePtr()
	}
	return 0
}

func (a *allocator) matrix(w *model.Matrix) (m matrix) {
	if a.err != nil {
		return m
	}
	m.cols, m.rows = int32(w.Cols()), int32(w.Rows())
	switch kind := w.Kind(); kind {
	case linalg.KindNone:
	case linalg.KindF32:
		v, _ := w.F32()
		m.data = upload(a, v)
	case linalg.KindF16, linalg.KindBF16:
		v, bf16, _ := w.Half16()
		m.format = formatF16
		if bf16 {
			m.format = formatBF16
		}
		m.data = upload(a, v)
	case linalg.KindInt8:
		v, scales, _, _ := w.Int8()
		m.format = formatInt8
		m.data, m.scales = upload(a, v), upload(a, scales)
	case linalg.KindInt4:
		v, scales, group, ok := w.Int4F16()
		if !ok || group <= 0 || group&(group-1) != 0 {
			a.err = errors.New("CUDA int4 weights require canonical packing and power-of-two groups")
			return m
		}
		m.format = formatInt4
		m.groupShift = int32(bits.TrailingZeros(uint(group)))
		m.data, m.scales = upload(a, v), upload(a, scales)
	case model.KindQ2K:
		m.format, m.data = formatQ2K, upload(a, w.Raw)
	case model.KindQ3K:
		m.format, m.data = formatQ3K, upload(a, w.Raw)
	case linalg.KindQ4K:
		v, _ := w.Q4K()
		m.format, m.data = formatQ4K, upload(a, v)
	case linalg.KindQ5K:
		v, _ := w.Q5K()
		m.format, m.data = formatQ5K, upload(a, v)
	case linalg.KindQ6K:
		v, _ := w.Q6K()
		m.format, m.data = formatQ6K, upload(a, v)
	default:
		a.err = fmt.Errorf("unsupported CUDA weight encoding %q", kind)
	}
	return m
}

func (d *Device) load(ctx context.Context, w *model.Weights) error {
	a := allocator{ctx: ctx, d: d}
	d.embed = a.matrix(&w.Embed)
	if w.Config.Tied {
		d.output = d.embed
	} else {
		d.output = a.matrix(&w.Output)
	}
	d.norm = upload(&a, w.Norm)
	c := w.Config
	kvWidth := c.KVHeads * c.HeadDim
	attnWidth := c.Heads * c.HeadDim
	projectionWidth, mixWidth, maxCache := 0, attnWidth, 0
	for i := range w.Layers {
		l := &w.Layers[i]
		dl := &d.layers[i]
		dl.attnNorm, dl.postAttnNorm = upload(&a, l.AttnNorm), upload(&a, l.PostAttnNorm)
		dl.ffnNorm, dl.postFFNNorm = upload(&a, l.FFNNorm), upload(&a, l.PostFFNNorm)
		dl.qkv, dl.o = a.matrix(&l.QKV), a.matrix(&l.O)
		dl.gateUp, dl.gate, dl.up, dl.down = a.matrix(&l.GateUp), a.matrix(&l.Gate), a.matrix(&l.Up), a.matrix(&l.Down)
		projectionWidth = max(projectionWidth, l.QKV.Rows(), l.Q.Rows()+l.K.Rows()+l.V.Rows())
		if s := l.Recurrent; s != nil {
			dl.recurrent = &recurrentLayer{
				gate: a.matrix(&s.Gate), alpha: a.matrix(&s.Alpha), beta: a.matrix(&s.Beta),
				conv: upload(&a, s.Conv), a: upload(&a, s.A), dt: upload(&a, s.DT), norm: upload(&a, s.Norm),
				history: a.floats((c.ConvKernel - 1) * l.QKV.Rows()),
				state:   a.floats(c.SSMHeads * c.SSMHeadDim * c.SSMHeadDim),
			}
			mixWidth = max(mixWidth, l.QKV.Rows(), c.SSMHeads*c.SSMHeadDim)
			continue
		}
		dl.q, dl.k, dl.v = a.matrix(&l.Q), a.matrix(&l.K), a.matrix(&l.V)
		dl.qNorm, dl.kNorm = upload(&a, l.QNorm), upload(&a, l.KNorm)
		dl.qBias, dl.kBias, dl.vBias = upload(&a, l.QBias), upload(&a, l.KBias), upload(&a, l.VBias)
		dl.rope, dl.ropeScale = upload(&a, l.RoPE), l.RopeScale
		dl.capacity = d.capacity
		if l.Window > 0 {
			dl.capacity = min(dl.capacity, l.Window)
		}
		maxCache = max(maxCache, dl.capacity)
		dl.cacheK, dl.cacheV = a.floats(dl.capacity*kvWidth), a.floats(dl.capacity*kvWidth)
	}
	d.work = activations{
		x: a.floats(Batch * c.Hidden), norm: a.floats(Batch * c.Hidden),
		sublayer:   a.floats(Batch * max(c.Hidden, c.SSMHeads*c.SSMHeadDim)),
		projection: a.floats(Batch * projectionWidth), attention: a.floats(Batch * mixWidth),
		gateUp: a.floats(Batch * 2 * c.Intermediate), scores: a.floats(Batch * maxCache * c.Heads),
		recurrentGate: a.floats(Batch * c.SSMHeads * c.SSMHeadDim),
		alpha:         a.floats(Batch * c.SSMHeads), beta: a.floats(Batch * c.SSMHeads),
		logits: allocate[float32](&a, c.Vocab),
	}
	return a.err
}

// raw passes scalar-only structs with the same C layout. The driver copies the
// argument into its launch packet before returning from LaunchOn.
func raw[T matrix | attentionArgs | recurrentArgs | [Batch]int32](v T) cuda.KernelArg {
	return cuda.ArgRaw(unsafe.Pointer(&v), int(unsafe.Sizeof(v)))
}
