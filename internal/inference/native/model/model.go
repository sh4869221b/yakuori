// Package model loads translation checkpoints and evaluates their decoder blocks.
package model

import "github.com/townsendmerino/aikit/v2/linalg"

// Config contains dimensions shared by the CPU and resident GPU kernels.
type Config struct {
	ModelType                                                string
	MaxPositions, Hidden, Heads, KVHeads, HeadDim, RotaryDim int
	Intermediate, Vocab, Window                              int
	Epsilon                                                  float32
	Tied                                                     bool
	SSMHeads, SSMKeyHeads, SSMHeadDim, ConvKernel            int
}

type Weights struct {
	Config        Config
	Embed, Output Matrix
	Norm          []float32
	Layers        []Layer
	close         func() error
}

// Layer uses the checkpoint's original projection layout. PLaMo uses fused
// [Q; K; V] and [gate; up] matrices and a second RMS norm before each residual.
type Layer struct {
	AttnNorm, PostAttnNorm, FFNNorm, PostFFNNorm []float32
	QNorm, KNorm                                 []float32
	QBias, KBias, VBias                          []float32
	QKV, Q, K, V, O                              Matrix
	GateUp, Gate, Up, Down                       Matrix
	Window                                       int       // zero for global attention
	RoPE                                         []float32 // inverse frequencies for split-half rotary pairs
	RopeScale                                    float32
	Recurrent                                    *SSM
}

// SSM holds Index's gated delta network. The mixed input and output projections
// are Layer.QKV and Layer.O. Conv is laid out as [channel, tap], oldest first.
type SSM struct {
	Gate, Alpha, Beta Matrix
	Conv, A, DT, Norm []float32
}

// Matrix retains GGUF K blocks in file order. Q2_K and Q3_K have no native
// WeightMat representation, so their input and output dimensions live here.
type Matrix struct {
	linalg.WeightMat
	Raw        []byte
	read       func(start int, dst []float32) error
	kind       linalg.Kind
	rows, cols int
}

const (
	KindQ2K linalg.Kind = "q2k"
	KindQ3K linalg.Kind = "q3k"
)

func (m *Matrix) Rows() int {
	if m.Raw != nil {
		return m.rows
	}
	return m.WeightMat.Rows()
}

func (m *Matrix) Cols() int {
	if m.Raw != nil {
		return m.cols
	}
	return m.WeightMat.Cols()
}

func (m *Matrix) Kind() linalg.Kind {
	if m.Raw != nil {
		return m.kind
	}
	return m.WeightMat.Kind()
}

func (w *Weights) Close() error {
	if w.close == nil {
		return nil
	}
	closeFile := w.close
	w.close = nil
	return closeFile()
}
