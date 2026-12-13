//go:build (cuda || rocm) && linux && amd64

// Package resident runs the native translation model with device-resident weights and caches.
package resident

import (
	"context"
	"errors"
	"fmt"
	"math/bits"
	"unsafe"

	"github.com/sh4869221b/yakuori/internal/inference/native/model"
	"github.com/townsendmerino/aikit/v2/linalg"
)

// BlockWidth is the number of threads in each kernel block.
const BlockWidth = 128

const warpWidth = 32

// Batch is the size of the inline CUDA token array. HIP uses mapped input.
const Batch = 16

// Kernels lists the entries shared by the CUDA and HIP schedules.
var Kernels = [...]string{
	"embed", "project", "rms_norm", "key_query_norm_rope", "attend",
	"swiglu", "conv_silu", "store_conv_history", "gated_delta",
}

// Arg points to the bytes of one kernel argument.
type Arg struct {
	Pointer unsafe.Pointer
	Size    int
}

// Driver owns allocations and executes kernels on one device stream.
type Driver interface {
	Name() string
	// Alloc takes a size in bytes and optionally copies that many bytes from initial.
	Alloc(ctx context.Context, size int, initial []byte) (uint64, error)
	Read(ctx context.Context, src uint64, dst []float32) error
	// Launch may read argument bytes up to the point it returns.
	Launch(ctx context.Context, name string, x, y, z int, args []Arg) error
	Synchronize(context.Context) error
	// Close drains the stream and releases all driver resources.
	Close() error
}

// HIPDriver runs the fused HIP schedule. Only batch length and output mode
// affect the graph. IDs and position are supplied afresh at each submission.
type HIPDriver interface {
	BatchSize() int
	Submit(ctx context.Context, ids []int, pos int, final, pick bool, record func() error) error
}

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

type ptr = uint64

type matrix struct {
	data, scales                   ptr
	cols, rows, format, groupShift int32
}

type layer struct {
	attnNorm, postAttnNorm, ffnNorm, postFFNNorm ptr
	qNorm, kNorm, qBias, kBias, vBias, rope      ptr
	qkv, q, k, v, o, gateUp, gate, up, down      matrix
	ropeScale                                    float32
	capacity, slots                              int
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
	logits                                           ptr
}

// Device belongs to one engine. The engine serializes Forward and Close.
type Device struct {
	driver   Driver
	hip      HIPDriver
	batch    int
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

// New takes ownership of driver and loads the model tensors and cache.
func New(ctx context.Context, w *model.Weights, capacity int, driver Driver) (_ *Device, err error) {
	defer func() {
		if err != nil {
			err = errors.Join(err, driver.Close())
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if capacity <= 0 || w.Config.MaxPositions <= 0 {
		return nil, errors.New("resident context capacity must be positive")
	}
	if w.Config.SSMHeadDim > BlockWidth {
		return nil, fmt.Errorf("resident recurrent head dimension %d exceeds %d", w.Config.SSMHeadDim, BlockWidth)
	}
	d := &Device{
		driver: driver, name: driver.Name(), capacity: min(capacity, w.Config.MaxPositions), position: -1,
		config: w.Config, layers: make([]layer, len(w.Layers)), logits: make([]float32, w.Config.Vocab),
	}
	d.batch = Batch
	if g, ok := driver.(HIPDriver); ok {
		d.hip, d.batch = g, g.BatchSize()
	}
	if err := d.load(ctx, w); err != nil {
		return nil, err
	}
	return d, nil
}

// Capacity is the number of tokens reserved for resident inference.
func (d *Device) Capacity() int { return d.capacity }

// Name returns the driver's name for the selected adapter.
func (d *Device) Name() string { return d.name }

func (d *Device) Close() error {
	if d.driver == nil {
		return nil
	}
	err := d.driver.Close()
	d.driver, d.hip = nil, nil
	return err
}

type allocator struct {
	ctx context.Context
	d   *Device
	err error
}

func (a *allocator) alloc(size int, initial []byte) ptr {
	if a.err != nil {
		return 0
	}
	if a.err = a.ctx.Err(); a.err != nil {
		return 0
	}
	p, err := a.d.driver.Alloc(a.ctx, size, initial)
	a.err = err
	return p
}

func upload[T byte | int8 | uint16 | float32](a *allocator, src []T) ptr {
	if len(src) == 0 {
		return 0
	}
	bytes := unsafe.Slice((*byte)(unsafe.Pointer(&src[0])), len(src)*int(unsafe.Sizeof(src[0])))
	return a.alloc(len(bytes), bytes)
}

func (a *allocator) floats(count int) ptr {
	if count == 0 {
		return 0
	}
	return a.alloc(4*count, nil)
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
			a.err = errors.New("resident int4 weights require canonical packing and power-of-two groups")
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
		a.err = fmt.Errorf("unsupported resident weight encoding %q", kind)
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
		dl.slots = dl.capacity
		if d.hip != nil {
			// The graph writes the whole batch before its first attention query.
			dl.slots = min(d.capacity, dl.capacity+d.batch-1)
		} else {
			maxCache = max(maxCache, dl.capacity)
		}
		dl.cacheK, dl.cacheV = a.floats(dl.slots*kvWidth), a.floats(dl.slots*kvWidth)
	}
	d.work = activations{
		x: a.floats(d.batch * c.Hidden), norm: a.floats(d.batch * c.Hidden),
		sublayer:   a.floats(d.batch * max(c.Hidden, c.SSMHeads*c.SSMHeadDim)),
		projection: a.floats(d.batch * projectionWidth), attention: a.floats(d.batch * mixWidth),
		gateUp: a.floats(d.batch * 2 * c.Intermediate), scores: a.floats(d.batch * maxCache * c.Heads),
		recurrentGate: a.floats(d.batch * c.SSMHeads * c.SSMHeadDim),
		alpha:         a.floats(d.batch * c.SSMHeads), beta: a.floats(d.batch * c.SSMHeads),
		logits: a.alloc(4*c.Vocab, nil),
	}
	return a.err
}
