//go:build (cuda || rocm) && linux && amd64

package resident

import (
	"context"
	"errors"
	"fmt"
	"unsafe"
)

type attentionArgs struct {
	q, k, v, cacheK, cacheV, scores, out     ptr
	stride, qHeadStride, heads, kvHeads, dim int32
	capacity, position, scoreStride          int32
}

type recurrentArgs struct {
	qkv, conv, gate, alpha, beta, a, dt, norm ptr
	history, state, mixed, out                ptr
	channels, dim, heads, keyHeads            int32
	taps, position, count                     int32
	epsilon                                   float32
}

// Forward evaluates a fresh prompt at position zero or extends the current
// cache at its next position. The returned logits are valid until the next
// Forward call on this device.
func (d *Device) Forward(ctx context.Context, ids []int, pos int) ([]float32, error) {
	if err := d.Run(ctx, ids, pos, true); err != nil {
		return nil, err
	}
	return d.logits, nil
}

// Run may omit the full readback when the driver selects tokens on the GPU.
func (d *Device) Run(ctx context.Context, ids []int, pos int, readback bool) (err error) {
	if d.driver == nil {
		return errors.New("resident device is closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if pos < 0 || (pos != 0 && pos != d.position) || len(ids) == 0 || len(ids) > d.capacity-pos {
		return fmt.Errorf("resident input outside the active context at position %d", pos)
	}
	for _, id := range ids {
		if id < 0 || id >= d.config.Vocab {
			return fmt.Errorf("resident input token %d outside the model vocabulary", id)
		}
	}
	defer func() {
		if err != nil {
			// A partially executed batch cannot be continued. Drain its kernels
			// before returning so a subsequent request can safely reset the cache.
			d.position = -1
			err = errors.Join(err, d.driver.Synchronize(context.Background()))
		}
	}()
	batch := launcher{ctx: ctx, d: d}
	for len(ids) > 0 {
		count := min(d.batch, len(ids))
		final := count == len(ids)
		if d.hip != nil {
			pick := final && !readback
			err = d.hip.Submit(ctx, ids[:count], pos, final, pick, func() error {
				batch.chunk(ids[:count], 0, final)
				if pick {
					batch.launch("select_token", BlockWidth, 1, 1, pointer(d.work.logits), integer(d.config.Vocab))
				}
				return batch.err
			})
		} else {
			batch.chunk(ids[:count], pos, final)
			err = batch.err
		}
		if err != nil {
			return err
		}
		// Keep only one prefill batch in flight so cancellation drains a
		// bounded amount of device work, even for a full-context prompt.
		if err := d.driver.Synchronize(ctx); err != nil {
			return err
		}
		pos += count
		ids = ids[count:]
	}
	if readback {
		if err := d.driver.Read(ctx, d.work.logits, d.logits); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.position = pos
	return nil
}

type launcher struct {
	ctx context.Context
	d   *Device
	err error
}

func (l *launcher) launch(name string, x, y, z int, args ...Arg) {
	if l.err != nil {
		return
	}
	if err := l.ctx.Err(); err != nil {
		l.err = err
		return
	}
	l.err = l.d.driver.Launch(l.ctx, name, x, y, z, args)
}

func (l *launcher) norm(input, weight, out ptr, width, count int) {
	l.launch("rms_norm", count, 1, 1, pointer(input), pointer(weight), pointer(out),
		integer(width), raw(l.d.config.Epsilon))
}

func (l *launcher) project(m matrix, input ptr, inputStride int, bias, out ptr, outStride, count int) {
	l.launch("project", groups(int(m.rows), BlockWidth/warpWidth), count, 1,
		raw(m), pointer(input), integer(inputStride), pointer(bias), pointer(out), integer(outStride))
}

func (l *launcher) chunk(ids []int, pos int, wantLogits bool) {
	d := l.d
	batch, c, w := len(ids), d.config, &d.work
	var tokens [Batch]int32
	if d.hip == nil {
		for i, id := range ids {
			tokens[i] = int32(id)
		}
	}
	l.launch("embed", groups(c.Hidden, BlockWidth), batch, 1, raw(d.embed), raw(tokens), pointer(w.x))
	if len(d.layers) > 0 {
		l.norm(w.x, d.layers[0].attnNorm, w.norm, c.Hidden, batch)
	}
	x := w.x
	for i := range d.layers {
		layer := &d.layers[i]
		// After the last layer has populated its cache, only the final
		// position contributes to the vocabulary projection.
		last := d.hip != nil && i+1 == len(d.layers)
		var update ptr
		if layer.recurrent != nil {
			update = l.recurrent(layer, batch, pos)
		} else {
			queries := batch
			if last {
				queries = 0
				if wantLogits {
					queries = 1
				}
			}
			update = l.attention(layer, batch, pos, queries)
		}
		if last {
			if !wantLogits {
				return
			}
			x = offset(w.x, (batch-1)*c.Hidden)
			if layer.recurrent != nil {
				update = offset(update, (batch-1)*c.Hidden)
			}
			batch = 1
		}
		l.residualNorm(x, update, layer.postAttnNorm, layer.ffnNorm, batch)
		ffnStride := 2 * c.Intermediate
		up := offset(w.gateUp, c.Intermediate)
		if layer.gateUp.rows != 0 {
			l.project(layer.gateUp, w.norm, c.Hidden, 0, w.gateUp, ffnStride, batch)
		} else {
			l.project(layer.gate, w.norm, c.Hidden, 0, w.gateUp, ffnStride, batch)
			l.project(layer.up, w.norm, c.Hidden, 0, up, ffnStride, batch)
		}
		l.launch("swiglu", groups(c.Intermediate, BlockWidth), batch, 1, pointer(w.gateUp),
			pointer(up), integer(c.Intermediate), integer(ffnStride))
		l.project(layer.down, w.gateUp, ffnStride, 0, w.sublayer, c.Hidden, batch)
		var next ptr
		if i+1 < len(d.layers) {
			next = d.layers[i+1].attnNorm
		} else if last {
			next = d.norm
		}
		l.residualNorm(x, w.sublayer, layer.postFFNNorm, next, batch)
	}
	if wantLogits {
		if d.hip == nil || len(d.layers) == 0 {
			l.norm(offset(w.x, (batch-1)*c.Hidden), d.norm, w.norm, c.Hidden, 1)
		}
		l.project(d.output, w.norm, c.Hidden, 0, w.logits, c.Vocab, 1)
	}
}

func (l *launcher) residualNorm(x, update, post, next ptr, batch int) {
	c, w := l.d.config, &l.d.work
	if l.d.hip != nil {
		l.launch("residual_norm", batch, 1, 1, pointer(x), pointer(update),
			pointer(post), pointer(next), pointer(w.norm), integer(c.Hidden), raw(c.Epsilon))
		return
	}
	if post != 0 {
		l.norm(update, post, update, c.Hidden, batch)
	}
	size := batch * c.Hidden
	l.launch("add_residual", groups(size, BlockWidth), 1, 1, pointer(x), pointer(update), integer(size))
	if next != 0 {
		l.norm(x, next, w.norm, c.Hidden, batch)
	}
}

func (l *launcher) attention(layer *layer, batch, pos, queries int) ptr {
	c, w := l.d.config, &l.d.work
	qWidth, kvWidth := c.Heads*c.HeadDim, c.KVHeads*c.HeadDim
	if layer.q.rows > 0 {
		qWidth = int(layer.q.rows)
	}
	stride := qWidth + 2*kvWidth
	q, k, v := w.projection, offset(w.projection, qWidth), offset(w.projection, qWidth+kvWidth)
	if layer.qkv.rows != 0 {
		l.project(layer.qkv, w.norm, c.Hidden, 0, q, stride, batch)
	} else {
		l.project(layer.q, w.norm, c.Hidden, layer.qBias, q, stride, batch)
		l.project(layer.k, w.norm, c.Hidden, layer.kBias, k, stride, batch)
		l.project(layer.v, w.norm, c.Hidden, layer.vBias, v, stride, batch)
	}
	qHeadStride := qWidth / c.Heads
	a := attentionArgs{
		q: q, k: k, v: v, cacheK: layer.cacheK, cacheV: layer.cacheV, scores: w.scores, out: w.attention,
		stride: int32(stride), qHeadStride: int32(qHeadStride), heads: int32(c.Heads), kvHeads: int32(c.KVHeads),
		dim: int32(c.HeadDim), capacity: int32(layer.capacity), position: int32(pos),
	}
	if l.d.hip != nil {
		l.launch("key_query_norm_rope", c.Heads+c.KVHeads, batch, 1, raw(a), pointer(layer.qNorm),
			pointer(layer.kNorm), pointer(layer.rope), integer(c.RotaryDim/2), raw(c.Epsilon),
			raw(layer.ropeScale), integer(layer.slots))
		if queries == 0 {
			return 0
		}
		a.position = int32(batch - queries)
		l.launch("attend", c.Heads, queries, 1, raw(a), integer(layer.slots))
	} else {
		l.rope(q, layer, layer.qNorm, stride, qHeadStride, c.Heads, batch, pos)
		l.rope(k, layer, layer.kNorm, stride, c.HeadDim, c.KVHeads, batch, pos)
		scoreStride := min(pos+batch, layer.capacity)
		a.scoreStride = int32(scoreStride)
		l.launch("attention_scores", groups(scoreStride, BlockWidth/warpWidth), c.Heads, batch, raw(a))
		l.launch("attend", c.Heads, batch, 1, raw(a))
		l.launch("store_kv", groups(kvWidth, BlockWidth), min(batch, layer.capacity), 1, raw(a), integer(batch))
	}
	l.project(layer.o, w.attention, c.Heads*c.HeadDim, 0, w.sublayer, c.Hidden, queries)
	return w.sublayer
}

func (l *launcher) rope(data ptr, layer *layer, norm ptr, stride, headStride, heads, batch, pos int) {
	c := l.d.config
	l.launch("key_query_norm_rope", heads, batch, 1, pointer(data), integer(stride),
		integer(headStride), integer(c.HeadDim), pointer(norm), pointer(layer.rope), integer(c.RotaryDim/2),
		integer(pos), raw(c.Epsilon), raw(layer.ropeScale))
}

func (l *launcher) recurrent(layer *layer, batch, pos int) ptr {
	c, w, s := l.d.config, &l.d.work, layer.recurrent
	channels, valueWidth := int(layer.qkv.rows), c.SSMHeads*c.SSMHeadDim
	l.project(layer.qkv, w.norm, c.Hidden, 0, w.projection, channels, batch)
	l.project(s.gate, w.norm, c.Hidden, 0, w.recurrentGate, valueWidth, batch)
	l.project(s.alpha, w.norm, c.Hidden, 0, w.alpha, c.SSMHeads, batch)
	l.project(s.beta, w.norm, c.Hidden, 0, w.beta, c.SSMHeads, batch)
	r := recurrentArgs{
		qkv: w.projection, conv: s.conv, gate: w.recurrentGate, alpha: w.alpha, beta: w.beta,
		a: s.a, dt: s.dt, norm: s.norm, history: s.history, state: s.state, mixed: w.attention, out: w.sublayer,
		channels: int32(channels), dim: int32(c.SSMHeadDim), heads: int32(c.SSMHeads), keyHeads: int32(c.SSMKeyHeads),
		taps: int32(c.ConvKernel), position: int32(pos), count: int32(batch), epsilon: c.Epsilon,
	}
	l.launch("conv_silu", groups(channels, BlockWidth), batch, 1, raw(r))
	if c.ConvKernel > 1 {
		l.launch("store_conv_history", groups(channels, BlockWidth), min(batch, c.ConvKernel-1), 1, raw(r))
	}
	if l.d.hip != nil && c.SSMHeadDim == BlockWidth && c.SSMHeads == c.SSMKeyHeads {
		l.launch("delta_prepare", c.SSMHeads, batch, 1, raw(r))
		l.launch("delta_scan", c.SSMHeads, 8, 1, raw(r))
		l.launch("delta_norm", c.SSMHeads, batch, 1, raw(r))
	} else {
		l.launch("gated_delta", c.SSMHeads, 1, 1, raw(r))
	}
	l.project(layer.o, w.sublayer, valueWidth, 0, w.norm, c.Hidden, batch)
	return w.norm
}

func groups(n, group int) int    { return (n + group - 1) / group }
func offset(base ptr, n int) ptr { return base + ptr(4*n) }
func integer(i int) Arg          { return raw(int32(i)) }
func pointer(p ptr) Arg          { return raw(p) }

// raw passes scalar-only values with the same layout as their kernel parameters.
func raw[T uint64 | int32 | float32 | matrix | attentionArgs | recurrentArgs | [Batch]int32](v T) Arg {
	return Arg{Pointer: unsafe.Pointer(&v), Size: int(unsafe.Sizeof(v))}
}
