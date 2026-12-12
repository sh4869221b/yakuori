package model

import (
	"bytes"
	"encoding/binary"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/townsendmerino/aikit/v2/gguf"
)

// The GPU consumes the original blocks and the CPU expands those same
// blocks. Check both views of a mixed file with nondefault alignment.
func TestLowBitGGUF(t *testing.T) {
	raw := []byte("GGUF")
	put32 := func(n uint32) { raw = binary.LittleEndian.AppendUint32(raw, n) }
	put64 := func(n uint64) { raw = binary.LittleEndian.AppendUint64(raw, n) }
	putString := func(v string) { put64(uint64(len(v))); raw = append(raw, v...) }
	put32(3)
	put64(2)
	put64(2)
	putString("general.alignment")
	put32(4)
	put32(64)
	putString("tokenizer.ggml.tokens")
	put32(9)
	put32(8)
	put64(2)
	putString("a")
	putString("翻訳")
	for i, name := range []string{"q2", "q3"} {
		putString(name)
		put32(2)
		put64(256)
		put64(1)
		put32(uint32(10 + i))
		put64(uint64(i * 128))
	}
	raw = append(raw, make([]byte, (-len(raw))&63)...)
	// Q2_K has unit scales and all twos. Q3_K with all code bytes zero
	// has scale -32 and value -4. The binary16 multiplier is one in both.
	q2 := append(bytes.Repeat([]byte{1}, 16), bytes.Repeat([]byte{0xaa}, 64)...)
	q2 = append(q2, 0, 0x3c, 0, 0)
	q3 := make([]byte, 110)
	q3[109] = 0x3c
	raw = append(raw, q2...)
	raw = append(raw, make([]byte, 128-len(q2))...)
	raw = append(raw, q3...)
	file, err := gguf.OpenGGUFBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	g := ggufReader{GGUFFile: file, ctx: t.Context(), raw: raw}
	in := make([]float32, 256)
	for i := range in {
		in[i] = 1
	}
	random := rand.New(rand.NewPCG(17, 31))
	for _, tt := range []struct {
		name string
		data []byte
		want float32
	}{{"q2", q2, 512}, {"q3", q3, 32768}} {
		m := g.matrix(tt.name, 1, 256)
		if g.err != nil || !bytes.Equal(m.Raw, tt.data) {
			t.Fatalf("%s raw blocks, err=%v", tt.name, g.err)
		}
		out := make([]float32, 1)
		if err := new(CPU).mul(t.Context(), &m, in, out, 1); err != nil || out[0] != tt.want {
			t.Fatalf("%s projection=%v want %g, err=%v", tt.name, out, tt.want, err)
		}
		// Vary all bit planes and group scales independently. Keep the
		// binary16 block scales finite for an exact comparison with aikit.
		got, ref := make([]float32, 256), make([]float32, 256)
		for range 32 {
			for i := range m.Raw {
				m.Raw[i] = byte(random.Uint32())
			}
			m.Raw[len(m.Raw)-1] &= 0xfb
			if m.Kind() == KindQ2K {
				m.Raw[81] &= 0xfb
			}
			if err := m.read(0, ref); err != nil {
				t.Fatal(err)
			}
			m.unpack(0, got)
			if !slices.Equal(got, ref) {
				t.Fatalf("%s CPU unpack differs from GGUF weights", tt.name)
			}
		}
	}
}
