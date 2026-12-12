//go:build gpu && linux && amd64

package vulkan

import (
	"context"
	"errors"
	"fmt"
	"unsafe"

	"github.com/sh4869221b/yakuori/internal/inference/native/model"
	"github.com/townsendmerino/aikit/v2/linalg"
)

// The matrix formats are specialization constants in kernels.comp.
const (
	f32 = iota
	f16
	bf16
	int8Row
	int4Group
	q2k
	q3k
	q4k
	q5k
	q6k
)

type matrix struct {
	data, scales     uint64
	cols, rows, kind int
}

type layer struct {
	attnNorm, postAttn, ffnNorm, postFFN      uint64
	qnorm, knorm, rope, qbias, kbias, vbias   uint64
	ropeScale                                 float32
	qkv, q, k, v, out, gateUp, gate, up, down matrix
	window, slots                             int
	keys, values                              uint64
	ssm                                       *recurrent
}

type recurrent struct {
	gate, alpha, beta                 matrix
	conv, a, dt, norm, history, state uint64
}

type graph struct {
	embed, output                                                                       matrix
	norm                                                                                uint64
	layers                                                                              []layer
	control, x, normalized, projection, attention, projected, hidden, activated, logits uint64
	gate, alpha, beta, mixed                                                            uint64
}

// Keep small vectors together. Large weights and KV buffers are mapped
// individually so alignment never costs a matrix-sized gap on the 31B model.
type upload struct {
	device *Device
	ctx    context.Context
	small  buffer
	used   uint64
	err    error
}

func (u *upload) reserve(n int) (uint64, pointer) {
	if u.err != nil || n == 0 {
		return 0, nil
	}
	if u.err = u.ctx.Err(); u.err != nil {
		return 0, nil
	}
	size := (uint64(n) + 15) &^ 15
	const slab = 8 << 20
	if size >= slab/4 {
		b, err := u.device.allocate(size, false)
		u.err = err
		return b.base, b.mapping
	}
	if u.used+size > u.small.size {
		u.small, u.err = u.device.allocate(slab, false)
		if u.err != nil {
			return 0, nil
		}
		u.used = 0
	}
	offset := u.used
	u.used += size
	return u.small.base + offset, unsafe.Add(u.small.mapping, offset)
}

func put[T float32 | int8 | uint8 | uint16](u *upload, src []T) uint64 {
	var value T
	off, addr := u.reserve(len(src) * int(unsafe.Sizeof(value)))
	if addr != nil {
		copy(unsafe.Slice((*T)(addr), len(src)), src)
	}
	return off
}

func (u *upload) work(n int) uint64 {
	base, _ := u.reserve(n * 4)
	return base
}

func (u *upload) matrix(w *model.Matrix) matrix {
	m := matrix{cols: w.Cols(), rows: w.Rows()}
	if u.err != nil || m.rows == 0 {
		return m
	}
	if m.cols%4 != 0 || m.rows*m.cols > 1<<31-1 {
		u.err = fmt.Errorf("unsupported Vulkan projection shape %dx%d", m.rows, m.cols)
		return m
	}
	switch w.Kind() {
	case linalg.KindF32:
		a, _ := w.F32()
		m.data = put(u, a)
	case linalg.KindF16, linalg.KindBF16:
		a, isBF, _ := w.Half16()
		m.data, m.kind = put(u, a), f16
		if isBF {
			m.kind = bf16
		}
	case linalg.KindInt8:
		a, s, _, _ := w.Int8()
		m.data, m.scales, m.kind = put(u, a), put(u, s), int8Row
	case linalg.KindInt4:
		a, s, g, ok := w.Int4F16()
		if !ok || g != 32 || m.cols%g != 0 {
			u.err = errors.New("Vulkan requires canonical 32-value int4 groups")
			return m
		}
		m.data, m.scales, m.kind = put(u, a), put(u, s), int4Group
	case model.KindQ2K:
		m.data, m.kind = put(u, w.Raw), q2k
	case model.KindQ3K:
		m.data, m.kind = put(u, w.Raw), q3k
	case linalg.KindQ4K:
		a, _ := w.Q4K()
		m.data, m.kind = put(u, a), q4k
	case linalg.KindQ5K:
		a, _ := w.Q5K()
		m.data, m.kind = put(u, a), q5k
	case linalg.KindQ6K:
		a, _ := w.Q6K()
		m.data, m.kind = put(u, a), q6k
	default:
		u.err = fmt.Errorf("unsupported Vulkan weight format %s", w.Kind())
	}
	return m
}

