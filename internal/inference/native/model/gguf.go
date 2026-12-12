package model

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/townsendmerino/aikit/v2/gguf"
	"github.com/townsendmerino/aikit/v2/linalg"
	"github.com/townsendmerino/aikit/v2/mmap"
)

type ggufReader struct {
	*gguf.GGUFFile
	ctx context.Context
	raw []byte
	low map[string][]byte
	err error
}

func loadGGUF(ctx context.Context, path string) (_ *Weights, err error) {
	raw, err := mmap.MapReadOnly(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, mmap.Unmap(raw))
		}
	}()
	file, err := gguf.OpenGGUFBytes(raw)
	if err != nil {
		return nil, err
	}
	g := ggufReader{GGUFFile: file, ctx: ctx, raw: raw}
	w, err := g.dimensions()
	if err != nil {
		return nil, err
	}
	c := w.Config
	w.Norm = g.vector("output_norm.weight", c.Hidden)
	w.Embed = g.matrix("token_embd.weight", c.Vocab, c.Hidden)
	if c.Tied {
		w.Output = w.Embed
	} else {
		w.Output = g.matrix("output.weight", c.Vocab, c.Hidden)
	}
	for i := range w.Layers {
		if g.err != nil {
			return nil, g.err
		}
		p := fmt.Sprintf("blk.%d.", i)
		l := &w.Layers[i]
		l.AttnNorm = g.vector(p+"attn_norm.weight", c.Hidden)
		l.Down = g.matrix(p+"ffn_down.weight", c.Hidden, c.Intermediate)
		switch c.ModelType {
		case "plamo3":
			l.QKV = g.matrix(p+"attn_qkv.weight", (c.Heads+2*c.KVHeads)*c.HeadDim, c.Hidden)
			l.O = g.matrix(p+"attn_output.weight", c.Hidden, c.Heads*c.HeadDim)
			l.QNorm = g.vector(p+"attn_q_norm.weight", c.HeadDim)
			l.KNorm = g.vector(p+"attn_k_norm.weight", c.HeadDim)
			l.PostAttnNorm = g.vector(p+"post_attention_norm", c.Hidden)
			l.FFNNorm = g.vector(p+"ffn_norm.weight", c.Hidden)
			l.PostFFNNorm = g.vector(p+"post_ffw_norm", c.Hidden)
			l.GateUp = g.matrix(p+"ffn_up.weight", 2*c.Intermediate, c.Hidden)
		default:
			g.qwenLayer(c, p, l)
		}
	}
	if g.err != nil {
		return nil, g.err
	}
	// The tokenizer reads its metadata separately. Only mapped tensors need
	// to remain resident while the decoder is alive.
	file.Metadata = nil
	w.close = func() error { return mmap.Unmap(raw) }
	return w, nil
}

func (g *ggufReader) dimensions() (*Weights, error) {
	arch, _ := g.Str("general.architecture")
	if arch != "plamo3" && arch != "qwen2" && arch != "qwen35" {
		return nil, fmt.Errorf("unsupported GGUF architecture %q", arch)
	}
	number := func(key string) int { v, _ := g.Uint(arch + "." + key); return int(v) }
	real := func(key string) float64 { v, _ := g.Float(arch + "." + key); return v }
	dims, ok := g.Dims("token_embd.weight")
	if !ok || len(dims) != 2 {
		return nil, errors.New("invalid GGUF embedding table")
	}
	c := Config{ModelType: arch, Hidden: number("embedding_length"), Vocab: dims[1],
		MaxPositions: number("context_length"), Intermediate: number("feed_forward_length"),
		Heads: number("attention.head_count"), KVHeads: number("attention.head_count_kv"),
		HeadDim: number("attention.key_length"), Epsilon: float32(real("attention.layer_norm_rms_epsilon")),
		Tied: !g.Has("output.weight")}
	if c.HeadDim == 0 && arch == "qwen2" && c.Heads > 0 && c.Hidden%c.Heads == 0 {
		c.HeadDim = c.Hidden / c.Heads
	}
	if valueDim := number("attention.value_length"); valueDim != 0 && valueDim != c.HeadDim {
		return nil, errors.New("unsupported GGUF value head dimension")
	}
	c.RotaryDim = c.HeadDim
	full := rope{Type: "default", Base: real("rope.freq_base")}
	local := rope{Type: "default"}
	period := 0
	blocks := number("block_count")
	switch arch {
	case "plamo3":
		c.Window = number("attention.sliding_window")
		period = number("attention.sliding_window_pattern")
		local.Base = real("rope.freq_base_swa")
		full.Type, _ = g.Str("plamo3.rope.scaling.type")
		full.Original = float64(number("rope.scaling.original_context_length"))
		full.Factor = real("rope.scaling.factor")
		full.Fast = real("rope.scaling.yarn_beta_fast")
		full.Slow = real("rope.scaling.yarn_beta_slow")
		full.Truncate, _ = g.Metadata["plamo3.rope.scaling.yarn_truncate"].(bool)
	case "qwen35":
		// Multi-token prediction blocks are not part of the causal decoder.
		next := number("nextn_predict_layers")
		if next < 0 || blocks <= next {
			return nil, errors.New("invalid Index layer count")
		}
		blocks -= next
		c.RotaryDim = number("rope.dimension_count")
		c.SSMHeads = number("ssm.time_step_rank")
		c.SSMKeyHeads = number("ssm.group_count")
		c.SSMHeadDim = number("ssm.state_size")
		c.ConvKernel = number("ssm.conv_kernel")
		if c.SSMHeads <= 0 || c.SSMHeads > 256 || c.SSMKeyHeads != c.SSMHeads || c.SSMHeadDim <= 0 ||
			c.SSMHeadDim > 512 || c.SSMHeads*c.SSMHeadDim != number("ssm.inner_size") || c.ConvKernel <= 0 || c.ConvKernel > 64 {
			return nil, errors.New("unsupported Index recurrent dimensions")
		}
	}
	w, err := makeWeights(c, blocks, period, full, local)
	if err != nil {
		return nil, err
	}
	if arch == "qwen35" {
		recurrent, _ := g.Metadata["qwen35.attention.recurrent_layers"].([]any)
		if len(recurrent) < blocks {
			return nil, errors.New("missing Index recurrent layer types")
		}
		for i := range blocks {
			linear, ok := recurrent[i].(bool)
			if !ok {
				return nil, errors.New("invalid Index recurrent layer type")
			}
			if linear {
				w.Layers[i].Recurrent = &SSM{}
			}
		}
	}
	return w, nil
}

