package model

import (
	"encoding/binary"

	"github.com/townsendmerino/aikit/v2/linalg"
)

// Each packed byte contributes to four 16-value groups, with 32 elements
// between their first columns. Unpack all four planes together so shifts are
// constant and Q3_K's high bits do not require data-dependent branches.
func (m *Matrix) unpack(row int, dst []float32) {
	blocks := m.cols / 256
	if m.kind == KindQ2K {
		data := m.Raw[row*blocks*84:]
		for b := range blocks {
			q2Block(data[b*84:(b+1)*84], dst[b*256:(b+1)*256])
		}
	} else {
		data := m.Raw[row*blocks*110:]
		for b := range blocks {
			q3Block(data[b*110:(b+1)*110], dst[b*256:(b+1)*256])
		}
	}
}

func q2Block(data []byte, dst []float32) {
	d := linalg.F16ToF32(binary.LittleEndian.Uint16(data[80:]))
	minimum := linalg.F16ToF32(binary.LittleEndian.Uint16(data[82:]))
	levels := func(encoded byte) [4]float32 {
		step, bias := d*float32(encoded&15), minimum*float32(encoded>>4)
		return [4]float32{0*step - bias, step - bias, 2*step - bias, 3*step - bias}
	}
	for g := range 4 {
		i := (g/2)*8 + g%2
		a, b, c, e := levels(data[i]), levels(data[i+2]), levels(data[i+4]), levels(data[i+6])
		o := dst[16*i : 16*i+112]
		for j, q := range data[16+g*16 : 32+g*16] {
			o[j] = a[q&3]
			o[32+j] = b[q>>2&3]
			o[64+j] = c[q>>4&3]
			o[96+j] = e[q>>6]
		}
	}
}

func q3Block(data []byte, dst []float32) {
	d := linalg.F16ToF32(binary.LittleEndian.Uint16(data[108:]))
	scale := func(i int) float32 {
		s := data[96+i%8]>>uint(4*(i/8))&15 | (data[104+i%4]>>uint(2*(i/4))&3)<<4
		return d * float32(int32(s)-32)
	}
	for g := range 4 {
		i := (g/2)*8 + g%2
		s0, s1, s2, s3 := scale(i), scale(i+2), scale(i+4), scale(i+6)
		o := dst[16*i : 16*i+112]
		hm := data[16*(g%2) : 16*(g%2)+16]
		for j, q := range data[32+g*16 : 48+g*16] {
			h := ^hm[j] >> uint(4*(g/2))
			o[j] = s0 * float32(int32(q&3)-int32(h&1)<<2)
			o[32+j] = s1 * float32(int32(q>>2&3)-int32(h&2)<<1)
			o[64+j] = s2 * float32(int32(q>>4&3)-int32(h&4))
			o[96+j] = s3 * float32(int32(q>>6)-int32(h&8)>>1)
		}
	}
}
