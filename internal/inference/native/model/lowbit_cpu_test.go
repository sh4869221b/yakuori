package model

import (
	"fmt"
	"math/rand/v2"
	"os"
	"testing"
)

// Use actual projection shapes and block distributions, with synthetic
// activations, to separate unpack and multiply costs from model loading.
func BenchmarkLowBitProjection(b *testing.B) {
	path := os.Getenv("YAKUORI_PLAMO_MODEL")
	if path == "" {
		b.Skip("set YAKUORI_PLAMO_MODEL to the 31B Q2_K GGUF")
	}
	w, err := Load(b.Context(), path)
	if err != nil {
		b.Fatal(err)
	}
	defer w.Close()
	random := rand.New(rand.NewPCG(1, 2))
	for _, m := range []*Matrix{&w.Layers[0].GateUp, &w.Layers[0].Down} {
		if m.Raw == nil {
			b.Skip("requires Q2_K/Q3_K projections")
		}
		for _, n := range []int{1, 26} {
			x := make([]float32, n*m.cols)
			for j := range x {
				x[j] = random.Float32() - 0.5
			}
			dst := make([]float32, n*m.rows)
			cpu := NewCPU(w)
			b.Run(fmt.Sprintf("%s/rows-%d", m.Kind(), n), func(b *testing.B) {
				b.SetBytes(int64(len(m.Raw)))
				for b.Loop() {
					if err := cpu.mul(b.Context(), m, x, dst, n); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