func (g *ggufReader) qwenLayer(c Config, p string, l *Layer) {
	l.Gate = g.matrix(p+"ffn_gate.weight", c.Intermediate, c.Hidden)
	l.Up = g.matrix(p+"ffn_up.weight", c.Intermediate, c.Hidden)
	q, kv := c.Heads*c.HeadDim, c.KVHeads*c.HeadDim
	if c.ModelType == "qwen2" {
		l.FFNNorm = g.vector(p+"ffn_norm.weight", c.Hidden)
		l.QBias = g.vector(p+"attn_q.bias", q)
		l.KBias = g.vector(p+"attn_k.bias", kv)
		l.VBias = g.vector(p+"attn_v.bias", kv)
	} else {
		l.FFNNorm = g.vector(p+"post_attention_norm.weight", c.Hidden)
		if s := l.Recurrent; s != nil {
			n := c.SSMHeads * c.SSMHeadDim
			l.QKV = g.matrix(p+"attn_qkv.weight", 3*n, c.Hidden)
			s.Gate = g.matrix(p+"attn_gate.weight", n, c.Hidden)
			s.Alpha = g.matrix(p+"ssm_alpha.weight", c.SSMHeads, c.Hidden)
			s.Beta = g.matrix(p+"ssm_beta.weight", c.SSMHeads, c.Hidden)
			s.A = g.vector(p+"ssm_a", c.SSMHeads)
			s.DT = g.vector(p+"ssm_dt.bias", c.SSMHeads)
			s.Conv = g.vector(p+"ssm_conv1d.weight", c.ConvKernel, 3*n)
			s.Norm = g.vector(p+"ssm_norm.weight", c.SSMHeadDim)
			l.O = g.matrix(p+"ssm_out.weight", c.Hidden, n)
			return
		}
		l.QNorm = g.vector(p+"attn_q_norm.weight", c.HeadDim)
		l.KNorm = g.vector(p+"attn_k_norm.weight", c.HeadDim)
		q *= 2 // Each query head is immediately followed by its output gate.
	}
	l.Q = g.matrix(p+"attn_q.weight", q, c.Hidden)
	l.K = g.matrix(p+"attn_k.weight", kv, c.Hidden)
	l.V = g.matrix(p+"attn_v.weight", kv, c.Hidden)
	l.O = g.matrix(p+"attn_output.weight", c.Hidden, c.Heads*c.HeadDim)
}

func (g *ggufReader) dimensionsMatch(name string, want ...int) bool {
	if g.err != nil {
		return false
	}
	if g.err = g.ctx.Err(); g.err != nil {
		return false
	}
	got, ok := g.Dims(name)
	if !ok || !slices.Equal(got, want) {
		g.err = fmt.Errorf("GGUF tensor %q has shape %v, expected %v", name, got, want)
		return false
	}
	return true
}

func (g *ggufReader) vector(name string, shape ...int) []float32 {
	if !g.dimensionsMatch(name, shape...) {
		return nil
	}
	var data []float32
	_, data, g.err = g.Tensor(name)
	return data
}

func (g *ggufReader) matrix(name string, rows, cols int) Matrix {
	if !g.dimensionsMatch(name, cols, rows) {
		return Matrix{}
	}
	m, err := g.readMatrix(name, rows, cols)
	if err != nil {
		g.err = fmt.Errorf("GGUF tensor %q: %w", name, err)
	}
	return m
}

func (g *ggufReader) readMatrix(name string, rows, cols int) (Matrix, error) {
	for _, format := range []struct {
		raw  func(string) ([]int, []byte, bool, error)
		wrap func([]byte, int, int) (linalg.WeightMat, error)
	}{{g.Q4KRaw, linalg.WrapQ4K}, {g.Q5KRaw, linalg.WrapQ5K}, {g.Q6KRaw, linalg.WrapQ6K}} {
		_, data, ok, err := format.raw(name)
		if err != nil {
			return Matrix{}, err
		}
		if ok {
			w, err := format.wrap(data, rows, cols)
			return Matrix{WeightMat: w}, err
		}
	}
	_, read, err := g.RowDequantizer(name)
	if err != nil {
		return Matrix{}, err
	}
	n, _ := g.TensorBytes(name)
	if cols%256 == 0 && (n == rows*cols/256*84 || n == rows*cols/256*110) {
		if g.low == nil {
			g.low, err = lowBitBlocks(g.GGUFFile, g.raw)
			if err != nil {
				return Matrix{}, err
			}
		}
		if data := g.low[name]; data != nil {
			kind := KindQ2K
			if n == rows*cols/256*110 {
				kind = KindQ3K
			}
			return Matrix{Raw: data, kind: kind, rows: rows, cols: cols, read: read}, nil
		}
	}
	return quantize(g.ctx, rows, cols, name == "token_embd.weight" || name == "output.weight", read)
}
