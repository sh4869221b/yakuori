package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/townsendmerino/aikit/v2/linalg"
	"github.com/townsendmerino/aikit/v2/safetensors"
)

type plamoConfig struct {
	ModelType      string          `json:"model_type"`
	Linear         string          `json:"linear_type"`
	Quantization   json.RawMessage `json:"quantization_config"`
	ScaleEmbedding bool            `json:"scale_embedding"`
	Tied           bool            `json:"tie_word_embeddings"`
	Hidden         int             `json:"hidden_size"`
	Intermediate   int             `json:"intermediate_size"`
	Heads          int             `json:"num_attention_heads"`
	KVHeads        int             `json:"num_key_value_heads"`
	HeadDim        int             `json:"head_dim"`
	Blocks         int             `json:"num_hidden_layers"`
	Vocab          int             `json:"vocab_size"`
	Context        int             `json:"max_position_embeddings"`
	Window         int             `json:"window_size"`
	Period         int             `json:"sliding_window_pattern"`
	Epsilon        float32         `json:"rms_norm_eps"`
	Rope           struct {
		Full  rope `json:"full_attention"`
		Local rope `json:"sliding_attention"`
	} `json:"rope_parameters"`
}

func loadSafetensors(ctx context.Context, dir string) (_ *Weights, err error) {
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return nil, err
	}
	var p plamoConfig
	if err = json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.ModelType != "plamo3" || p.Linear != "normal" || p.ScaleEmbedding || (p.Quantization != nil && string(p.Quantization) != "null") {
		return nil, errors.New("expected an original PLaMo 3 Translate checkpoint")
	}
	c := Config{ModelType: p.ModelType, MaxPositions: p.Context, Hidden: p.Hidden, Heads: p.Heads,
		KVHeads: p.KVHeads, HeadDim: p.HeadDim, RotaryDim: p.HeadDim, Intermediate: p.Intermediate,
		Vocab: p.Vocab, Window: p.Window, Epsilon: p.Epsilon, Tied: p.Tied}
	w, err := makeWeights(c, p.Blocks, p.Period, p.Rope.Full, p.Rope.Local)
	if err != nil {
		return nil, err
	}
	var st *safetensors.SafetensorsFile
	index := filepath.Join(dir, "model.safetensors.index.json")
	if _, err = os.Stat(index); errors.Is(err, os.ErrNotExist) {
		st, err = safetensors.OpenSafetensorsMmap(filepath.Join(dir, "model.safetensors"))
	} else if err == nil {
		st, err = safetensors.OpenSafetensorsShardedMmap(index)
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, st.Close()) }()

	// PFN stores learned deviations from an RMS scale. GGUF's converter has
	// already added these offsets, so this transformation is directory-only.
	norm := func(name string, n int, offset float32) []float32 {
		if err != nil {
			return nil
		}
		var v []float32
		v, err = st.TensorF32(name+".weight", n)
		if err != nil {
			return nil
		}
		out := make([]float32, n)
		for j, s := range v {
			out[j] = s + offset
		}
		return out
	}
	mat := func(name string, rows, cols int, table bool) Matrix {
		if err != nil {
			return Matrix{}
		}
		var m Matrix
		name += ".weight"
		m, err = readSafetensor(ctx, st, name, rows, cols, table)
		if err == nil {
			err = st.ReleaseTensors(name)
		}
		return m
	}
	w.Norm = norm("model.norm", c.Hidden, 1)
	w.Embed = mat("model.embed_tokens", c.Vocab, c.Hidden, true)
	if c.Tied {
		w.Output = w.Embed
	} else {
		w.Output = mat("lm_head", c.Vocab, c.Hidden, true)
	}
	q := c.Heads * c.HeadDim
	kv := c.KVHeads * c.HeadDim
	for i := range w.Layers {
		if err != nil {
			return nil, err
		}
		l := &w.Layers[i]
		base := fmt.Sprintf("model.layers.layers.%d.", i)
		l.AttnNorm = norm(base+"pre_mixer_norm", c.Hidden, 1)
		l.PostAttnNorm = norm(base+"post_mixer_norm", c.Hidden, 1.0/5)
		l.FFNNorm = norm(base+"pre_mlp_norm", c.Hidden, 1)
		l.PostFFNNorm = norm(base+"post_mlp_norm", c.Hidden, float32(1/math.Pow(5, 1.5)))
		l.QNorm = norm(base+"mixer.q_norm", c.HeadDim, 1)
		l.KNorm = norm(base+"mixer.k_norm", c.HeadDim, 1)
		l.QKV = mat(base+"mixer.qkv_proj", q+2*kv, c.Hidden, false)
		l.O = mat(base+"mixer.o_proj", c.Hidden, q, false)
		l.GateUp = mat(base+"mlp.gate_up_proj", 2*c.Intermediate, c.Hidden, false)
		l.Down = mat(base+"mlp.down_proj", c.Hidden, c.Intermediate, false)
	}
	if err != nil {
		return nil, err
	}
	return w, nil
}

func readSafetensor(ctx context.Context, st *safetensors.SafetensorsFile, name string, rows, cols int, table bool) (Matrix, error) {
	if err := ctx.Err(); err != nil {
		return Matrix{}, err
	}
	t, err := st.Tensor(name)
	if err != nil {
		return Matrix{}, err
	}
	if !slices.Equal(t.Shape, []int{rows, cols}) {
		return Matrix{}, fmt.Errorf("unexpected shape for %s: %v", name, t.Shape)
	}
	if t.DType == "F32" {
		// Keep the full precision of float reference checkpoints.
		data, err := t.Float32s()
		if err != nil {
			return Matrix{}, err
		}
		return Matrix{WeightMat: linalg.WrapF32(slices.Clone(data), rows, cols)}, nil
	}
	if t.DType != "BF16" {
		return Matrix{}, fmt.Errorf("unsupported PLaMo tensor %s dtype %s", name, t.DType)
	}
	data, err := t.Uint16s()
	if err != nil {
		return Matrix{}, err
	}
	if len(data) != rows*cols {
		return Matrix{}, fmt.Errorf("truncated PLaMo tensor %s", name)
	}
	return quantize(ctx, rows, cols, table, func(start int, dst []float32) error {
		for j, b := range data[start : start+len(dst)] {
			dst[j] = linalg.BF16ToF32(b)
		}
		return nil
	})
}
