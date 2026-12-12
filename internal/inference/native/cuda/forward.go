//go:build cuda && linux && amd64

package cuda

import (
	"context"
	"errors"
	"fmt"

	"github.com/eitamring/gocudrv/cuda"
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
func (d *Device) Forward(ctx context.Context, ids []int, pos int) (logits []float32, err error) {
	if d.cuda == nil {
		return nil, errors.New("CUDA device is closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if pos < 0 || (pos != 0 && pos != d.position) || len(ids) == 0 || len(ids) > d.capacity-pos {
		return nil, fmt.Errorf("CUDA input outside the active context at position %d", pos)
	}
	for _, id := range ids {
		if id < 0 || id >= d.config.Vocab {
			return nil, fmt.Errorf("CUDA input token %d outside the model vocabulary", id)
		}
	}
	defer func() {
		if err != nil {
			// A partially executed batch cannot be continued. Drain its kernels
			// before returning so a subsequent request can safely reset the cache.
			d.position = -1
			err = errors.Join(err, d.stream.Synchronize(context.Background()))
		}
	}()
	batch := launcher{ctx: ctx, d: d}
	for len(ids) > 0 {
		count := min(Batch, len(ids))
		batch.chunk(ids[:count], pos, count == len(ids))
		if batch.err != nil {
			return nil, batch.err
		}
		// Keep only one prefill batch in flight so cancellation drains a
		// bounded amount of device work, even for a full-context prompt.
		if err := d.stream.Synchronize(ctx); err != nil {
			return nil, err
		}
		pos += count
		ids = ids[count:]
	}
	if err := d.work.logits.CopyTo(ctx, d.logits); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.position = pos
	return d.logits, nil
}

type launcher struct {
	ctx context.Context
	d   *Device
	err error
}

func (l *launcher) launch(name string, x, y, z int, args ...cuda.KernelArg) {
	if l.err != nil {
		return
	}
	if err := l.ctx.Err(); err != nil {
		l.err = err
		return
	}
	grid := cuda.LaunchConfig{
		GridX: uint32(x), GridY: uint32(y), GridZ: uint32(z),
		BlockX: blockWidth, BlockY: 1, BlockZ: 1,
	}
	if err := l.d.kernels[name].LaunchOn(l.ctx, l.d.stream, grid, args...); err != nil {
		l.err = fmt.Errorf("CUDA %s: %w", name, err)
	}
}

func (l *launcher) norm(input, weight, out ptr, width, count int) {
	l.launch("rms_norm", count, 1, 1, pointer(input), pointer(weight), pointer(out),
		integer(width), cuda.ArgValue(l.d.config.Epsilon))
}

func (l *launcher) project(m matrix, input ptr, inputStride int, bias, out ptr, outStride, count int) {
	l.launch("project", groups(int(m.rows), blockWidth/warpWidth), count, 1,
		raw(m), pointer(input), integer(inputStride), pointer(bias), pointer(out), integer(outStride))
}

func (l *launcher) chunk(ids []int, pos int, wantLogits bool) {
	d := l.d
	batch, c, w := len(ids), d.config, &d.work
	var tokens [Batch]int32
	for i, id := range ids {
		tokens[i] = int32(id)
	}
	l.launch("embed", groups(c.Hidden, blockWidth), batch, 1, raw(d.embed), raw(tokens), pointer(w.x))
	for i := range d.layers {
		layer := &d.layers[i]
		l.norm(w.x, layer.attnNorm, w.norm, c.Hidden, batch)
		var update ptr
		if layer.recurrent != nil {
			update = l.recurrent(layer, batch, pos)
		} else {
			update = l.attention(layer, batch, pos)
		}
		if layer.postAttnNorm != 0 {
			l.norm(update, layer.postAttnNorm, update, c.Hidden, batch)
		}
		l.residual(w.x, update, batch*c.Hidden)
		l.norm(w.x, layer.ffnNorm, w.norm, c.Hidden, batch)
		ffnStride := 2 * c.Intermediate
		up := offset(w.gateUp, c.Intermediate)
		if layer.gateUp.rows != 0 {
			l.project(layer.gateUp, w.norm, c.Hidden, 0, w.gateUp, ffnStride, batch)
		} else {
			l.project(layer.gate, w.norm, c.Hidden, 0, w.gateUp, ffnStride, batch)
			l.project(layer.up, w.norm, c.Hidden, 0, up, ffnStride, batch)
		}
		l.launch("swiglu", groups(c.Intermediate, blockWidth), batch, 1, pointer(w.gateUp),
			pointer(up), integer(c.Intermediate), integer(ffnStride))
		l.project(layer.down, w.gateUp, ffnStride, 0, w.sublayer, c.Hidden, batch)
		if layer.postFFNNorm != 0 {
			l.norm(w.sublayer, layer.postFFNNorm, w.sublayer, c.Hidden, batch)
		}
		l.residual(w.x, w.sublayer, batch*c.Hidden)
	}
	if wantLogits {
		l.norm(offset(w.x, (batch-1)*c.Hidden), d.norm, w.norm, c.Hidden, 1)
		l.project(d.output, w.norm, c.Hidden, 0, w.logits.DevicePtr(), c.Vocab, 1)
	}
}

func (l *launcher) residual(x, sublayer ptr, size int) {
	l.launch("add_residual", groups(size, blockWidth), 1, 1, pointer(x), pointer(sublayer), integer(size))
}

func (l *launcher) attention(layer *layer, batch, pos int) ptr {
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
	l.rope(q, layer, layer.qNorm, stride, qHeadStride, c.Heads, batch, pos)
	l.rope(k, layer, layer.kNorm, stride, c.HeadDim, c.KVHeads, batch, pos)
	scoreStride := min(pos+batch, layer.capacity)
	a := attentionArgs{
		q: q, k: k, v: v, cacheK: layer.cacheK, cacheV: layer.cacheV, scores: w.scores, out: w.attention,
		stride: int32(stride), qHeadStride: int32(qHeadStride), heads: int32(c.Heads), kvHeads: int32(c.KVHeads),
		dim: int32(c.HeadDim), capacity: int32(layer.capacity), position: int32(pos), scoreStride: int32(scoreStride),
	}
	l.launch("attention_scores", groups(scoreStride, blockWidth/warpWidth), c.Heads, batch, raw(a))
	l.launch("attend", c.Heads, batch, 1, raw(a))
	l.launch("store_kv", groups(kvWidth, blockWidth), min(batch, layer.capacity), 1, raw(a), integer(batch))
	l.project(layer.o, w.attention, c.Heads*c.HeadDim, 0, w.sublayer, c.Hidden, batch)
	return w.sublayer
}

func (l *launcher) rope(data ptr, layer *layer, norm ptr, stride, headStride, heads, batch, pos int) {
	c := l.d.config
	l.launch("key_query_norm_rope", heads, batch, 1, pointer(data), integer(stride),
		integer(headStride), integer(c.HeadDim), pointer(norm), pointer(layer.rope), integer(c.RotaryDim/2),
		integer(pos), cuda.ArgValue(c.Epsilon), cuda.ArgValue(layer.ropeScale))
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
	l.launch("conv_silu", groups(channels, blockWidth), batch, 1, raw(r))
	if c.ConvKernel > 1 {
		l.launch("store_conv_history", groups(channels, blockWidth), min(batch, c.ConvKernel-1), 1, raw(r))
	}
	l.launch("gated_delta", c.SSMHeads, 1, 1, raw(r))
	l.project(layer.o, w.sublayer, valueWidth, 0, w.norm, c.Hidden, batch)
	return w.norm
}

func groups(n, group int) int      { return (n + group - 1) / group }
func offset(base ptr, n int) ptr   { return base + ptr(4*n) }
func integer(i int) cuda.KernelArg { return cuda.ArgValue(int32(i)) }
func pointer(p ptr) cuda.KernelArg { return cuda.ArgDevicePtr(p) }