func (d *Device) upload(ctx context.Context, w *model.Weights) error {
	c := d.config
	if c.HeadDim > 256 || c.HeadDim%4 != 0 || c.SSMHeadDim > 128 || d.capacity > 1<<18 {
		return errors.New("unsupported Vulkan attention dimensions")
	}
	u := upload{ctx: ctx, device: d}
	g := &d.graph
	g.embed = u.matrix(&w.Embed)
	g.output = g.embed
	if !c.Tied {
		g.output = u.matrix(&w.Output)
	}
	g.norm = put(&u, w.Norm)
	q, kv, ss := c.Heads*c.HeadDim, c.KVHeads*c.HeadDim, c.SSMHeads*c.SSMHeadDim
	g.layers = make([]layer, len(w.Layers))
	for i := range w.Layers {
		src, l := &w.Layers[i], &g.layers[i]
		l.attnNorm, l.postAttn = put(&u, src.AttnNorm), put(&u, src.PostAttnNorm)
		l.ffnNorm, l.postFFN = put(&u, src.FFNNorm), put(&u, src.PostFFNNorm)
		l.qkv, l.out = u.matrix(&src.QKV), u.matrix(&src.O)
		l.gateUp, l.down = u.matrix(&src.GateUp), u.matrix(&src.Down)
		l.gate, l.up = u.matrix(&src.Gate), u.matrix(&src.Up)
		if s := src.Recurrent; s != nil {
			l.ssm = &recurrent{
				gate: u.matrix(&s.Gate), alpha: u.matrix(&s.Alpha), beta: u.matrix(&s.Beta),
				conv: put(&u, s.Conv), a: put(&u, s.A), dt: put(&u, s.DT), norm: put(&u, s.Norm),
				history: u.work(3 * ss * c.ConvKernel), state: u.work(ss * c.SSMHeadDim),
			}
		} else {
			l.q, l.k, l.v = u.matrix(&src.Q), u.matrix(&src.K), u.matrix(&src.V)
			l.qnorm, l.knorm = put(&u, src.QNorm), put(&u, src.KNorm)
			l.qbias, l.kbias, l.vbias = put(&u, src.QBias), put(&u, src.KBias), put(&u, src.VBias)
			l.rope, l.ropeScale = put(&u, src.RoPE), src.RopeScale
			l.window, l.slots = src.Window, d.capacity
			if l.window != 0 && l.window < d.capacity {
				// The last prefill token is stored before the first attends.
				// Keep the whole chunk in addition to its earliest visible key.
				l.slots = min(d.capacity, l.window+Batch-1)
			}
			l.keys, l.values = u.work(l.slots*kv), u.work(l.slots*kv)
		}
		if u.err != nil {
			return fmt.Errorf("upload layer %d: %w", i, u.err)
		}
	}
	var addr pointer
	g.control, addr = u.reserve(4 * (Batch + 2))
	if u.err != nil {
		return u.err
	}
	d.input = unsafe.Slice((*uint32)(addr), Batch+2)
	g.x, g.normalized, g.projected = u.work(Batch*c.Hidden), u.work(Batch*c.Hidden), u.work(Batch*c.Hidden)
	g.projection = u.work(Batch * max(2*q+2*kv, 3*ss))
	g.attention = u.work(Batch * max(q, ss))
	g.hidden, g.activated = u.work(Batch*2*c.Intermediate), u.work(Batch*c.Intermediate)
	if ss > 0 {
		g.gate, g.mixed = u.work(Batch*ss), u.work(Batch*3*ss)
		g.alpha, g.beta = u.work(Batch*c.SSMHeads), u.work(Batch*c.SSMHeads)
	}
	if u.err != nil {
		return u.err
	}
	readback, err := d.allocate(uint64(c.Vocab)*4, true)
	if err != nil {
		return err
	}
	g.logits = readback.base
	d.logits = unsafe.Slice((*float32)(readback.mapping), c.Vocab)
	return nil
}
