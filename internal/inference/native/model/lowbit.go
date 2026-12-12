package model

import (
	"encoding/binary"
	"errors"

	"github.com/townsendmerino/aikit/v2/gguf"
)

// aikit exposes raw K blocks starting at Q4_K. For Q2_K and Q3_K keep the
// file representation as well: expanding the 31B model to four bits would
// exceed the GPU's VRAM. The directory and values have already been decoded
// and bounds-checked by OpenGGUFBytes on this same read-only mapping.
func lowBitBlocks(g *gguf.GGUFFile, raw []byte) (map[string][]byte, error) {
	le := binary.LittleEndian
	if uint64(len(g.Metadata)) != le.Uint64(raw[16:]) || uint64(len(g.Names())) != le.Uint64(raw[8:]) {
		return nil, errors.New("duplicate GGUF metadata keys or tensor names")
	}
	pos := 24
	for k, v := range g.Metadata {
		pos += 8 + len(k) + 4 + encodedSize(v)
	}
	offsets := make(map[string]uint64)
	for range le.Uint64(raw[8:]) {
		n := int(le.Uint64(raw[pos:]))
		pos += 8
		name := raw[pos : pos+n]
		pos += n
		rank := int(le.Uint32(raw[pos:]))
		pos += 4 + 8*rank
		kind := le.Uint32(raw[pos:])
		pos += 4
		if kind == 10 || kind == 11 { // GGML_TYPE_Q2_K, GGML_TYPE_Q3_K
			offsets[string(name)] = le.Uint64(raw[pos:])
		}
		pos += 8
	}
	align, _ := g.Uint("general.alignment")
	if align == 0 {
		align = 32
	}
	start := uint64(pos)
	if rem := start % align; rem != 0 {
		start += align - rem
	}
	data := raw[start:]
	blocks := make(map[string][]byte, len(offsets))
	for name, off := range offsets {
		size, ok := g.TensorBytes(name)
		if !ok || off > uint64(len(data)) || size > len(data)-int(off) {
			return nil, errors.New("invalid GGUF low-bit tensor range")
		}
		blocks[name] = data[off : int(off)+size]
	}
	return blocks, nil
}

func encodedSize(v any) int {
	switch x := v.(type) {
	case string:
		return 8 + len(x)
	case []any:
		n := 12 // element type and count
		for _, item := range x {
			n += encodedSize(item)
		}
		return n
	default:
		return binary.Size(x)
	}
}
