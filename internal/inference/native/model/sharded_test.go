package model

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Uniform attention over one-hot value vectors makes the live window visible
// directly in the logits. No separate output weight is present in either shard.
func TestTiedShardedPlamo(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("config.json", []byte(`{
		"model_type":"plamo3","linear_type":"normal","tie_word_embeddings":true,
		"hidden_size":4,"intermediate_size":4,"vocab_size":4,"num_hidden_layers":1,
		"num_attention_heads":1,"head_dim":4,"num_key_value_heads":1,"rms_norm_eps":0.000001,
		"max_position_embeddings":128,"window_size":2,"sliding_window_pattern":2,
		"rope_parameters":{"full_attention":{"rope_type":"default","rope_theta":1000000},
			"sliding_attention":{"rope_type":"default","rope_theta":10000}}
	}`))
	index := map[string]string{}
	header := map[string]any{}
	var data []byte
	add := func(name string, rows int, identity bool) {
		start := len(data)
		shape := []int{4}
		if rows > 0 {
			shape = []int{rows, 4}
		}
		for i := range max(1, rows) * 4 {
			var v uint16
			if identity && i >= (rows-4)*4 && i/4%4 == i%4 {
				v = 0x3f80
			} // BF16 one
			data = binary.LittleEndian.AppendUint16(data, v)
		}
		header[name+".weight"] = map[string]any{"shape": shape, "dtype": "BF16", "data_offsets": [2]int{start, len(data)}}
	}
	shard := func(filename string) {
		for key := range header {
			index[key] = filename
		}
		raw, err := json.Marshal(header)
		if err != nil {
			t.Fatal(err)
		}
		for len(raw)%8 != 0 {
			raw = append(raw, ' ')
		}
		buf := binary.LittleEndian.AppendUint64(nil, uint64(len(raw)))
		write(filename, append(append(buf, raw...), data...))
		clear(header)
		data = nil
	}
	add("model.embed_tokens", 4, true)
	add("model.norm", 0, false)
	shard("model-00001-of-00002.safetensors")
	const prefix = "model.layers.layers.0."
	for _, name := range []string{"pre_mixer_norm", "post_mixer_norm", "pre_mlp_norm", "post_mlp_norm", "mixer.q_norm", "mixer.k_norm"} {
		add(prefix+name, 0, false)
	}
	add(prefix+"mixer.qkv_proj", 12, true)
	add(prefix+"mixer.o_proj", 4, true)
	add(prefix+"mlp.gate_up_proj", 8, false)
	add(prefix+"mlp.down_proj", 4, false)
	shard("model-00002-of-00002.safetensors")
	raw, err := json.Marshal(map[string]any{"weight_map": index})
	if err != nil {
		t.Fatal(err)
	}
	write("model.safetensors.index.json", raw)

	w, err := Load(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	cpu := NewCPU(w)
	for _, tc := range []struct {
		ids         []int
		pos, active int
	}{{[]int{0, 1, 2}, 0, 0b0110}, {[]int{3}, 3, 0b1100}, {[]int{0}, 0, 0b0001}} {
		logits, err := cpu.Forward(t.Context(), tc.ids, tc.pos)
		if err != nil {
			t.Fatal(err)
		}
		for idx, value := range logits {
			if (value > 0) != (tc.active&(1<<idx) != 0) {
				t.Fatalf("ids %v at %d: unexpected active tokens in %v", tc.ids, tc.pos, logits)
			}
		}
	}
}
