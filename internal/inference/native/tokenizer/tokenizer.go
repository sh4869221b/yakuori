// Package tokenizer implements the vocabularies used by the local translation models.
package tokenizer

import (
	"fmt"
	"strings"

	"github.com/townsendmerino/aikit/v2/gguf"
)

// Segment distinguishes trusted control markers from literal text.
type Segment struct {
	Text    string
	Special bool
}

type tokenKind int32

// These values are the GGUF token types.
const (
	normal tokenKind = iota + 1
	unknown
	control
	userDefined
	unused
	byteToken
)

type piece struct {
	text  string
	score int64
	kind  tokenKind
}

type Tokenizer struct {
	source string
	pieces []piece
	ids    map[string]int
	bos    int
	plamo  *unigram
	bpe    *bpe
}

func newTokenizer(source string, pieces []piece, bos int) (*Tokenizer, error) {
	if len(pieces) == 0 || bos < -1 || bos >= len(pieces) {
		return nil, fmt.Errorf("invalid tokenizer vocabulary or BOS token")
	}
	t := &Tokenizer{source: source, pieces: pieces, ids: make(map[string]int, len(pieces)), bos: bos}
	for id, p := range pieces {
		if p.text == "" && p.kind != unused {
			return nil, fmt.Errorf("empty tokenizer piece at ID %d", id)
		}
		if _, exists := t.ids[p.text]; exists && p.kind != unused {
			return nil, fmt.Errorf("duplicate tokenizer piece at ID %d", id)
		}
		if p.kind != unused {
			t.ids[p.text] = id
		}
	}
	return t, nil
}

func (t *Tokenizer) ChatTemplate() string { return t.source }

func (t *Tokenizer) TokenID(text string) (int, bool) {
	id, ok := t.ids[text]
	return id, ok
}

// ControlID resolves a template marker declared as a structural token.
func (t *Tokenizer) ControlID(text string) (int, bool) {
	id, ok := t.TokenID(text)
	if !ok || t.pieces[id].kind != control && t.pieces[id].kind != userDefined {
		return 0, false
	}
	return id, true
}

func (t *Tokenizer) EncodeSegments(segments []Segment, addBOS bool) ([]int, error) {
	var ids []int
	if addBOS && t.bos >= 0 {
		ids = append(ids, t.bos)
	}
	for _, span := range segments {
		if t.plamo != nil {
			ids = t.plamo.encode(ids, span)
		} else {
			ids = t.bpe.encode(ids, span)
		}
	}
	return ids, nil
}

func (t *Tokenizer) Decode(ids []int) (string, error) {
	var result strings.Builder
	for _, id := range ids {
		if id < 0 || id >= len(t.pieces) {
			return "", fmt.Errorf("token ID %d is outside the vocabulary", id)
		}
		p := t.pieces[id]
		if p.kind == unused {
			return "", fmt.Errorf("token ID %d is unused", id)
		}
		if t.plamo != nil && p.kind == byteToken {
			result.WriteByte(t.plamo.byteValue[id])
		} else if t.bpe != nil && p.kind == normal {
			for _, r := range p.text {
				result.WriteByte(symbolBytes[r])
			}
		} else {
			result.WriteString(p.text)
		}
	}
	return result.String(), nil
}

// LoadGGUF reads the tokenizer from the model snapshot. Aikit copies GGUF
// metadata strings, so the tokenizer can close the mapping before returning.
func LoadGGUF(path string) (*Tokenizer, error) {
	model, err := gguf.OpenGGUFMmap(path)
	if err != nil {
		return nil, err
	}
	defer model.Close()
	return loadGGUF(model)
}

func loadGGUF(model *gguf.GGUFFile) (*Tokenizer, error) {
	const prefix = "tokenizer.ggml."
	kind, _ := model.Str(prefix + "model")
	pre, _ := model.Str(prefix + "pre")
	isPlamo := kind == "plamo3"
	if !isPlamo && (kind != "gpt2" || pre != "qwen2" && pre != "qwen35") {
		return nil, fmt.Errorf("unsupported GGUF tokenizer %q with pre-tokenizer %q", kind, pre)
	}
	source, _ := model.Str("tokenizer.chat_template")
	values, _ := model.Metadata[prefix+"tokens"].([]any)
	types, _ := model.Metadata[prefix+"token_type"].([]any)
	scores, _ := model.Metadata[prefix+"scores"].([]any)
	if len(values) == 0 || len(values) != len(types) || isPlamo && len(values) != len(scores) {
		return nil, fmt.Errorf("inconsistent GGUF tokenizer metadata")
	}
	pieces := make([]piece, len(values))
	for id, value := range values {
		word, wordOK := value.(string)
		typ, typeOK := types[id].(int32)
		if !wordOK || !typeOK || typ < int32(normal) || typ > int32(byteToken) {
			return nil, fmt.Errorf("invalid GGUF tokenizer piece at ID %d", id)
		}
		p := piece{text: word, kind: tokenKind(typ)}
		if isPlamo {
			score, ok := scores[id].(float32)
			if !ok {
				return nil, fmt.Errorf("invalid GGUF tokenizer score at ID %d", id)
			}
			var err error
			p.score, err = unigramScore(float64(score))
			if err != nil {
				return nil, err
			}
		}
		pieces[id] = p
	}
	bosID := -1
	if bos, ok := model.Uint(prefix + "bos_token_id"); ok {
		if bos >= uint64(len(values)) {
			return nil, fmt.Errorf("GGUF tokenizer BOS token is outside the vocabulary")
		}
		bosID = int(bos)
	}
	t, err := newTokenizer(source, pieces, bosID)
	if err != nil {
		return nil, err
	}
	if isPlamo {
		spaces, _ := model.Uint(prefix + "break_around_consecutive_spaces_threshold")
		repeats, _ := model.Uint(prefix + "break_around_repeated_chars_threshold")
		t.plamo, err = newUnigram(pieces, spaces, repeats)
	} else {
		merges, _ := model.Metadata[prefix+"merges"].([]any)
		t.bpe, err = newBPE(t, merges, pre)
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

type trieEdge struct {
	node int
	b    byte
}

type trie struct {
	edges map[trieEdge]int
	ids   []int
}

func newTrie() trie {
	return trie{edges: make(map[trieEdge]int), ids: []int{-1}}
}

func (t *trie) insert(text string, id int) {
	node := 0
	for i := 0; i < len(text); i++ {
		edge := trieEdge{node: node, b: text[i]}
		child, exists := t.edges[edge]
		if !exists {
			child = len(t.ids)
			t.edges[edge] = child
			t.ids = append(t.ids, -1)
		}
		node = child
	}
	t.ids[node] = id
}
