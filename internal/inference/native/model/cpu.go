package model

import (
	"context"
	"errors"
	"math"
	"runtime"

	"github.com/townsendmerino/aikit/v2/linalg"
)

// CPUChunk bounds activation memory and the interval between cancellation
// points during prompt evaluation. Only the last token needs a vocabulary pass.
const CPUChunk = 64

type CPU struct {
	w                                        *Weights
	next                                     int
	state                                    []layerState
	work                                     linalg.Workspace
	x, normalized, projected, mixed, ffn, ab []float32
	scores, rotation, logits, unpacked       []float32
	acc                                      []float64
}

type layerState struct {
	key, value      []float32
	conv, recurrent []float32
}

func NewCPU(w *Weights) *CPU {
	c := &CPU{w: w, state: make([]layerState, len(w.Layers)), logits: make([]float32, w.Config.Vocab),
		rotation: make([]float32, w.Config.RotaryDim), acc: make([]float64, w.Config.HeadDim)}
	// Decode matrices are narrower than a prefill GEMM but still stream
	// several MiB each. Distribute their output rows over the CPU as well.
	c.work.SetThreshold(1 << 20)
	return c
}

func scratch(s []float32, n int) []float32 {
	if cap(s) < n {
		return make([]float32, n)
	}
	return s[:n]
}

func (cpu *CPU) Forward(ctx context.Context, ids []int, pos int) ([]float32, error) {
	c := cpu.w.Config
	if len(ids) == 0 || pos < 0 || (pos != 0 && pos != cpu.next) || len(ids) > c.MaxPositions-pos {
		return nil, errors.New("invalid decoder position or input length")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cpu.next = -1 // partial evaluation cannot be resumed after an error
	for len(ids) > 0 {
		n := min(len(ids), CPUChunk)
		if err := cpu.batch(ctx, ids[:n], pos); err != nil {
			return nil, err
		}
		pos += n
		ids = ids[n:]
	}
	last := cpu.x[len(cpu.x)-c.Hidden:]
	rms(last, last, cpu.w.Norm, c.Epsilon)
	if err := cpu.mul(ctx, &cpu.w.Output, last, cpu.logits, 1); err != nil {
		return nil, err
	}
	cpu.next = pos
	return cpu.logits, nil
}

func (cpu *CPU) batch(ctx context.Context, ids []int, pos int) error {
	w, c := cpu.w, cpu.w.Config
	n := len(ids)
	cpu.x = scratch(cpu.x, n*c.Hidden)
	cpu.normalized = scratch(cpu.normalized, len(cpu.x))
	cpu.mixed = scratch(cpu.mixed, n*max(c.Heads*c.HeadDim, c.SSMHeads*c.SSMHeadDim))
	cpu.ffn = scratch(cpu.ffn, n*2*c.Intermediate)
	for i, id := range ids {
		if id < 0 || id >= c.Vocab {
			return errors.New("token outside model vocabulary")
		}
		dst := cpu.x[i*c.Hidden : (i+1)*c.Hidden]
		if w.Embed.Raw != nil {
			if err := w.Embed.read(id*c.Hidden, dst); err != nil {
				return err
			}
		} else {
			w.Embed.Row(id, dst)
		}
	}
	for i := range w.Layers {
		l, s := &w.Layers[i], &cpu.state[i]
		normRows(cpu.normalized, cpu.x, l.AttnNorm, c.Epsilon)
		if l.Recurrent != nil {
			if err := cpu.delta(ctx, l, s, pos, n); err != nil {
				return err
			}
		} else if err := cpu.attention(ctx, l, s, pos, n, i == len(w.Layers)-1); err != nil {
			return err
		}
		mixed := cpu.mixed
		if i == len(w.Layers)-1 && n > 1 {
			// The final layer has already updated its cache for every token.
			// Only the last row contributes to the next-token prediction.
			mixed = mixed[(n-1)*l.O.Cols():]
			copy(cpu.x, cpu.x[(n-1)*c.Hidden:])
			cpu.x, cpu.normalized = cpu.x[:c.Hidden], cpu.normalized[:c.Hidden]
			n = 1
		}
		if err := cpu.mul(ctx, &l.O, mixed, cpu.normalized, n); err != nil {
			return err
		}
		cpu.residual(l.PostAttnNorm)

		normRows(cpu.normalized, cpu.x, l.FFNNorm, c.Epsilon)
		width := c.Intermediate
		if l.GateUp.Rows() > 0 {
			if err := cpu.mul(ctx, &l.GateUp, cpu.normalized, cpu.ffn, n); err != nil {
				return err
			}
		} else {
			gate, up := cpu.ffn[:n*width], cpu.ffn[n*width:]
			if err := cpu.mul(ctx, &l.Gate, cpu.normalized, gate, n); err != nil {
				return err
			}
			if err := cpu.mul(ctx, &l.Up, cpu.normalized, up, n); err != nil {
				return err
			}
		}
		activate(cpu.ffn, n, width, l.GateUp.Rows() > 0)
		if err := cpu.mul(ctx, &l.Down, cpu.ffn[:n*width], cpu.normalized, n); err != nil {
			return err
		}
		cpu.residual(l.PostFFNNorm)
	}
	return nil
}

func (cpu *CPU) mul(ctx context.Context, m *Matrix, x, dst []float32, n int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.Raw == nil {
		m.MatmulBTInto(&cpu.work, x, dst, n)
		return ctx.Err()
	}
	// Q2_K/Q3_K: each worker widens just one output row, then shares it
	// across all prompt positions without retaining a second model copy.
	workers := min(runtime.GOMAXPROCS(0), m.rows)
	cpu.unpacked = scratch(cpu.unpacked, workers*m.cols)
	return parallelRows(workers, func(start, end int) error {
		row := cpu.unpacked[start*m.cols : (start+1)*m.cols]
		for i := start * m.rows / workers; i < end*m.rows/workers; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			m.unpack(i, row)
			for t := range n {
				dst[t*m.rows+i] = linalg.Dot(x[t*m.cols:(t+1)*m.cols], row)
			}
		}
		return nil
	})
}

