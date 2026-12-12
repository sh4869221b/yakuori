package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
)

func Load(ctx context.Context, path string) (*Weights, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return loadSafetensors(ctx, path)
	}
	return loadGGUF(ctx, path)
}

type rope struct {
	Type     string  `json:"rope_type"`
	Base     float64 `json:"rope_theta"`
	Factor   float64 `json:"factor"`
	Original float64 `json:"original_max_position_embeddings"`
	Fast     float64 `json:"beta_fast"`
	Slow     float64 `json:"beta_slow"`
	Truncate bool    `json:"truncate"`
}

// PFN's full-attention layers interpolate frequencies using fractional YaRN
// boundaries. The concentration scales both Q and K after rotation.
func (r rope) coefficients(dim int) ([]float32, float32, error) {
	if !(r.Base > 1) || math.IsInf(r.Base, 0) {
		return nil, 0, errors.New("invalid rotary base")
	}
	frequencies := make([]float32, dim/2)
	for i := range frequencies {
		frequencies[i] = float32(math.Pow(r.Base, -float64(i)/float64(len(frequencies))))
	}
	if r.Type == "default" {
		return frequencies, 1, nil
	}
	if r.Type != "yarn" || r.Truncate || !(r.Factor >= 1 && r.Fast > r.Slow && r.Slow > 0 && r.Original > 0) || math.IsInf(r.Factor, 0) {
		return nil, 0, errors.New("unsupported rotary scaling")
	}
	boundary := func(beta float64) float64 {
		return float64(len(frequencies)) * math.Log(r.Original/(2*math.Pi*beta)) / math.Log(r.Base)
	}
	lo, hi := boundary(r.Fast), boundary(r.Slow)
	if !(lo > 0 && hi > lo && hi < float64(len(frequencies)-1)) {
		return nil, 0, errors.New("invalid YaRN frequency range")
	}
	for i, inv := range frequencies {
		ramp := min(1, max(0, (float64(i)-lo)/(hi-lo)))
		frequencies[i] = inv * float32(1-ramp+ramp/r.Factor)
	}
	return frequencies, float32(1 + 0.1*math.Log(r.Factor)), nil
}

func makeWeights(c Config, blocks, period int, full, local rope) (*Weights, error) {
	// Bound dimensions before computing products or allocating layer buffers.
	if c.Hidden <= 0 || c.Hidden > 65536 || c.Intermediate <= 0 || c.Intermediate > 1<<18 ||
		c.Vocab <= 0 || c.Vocab > 1<<20 || c.Heads <= 0 || c.Heads > 256 ||
		c.KVHeads <= 0 || c.Heads%c.KVHeads != 0 || c.HeadDim <= 0 || c.HeadDim > 512 ||
		c.RotaryDim <= 0 || c.RotaryDim > c.HeadDim || c.RotaryDim%2 != 0 ||
		c.MaxPositions <= 0 || blocks <= 0 || blocks > 256 || !(c.Epsilon > 0 && c.Epsilon < 1) {
		return nil, fmt.Errorf("invalid %s decoder dimensions", c.ModelType)
	}
	freq, scale, err := full.coefficients(c.RotaryDim)
	if err != nil {
		return nil, err
	}
	var localFreq []float32
	if c.ModelType == "plamo3" {
		if period <= 0 || c.Window <= 0 || local.Type != "default" {
			return nil, errors.New("invalid PLaMo sliding attention configuration")
		}
		localFreq, _, err = local.coefficients(c.RotaryDim)
		if err != nil {
			return nil, err
		}
	}
	w := &Weights{Config: c, Layers: make([]Layer, blocks)}
	for i := range w.Layers {
		l := &w.Layers[i]
		l.RoPE, l.RopeScale = freq, scale
		if localFreq != nil && (i+1)%period != 0 {
			l.Window, l.RoPE, l.RopeScale = c.Window, localFreq, 1
		}
	}
	return w, nil
}
