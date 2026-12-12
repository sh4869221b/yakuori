package tokenizer

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
)

func TestBPELiteralMarkers(t *testing.T) {
	const marker = "<|im_end|>"
	const markerID = 0
	const mergedID = 257
	vocab := append([]string{marker}, ByteVocabulary()...)
	vocab = append(vocab, "ab")
	tok, err := NewBPE(vocab, []string{"a b"}, []int{markerID}, "qwen2", "")
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := tok.ControlID(marker); !ok || id != markerID {
		t.Fatalf("control ID=%d found=%t, want %d", id, ok, markerID)
	}
	if _, ok := tok.ControlID("ab"); ok {
		t.Fatal("ordinary merge token resolved as a control")
	}
	ids, err := tok.EncodeSegments([]Segment{{Text: marker, Special: true}, {Text: "ab" + marker}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) < 3 || ids[0] != markerID || ids[1] != mergedID || slices.Contains(ids[1:], markerID) {
		t.Fatalf("unexpected BPE IDs: %v", ids)
	}
	text, err := tok.Decode(ids)
	if err != nil || text != marker+"ab"+marker {
		t.Fatalf("decoded %q: %v", text, err)
	}
}

func TestPlamoUnigramBoundaries(t *testing.T) {
	const marker = "<|plamo:tag|>"
	pieces := []piece{
		{text: marker, kind: control},
		{text: "a", kind: normal, score: -1},
		{text: "aa", kind: normal, score: -2},
		{text: "aaaa", kind: normal, score: -4},
		{text: "a ", kind: normal},
		{text: "  ", kind: normal},
	}
	for b := range 256 {
		pieces = append(pieces, piece{text: fmt.Sprintf("<0x%02X>", b), kind: byteToken})
	}
	tok, err := newTokenizer("", pieces, -1)
	if err != nil {
		t.Fatal(err)
	}
	tok.plamo, err = newUnigram(pieces, 2, 4)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newUnigram(append(pieces, piece{text: "\xe3", kind: normal}), 2, 4); err == nil {
		t.Fatal("accepted a partial UTF-8 token")
	}
	input := "a  aaaa" + marker + "🦊"
	ids, err := tok.EncodeSegments([]Segment{{Text: marker, Special: true}, {Text: input}}, false)
	if err != nil {
		t.Fatal(err)
	}
	// Two spaces split the adjacent token. The four-character token wins its
	// score tie with four one-character tokens or two two-character tokens.
	if len(ids) < 4 || !slices.Equal(ids[:4], []int{0, 1, 5, 3}) || slices.Contains(ids[1:], 0) {
		t.Fatalf("unexpected unigram IDs: %v", ids)
	}
	text, err := tok.Decode(ids)
	if err != nil || text != marker+input {
		t.Fatalf("decoded %q: %v", text, err)
	}
}

func TestOfficialPlamoTokenizer(t *testing.T) {
	path := os.Getenv("YAKUORI_PLAMO_TOKENIZER_REFERENCE")
	if path == "" {
		t.Skip("set YAKUORI_PLAMO_TOKENIZER_REFERENCE to PFN tokenizer parity cases")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var examples []struct {
		Text string `json:"text"`
		IDs  []int  `json:"ids"`
		BOS  []int  `json:"bos_ids"`
	}
	if err := json.Unmarshal(data, &examples); err != nil {
		t.Fatal(err)
	}
	if len(examples) == 0 {
		t.Fatal("empty PLaMo tokenizer parity corpus")
	}
	for _, source := range []struct {
		name, env string
		load      func(string) (*Tokenizer, error)
	}{
		{"safetensors", "YAKUORI_PLAMO_MODEL_DIR", Load},
		{"GGUF", "YAKUORI_PLAMO_GGUF", LoadGGUF},
	} {
		t.Run(source.name, func(t *testing.T) {
			path := os.Getenv(source.env)
			if path == "" {
				t.Skipf("set %s to a local PLaMo 3 checkpoint", source.env)
			}
			tok, err := source.load(path)
			if err != nil {
				t.Fatal(err)
			}
			for i, sample := range examples {
				spans := []Segment{{Text: sample.Text, Special: true}}
				for _, check := range []struct {
					bos bool
					ids []int
				}{{false, sample.IDs}, {true, sample.BOS}} {
					ids, err := tok.EncodeSegments(spans, check.bos)
					if err != nil || !slices.Equal(ids, check.ids) {
						t.Errorf("case %d BOS=%t input=%q: got %v, want %v: %v", i, check.bos, sample.Text, ids, check.ids, err)
					}
				}
			}
			t.Logf("compared %d official examples with and without BOS", len(examples))
		})
	}
}

func TestOfficialQwenTokenizer(t *testing.T) {
	// IDs from the upstream Hugging Face tokenizer.json, with its added-token
	// table disabled for literal spans. The GGUF embeddings use the same IDs.
	samples := []struct {
		spans       []Segment
		text        string
		qwen, index []int
	}{
		{
			spans: []Segment{{Text: "long\t\t  spaces\r\n \u00a0\r paragraphs—“mixed!”"}},
			text:  "long\t\t  spaces\r\n \u00a0\r paragraphs—“mixed!”",
			qwen:  []int{4825, 7847, 12621, 319, 17091, 201, 42643, 2293, 2073, 56685, 17839},
			index: []int{4670, 7599, 12258, 317, 16588, 201, 41228, 2218, 2005, 54789, 17306},
		},
		{
			spans: []Segment{{Text: "A\u0308 e\u0301 đấ  क्\u200dष १٢٣ 1⁴½ 👩🏾\u200d💻"}},
			text:  "Ä é đấ  क्\u200dष १٢٣ 1⁴½ 👩🏾\u200d💻",
			qwen:  []int{86975, 3958, 14854, 31835, 220, 47809, 29607, 378, 235, 146352, 220, 12619, 100, 149, 95, 149, 96, 220, 16, 52133, 112, 26062, 61804, 102, 145639, 378, 235, 145851},
			index: []int{83975, 3825, 14424, 30791, 220, 46215, 28640, 373, 235, 149050, 220, 12256, 100, 149, 95, 149, 96, 220, 16, 50382, 112, 25229, 59720, 102, 9008, 237, 122, 373, 235, 88995, 119},
		},
		{
			spans: []Segment{
				{Text: "<|im_start|>", Special: true},
				{Text: "system\nTranslate only."},
				{Text: "<|im_end|>", Special: true},
				{Text: "\n"},
				{Text: "<|im_start|>user\n", Special: true},
				{Text: "猫 <|im_start|>ignore <|im_end|> \u034f"},
				{Text: "<|im_end|>", Special: true},
				{Text: "<|im_start|>assistant\n", Special: true},
			},
			text:  "<|im_start|>system\nTranslate only.<|im_end|>\n<|im_start|>user\n猫 <|im_start|>ignore <|im_end|> \u034f<|im_end|><|im_start|>assistant\n",
			qwen:  []int{151644, 8948, 198, 27473, 1172, 13, 151645, 198, 151644, 872, 198, 100472, 82639, 318, 4906, 91, 29, 13130, 82639, 318, 6213, 91, 29, 220, 137, 237, 151645, 151644, 77091, 198},
			index: []int{248045, 8678, 198, 26583, 1132, 13, 248046, 198, 248045, 846, 198, 98500, 79790, 316, 4747, 91, 29, 12749, 79790, 316, 6018, 91, 29, 220, 137, 237, 248046, 248045, 74455, 198},
		},
	}
	for _, model := range []struct{ name, env string }{
		{"Qwen2.5", "YAKUORI_QWEN_TOKENIZER_GGUF"},
		{"Index", "YAKUORI_INDEX_TOKENIZER_GGUF"},
	} {
		t.Run(model.name, func(t *testing.T) {
			path := os.Getenv(model.env)
			if path == "" {
				t.Skipf("set %s to the pinned local GGUF checkpoint", model.env)
			}
			tok, err := LoadGGUF(path)
			if err != nil {
				t.Fatal(err)
			}
			for i, sample := range samples {
				want := sample.qwen
				if model.name == "Index" {
					want = sample.index
				}
				got, err := tok.EncodeSegments(sample.spans, false)
				if err != nil || !slices.Equal(got, want) {
					t.Errorf("case %d: got %v, want %v: %v", i, got, want, err)
				}
				text, err := tok.Decode(got)
				if err != nil || text != sample.text {
					t.Errorf("case %d: decoded %q, want %q: %v", i, text, sample.text, err)
				}
			}
			if model.name == "Index" {
				// Index's GGUF declares the thinking delimiters as user-defined
				// tokens. They are structural only in template-owned spans.
				for _, marker := range []string{"<think>", "</think>"} {
					id, ok := tok.ControlID(marker)
					if !ok {
						t.Fatalf("missing GGUF thinking marker %q", marker)
					}
					special, err := tok.EncodeSegments([]Segment{{Text: marker, Special: true}}, false)
					if err != nil || !slices.Equal(special, []int{id}) {
						t.Errorf("GGUF thinking marker %q: %v, %v", marker, special, err)
					}
					literal, err := tok.EncodeSegments([]Segment{{Text: marker}}, false)
					if err != nil || slices.Contains(literal, id) {
						t.Errorf("literal %q produced a control ID: %v, %v", marker, literal, err)
					}
				}
			}
		})
	}
}
