package model

import (
	"context"
	"math"

	"github.com/townsendmerino/aikit/v2/linalg"
)

// Index alternates full attention with a depthwise convolution and a gated
// delta recurrence. The matrix state is independent for each value head.
func (cpu *CPU) delta(ctx context.Context, l *Layer, s *layerState, pos, n int) error {
	c, r := cpu.w.Config, l.Recurrent
	heads, d := c.SSMHeads, c.SSMHeadDim
	width := heads * d
	channels := 3 * width
	if pos == 0 {
		s.conv = scratch(s.conv, channels*c.ConvKernel)
		s.recurrent = scratch(s.recurrent, width*d)
		clear(s.conv)
		clear(s.recurrent)
	}
	cpu.projected = scratch(cpu.projected, n*channels)
	cpu.ab = scratch(cpu.ab, 2*n*heads)
	alpha, beta := cpu.ab[:n*heads], cpu.ab[n*heads:]
	if err := cpu.mul(ctx, &l.QKV, cpu.normalized, cpu.projected, n); err != nil {
		return err
	}
	if err := cpu.mul(ctx, &r.Gate, cpu.normalized, cpu.mixed, n); err != nil {
		return err
	}
	if err := cpu.mul(ctx, &r.Alpha, cpu.normalized, alpha, n); err != nil {
		return err
	}
	if err := cpu.mul(ctx, &r.Beta, cpu.normalized, beta, n); err != nil {
		return err
	}
	for t := range n {
		row := cpu.projected[t*channels : (t+1)*channels]
		slot := (pos + t) % c.ConvKernel
		copy(s.conv[slot*channels:], row)
		clear(row)
		for tap := range c.ConvKernel {
			base := (slot + 1 + tap) % c.ConvKernel * channels
			for i, v := range s.conv[base : base+channels] {
				row[i] += v * r.Conv[i*c.ConvKernel+tap]
			}
		}
		for i, v := range row {
			row[i] = v * sigmoid(v)
		}
	}
	return parallelRows(heads, func(start, end int) error {
		for h := start; h < end; h++ {
			state := s.recurrent[h*d*d : (h+1)*d*d]
			for t := range n {
				if err := ctx.Err(); err != nil {
					return err
				}
				row := cpu.projected[t*channels+h*d:]
				q, k, v := row[:d], row[width:width+d], row[2*width:2*width+d]
				qScale := float32(1 / math.Sqrt((float64(linalg.Dot(q, q))+1e-6)*float64(d)))
				kScale := float32(1 / math.Sqrt(float64(linalg.Dot(k, k))+1e-6))
				for j := range d {
					q[j] *= qScale
					k[j] *= kScale
				}
				i := t*heads + h
				dt := math.Log1p(math.Exp(float64(alpha[i] + r.DT[h])))
				decay := float32(math.Exp(dt * float64(r.A[h])))
				gain := sigmoid(beta[i])
				// Store the state transposed so each dot and update walks a
				// contiguous row. The prediction uses the decayed state.
				for j, value := range v {
					mem := state[j*d : (j+1)*d]
					change := (value - decay*linalg.Dot(k, mem)) * gain
					for z := range mem {
						mem[z] = decay*mem[z] + k[z]*change
					}
					v[j] = linalg.Dot(q, mem)
				}
				rms(v, v, r.Norm, c.Epsilon)
				gate := cpu.mixed[i*d : (i+1)*d]
				swiglu(gate, gate, v)
			}
		}
		return nil
	})
}