func (cpu *CPU) residual(post []float32) {
	if post != nil {
		normRows(cpu.normalized, cpu.normalized, post, cpu.w.Config.Epsilon)
	}
	for i, v := range cpu.normalized {
		cpu.x[i] += v
	}
}

func rms(dst, x, weight []float32, epsilon float32) {
	inv := float32(1 / math.Sqrt(float64(linalg.Dot(x, x))/float64(len(x))+float64(epsilon)))
	for i, v := range x {
		dst[i] = v * inv * weight[i]
	}
}

func normRows(dst, x, weight []float32, epsilon float32) {
	d := len(weight)
	for len(x) > 0 {
		rms(dst[:d], x[:d], weight, epsilon)
		dst, x = dst[d:], x[d:]
	}
}

func sigmoid(x float32) float32 {
	return float32(1 / (1 + math.Exp(-float64(x))))
}

func swiglu(dst, gate, up []float32) {
	for i, v := range gate {
		dst[i] = v * sigmoid(v) * up[i]
	}
}

func activate(buf []float32, n, width int, fused bool) {
	stride, offset := width, n*width
	if fused {
		stride, offset = 2*width, width
	}
	// Take the same columns in every row: compacting [gate, up] in place
	// overwrites earlier rows only after those columns have been consumed.
	work := func(start, end int) error {
		for i := range n {
			swiglu(buf[i*width+start:i*width+end], buf[i*stride+start:i*stride+end], buf[i*stride+offset+start:])
		}
		return nil
	}
	if n*width >= 1<<16 {
		parallelRows(width, work)
	} else {
		work(0, width)
	}
}
