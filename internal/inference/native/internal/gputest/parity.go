//go:build (gpu || cuda) && linux && amd64

// Package gputest checks resident forward implementations against the CPU runtime.
package gputest

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/sh4869221b/yakuori/internal/inference/native/model"
	"github.com/townsendmerino/aikit/v2/linalg"
)

type Device interface {
	model.Forwarder
	Close() error
}

// Compare checks batched prefill, one-token decode, and a fresh request.
func Compare(t *testing.T, newDevice func(*model.Weights, int) (Device, error)) {
	t.Helper()
	for _, family := range []string{"plamo3", "qwen35"} {
		t.Run(family, func(t *testing.T) {
			w := tinyModel(family)
			d, err := newDevice(w, w.Config.MaxPositions)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := d.Close(); err != nil {
					t.Error(err)
				}
			})
			cpu := model.NewCPU(w)
			ids := make([]int, model.CPUChunk+5)
			for i := range ids {
				ids[i] = (i*7 + 3) % w.Config.Vocab
			}
			compare := func(tokens []int, pos int) {
				t.Helper()
				got, err := d.Forward(t.Context(), tokens, pos)
				if err != nil {
					t.Fatal(err)
				}
				want, err := cpu.Forward(t.Context(), tokens, pos)
				if err != nil {
					t.Fatal(err)
				}
				for i := range want {
					if diff := math.Abs(float64(got[i] - want[i])); !(diff < 0.001) {
						t.Fatalf("pos=%d, logit %d got %.7g, want %.7g", pos, i, got[i], want[i])
					}
				}
			}
			compare(ids, 0)
			compare([]int{2}, len(ids))
			compare(ids[:4], 0)
		})
	}
}

func tinyModel(family string) *model.Weights {
	const hidden, heads, kvHeads, dim, ffn, vocab = 8, 2, 1, 4, 12, 16
	c := model.Config{
		ModelType: family, MaxPositions: 80, Hidden: hidden, Heads: heads, KVHeads: kvHeads,
		HeadDim: dim, RotaryDim: dim, Intermediate: ffn, Vocab: vocab, Epsilon: 1e-6, Tied: true,
	}
	random := rand.New(rand.NewPCG(1, 2))
	vector := func(size int, center float32) []float32 {
		out := make([]float32, size)
		for i := range out {
			out[i] = center + 0.3*(random.Float32()-.5)
		}
		return out
	}
	weight := func(rows, cols int) model.Matrix {
		return model.Matrix{WeightMat: linalg.WrapF32(vector(rows*cols, 0), rows, cols)}
	}
	embed := weight(vocab, hidden)
	l := model.Layer{
		AttnNorm: vector(hidden, 1), FFNNorm: vector(hidden, 1),
		QNorm: vector(dim, 1), KNorm: vector(dim, 1), RoPE: []float32{1, .1}, RopeScale: 1,
		O: weight(hidden, heads*dim), Down: weight(hidden, ffn),
	}
	var layers []model.Layer
	if family == "plamo3" {
		l.QKV = weight((heads+2*kvHeads)*dim, hidden)
		l.GateUp = weight(2*ffn, hidden)
		l.PostAttnNorm, l.PostFFNNorm = vector(hidden, .2), vector(hidden, .09)
		layers = []model.Layer{l, l}
		layers[0].Window, layers[0].RopeScale = 3, 1.1
	} else {
		c.SSMHeads, c.SSMKeyHeads, c.SSMHeadDim, c.ConvKernel = heads, heads, dim, 4
		l.Q, l.K, l.V = weight(2*heads*dim, hidden), weight(kvHeads*dim, hidden), weight(kvHeads*dim, hidden)
		l.Gate, l.Up = weight(ffn, hidden), weight(ffn, hidden)
		s := l
		s.Q, s.K, s.V = model.Matrix{}, model.Matrix{}, model.Matrix{}
		const n = heads * dim
		s.QKV = weight(3*n, hidden)
		s.Recurrent = &model.SSM{
			Gate: weight(n, hidden), Alpha: weight(heads, hidden), Beta: weight(heads, hidden),
			Conv: vector(3*n*c.ConvKernel, 0), A: vector(heads, -.8),
			DT: vector(heads, 0), Norm: vector(dim, 1),
		}
		layers = []model.Layer{s, l}
	}
	return &model.Weights{Config: c, Embed: embed, Output: embed, Norm: vector(hidden, 1), Layers: layers}
}
