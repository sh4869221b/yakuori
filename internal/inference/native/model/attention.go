package model

import (
	"context"
	"math"
	"slices"

	"github.com/townsendmerino/aikit/v2/linalg/attn"
)

func (cpu *CPU) attention(ctx context.Context, l *Layer, s *layerState, pos, n int, final bool) error {
	c := cpu.w.Config
	d := c.HeadDim
	kWidth := c.KVHeads * d
	qWidth := c.Heads * d
	gated := c.ModelType == "qwen35"
	if gated {
		qWidth *= 2
	}
	stride := qWidth + 2*kWidth
	cpu.projected = scratch(cpu.projected, n*stride)
	buf := cpu.projected
	fused := l.QKV.Rows() != 0
	if fused {
		if err := cpu.mul(ctx, &l.QKV, cpu.normalized, buf, n); err != nil {
			return err
		}
	} else {
		if err := cpu.mul(ctx, &l.Q, cpu.normalized, buf[:n*qWidth], n); err != nil {
			return err
		}
		if err := cpu.mul(ctx, &l.K, cpu.normalized, buf[n*qWidth:n*(qWidth+kWidth)], n); err != nil {
			return err
		}
		if err := cpu.mul(ctx, &l.V, cpu.normalized, buf[n*(qWidth+kWidth):], n); err != nil {
			return err
		}
	}

	limit := pos + n
	if l.Window != 0 {
		limit = min(limit, l.Window)
	}
	size := limit * kWidth
	s.key = slices.Grow(s.key, max(0, size-len(s.key)))[:size]
	s.value = slices.Grow(s.value, max(0, size-len(s.value)))[:size]
	cpu.scores = scratch(cpu.scores, limit)
	scale := float32(1 / math.Sqrt(float64(d)))
	for t := range n {
		if err := ctx.Err(); err != nil {
			return err
		}
		var q, k, v []float32
		if fused {
			row := buf[t*stride : (t+1)*stride]
			q, k, v = row[:qWidth], row[qWidth:qWidth+kWidth], row[qWidth+kWidth:]
		} else {
			q = buf[t*qWidth : (t+1)*qWidth]
			k = buf[n*qWidth+t*kWidth : n*qWidth+(t+1)*kWidth]
			v = buf[n*(qWidth+kWidth)+t*kWidth : n*(qWidth+kWidth)+(t+1)*kWidth]
			for i, b := range l.QBias {
				q[i] += b
			}
			for i, b := range l.KBias {
				k[i] += b
				v[i] += l.VBias[i]
			}
		}
		p := pos + t
		angles(cpu.rotation, l, p)
		for h := range c.KVHeads {
			rotate(k[h*d:(h+1)*d], l.KNorm, cpu.rotation, c.Epsilon)
		}
		// Once a local layer wraps, every slot is live. K and V share the
		// same circular permutation, so no per-token shift is necessary.
		slot := (p % limit) * kWidth
		copy(s.key[slot:], k)
		copy(s.value[slot:], v)
		if final && t+1 < n {
			continue
		}
		keys := min(p+1, limit)
		scores := cpu.scores[:keys]
		for h := range c.Heads {
			qStart := h * (qWidth / c.Heads)
			query := q[qStart : qStart+d]
			rotate(query, l.QNorm, cpu.rotation, c.Epsilon)
			off := (h / (c.Heads / c.KVHeads)) * d
			attn.MatmulQKAcc64(query, s.key, scores, 1, d, keys, off, kWidth)
			peak := float32(math.Inf(-1))
			for j := range scores {
				scores[j] *= scale
				peak = max(peak, scores[j])
			}
			inv := float32(1 / attn.SoftmaxExpAcc64(scores, float64(peak)))
			for j := range scores {
				scores[j] *= inv
			}
			start := (t*c.Heads + h) * d
			out := cpu.mixed[start : start+d]
			attn.MatmulAVAcc64(scores, s.value, out, cpu.acc, 1, keys, d, off, kWidth)
			if gated {
				for j := range out {
					out[j] *= sigmoid(q[qStart+d+j])
				}
			}
		}
	}
	return nil
}

func angles(buf []float32, l *Layer, pos int) {
	for j, freq := range l.RoPE {
		s, c := math.Sincos(float64(float32(pos) * freq))
		buf[j] = float32(c) * l.RopeScale
		buf[len(l.RoPE)+j] = float32(s) * l.RopeScale
	}
}

func rotate(x, norm, rotation []float32, epsilon float32) {
	if norm != nil {
		rms(x, x, norm, epsilon)
	}
	half := len(rotation) / 2
	for j := range half {
		a, b := x[j], x[half+j]
		c, s := rotation[j], rotation[half+j]
		x[j], x[half+j] = c*a-s*b, s*a+c*b
	}
}
