package tokenizer

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const byteFallbackScore = -10_000_000
const plamoBoundary = "\uee00"

var plamoMarker = regexp.MustCompile(`<\|plamo:[^|\x09-\x0d\x1c-\x20\x{85}\p{Z}]{0,64}\|>|` + plamoBoundary)

// Load reads the native PLaMo 3 tokenizer from the unpacked model snapshot.
func Load(path string) (*Tokenizer, error) {
	raw, err := os.ReadFile(filepath.Join(path, "tokenizer_config.json"))
	if err != nil {
		return nil, err
	}
	var config struct {
		Class   string `json:"tokenizer_class"`
		BOS     string `json:"bos_token"`
		Spaces  uint64 `json:"break_around_consecutive_spaces_threshold"`
		Repeats uint64 `json:"break_around_repeated_chars_threshold"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, fmt.Errorf("read PLaMo tokenizer config: %w", err)
	}
	if config.Class != "Plamo3Tokenizer" {
		return nil, fmt.Errorf("unsupported PLaMo tokenizer class %q", config.Class)
	}
	file, err := os.Open(filepath.Join(path, "tokenizer.jsonl"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var pieces []piece
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		p, err := readPiece(scanner.Bytes())
		if err != nil {
			return nil, fmt.Errorf("read PLaMo token %d: %w", len(pieces), err)
		}
		pieces = append(pieces, p)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	source, err := os.ReadFile(filepath.Join(path, "chat_template.jinja"))
	if err != nil {
		return nil, err
	}
	t, err := newTokenizer(string(source), pieces, -1)
	if err != nil {
		return nil, err
	}
	bos, ok := t.TokenID(config.BOS)
	if !ok || pieces[bos].kind != control {
		return nil, fmt.Errorf("invalid PLaMo BOS token")
	}
	t.bos = bos
	t.plamo, err = newUnigram(pieces, config.Spaces, config.Repeats)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func readPiece(line []byte) (piece, error) {
	var fields []json.RawMessage
	if err := json.Unmarshal(line, &fields); err != nil {
		return piece{}, err
	}
	if len(fields) < 3 {
		return piece{}, fmt.Errorf("expected text, score and token type")
	}
	var p piece
	var score float64
	var kind string
	if err := json.Unmarshal(fields[0], &p.text); err != nil {
		return piece{}, err
	}
	if err := json.Unmarshal(fields[1], &score); err != nil {
		return piece{}, err
	}
	if err := json.Unmarshal(fields[2], &kind); err != nil {
		return piece{}, err
	}
	switch kind {
	case "NORMAL":
		p.kind = normal
	case "UNKNOWN":
		p.kind = unknown
	case "CONTROL":
		p.kind = control
	case "BYTE":
		p.kind = byteToken
	default:
		return piece{}, fmt.Errorf("unrecognized token type %q", kind)
	}
	var err error
	p.score, err = unigramScore(score)
	return p, err
}

func unigramScore(score float64) (int64, error) {
	// PFN compares scores in units of 1e-4, including the longest-prefix tie break.
	scaled := math.RoundToEven(score * 10_000)
	if math.IsNaN(scaled) || scaled <= byteFallbackScore || scaled > math.MaxInt32 {
		return 0, fmt.Errorf("invalid PLaMo tokenizer score %v", score)
	}
	return int64(scaled), nil
}

type unigram struct {
	pieces    []piece
	trie      trie
	byteID    [256]int
	byteValue map[int]byte
	spaces    uint64
	repeats   uint64
}

func newUnigram(pieces []piece, spaces, repeats uint64) (*unigram, error) {
	u := &unigram{pieces: pieces, trie: newTrie(), byteValue: make(map[int]byte, 256), spaces: spaces, repeats: repeats}
	for id, p := range pieces {
		if p.kind != byteToken {
			if p.kind != unused {
				// Unigram paths only have entries at UTF-8 boundaries.
				if !utf8.ValidString(p.text) {
					return nil, fmt.Errorf("invalid UTF-8 in PLaMo token %d", id)
				}
				u.trie.insert(p.text, id)
			}
			continue
		}
		if len(p.text) != 6 || !strings.HasPrefix(p.text, "<0x") || p.text[5] != '>' {
			return nil, fmt.Errorf("invalid PLaMo byte fallback token %q", p.text)
		}
		b, err := strconv.ParseUint(p.text[3:5], 16, 8)
		if err != nil {
			return nil, fmt.Errorf("invalid PLaMo byte fallback token: %w", err)
		}
		u.byteID[b] = id
		u.byteValue[id] = byte(b)
	}
	for b, id := range u.byteID {
		if value, ok := u.byteValue[id]; !ok || value != byte(b) {
			return nil, fmt.Errorf("missing PLaMo byte fallback for 0x%02x", b)
		}
	}
	return u, nil
}

func (u *unigram) encode(ids []int, span Segment) []int {
	// PFN inserts boundaries around even unrecognized markers. Literal spans
	// preserve those boundaries while disallowing control IDs in the search.
	start := 0
	for _, match := range plamoMarker.FindAllStringIndex(span.Text, -1) {
		ids = u.encodeRuns(ids, span.Text[start:match[0]], span.Special)
		marker := span.Text[match[0]:match[1]]
		// PFN reserves U+EE00 as a boundary, even when it appears in the input.
		if marker != plamoBoundary {
			for piece := range strings.SplitSeq(marker, plamoBoundary) {
				ids = u.encodeRuns(ids, piece, span.Special)
			}
		}
		start = match[1]
	}
	return u.encodeRuns(ids, span.Text[start:], span.Special)
}

func (u *unigram) encodeRuns(ids []int, text string, special bool) []int {
	start := 0
	for i := 0; i < len(text); {
		r, width := utf8.DecodeRuneInString(text[i:])
		end, count := i+width, uint64(1)
		if r != '\n' && !(r == utf8.RuneError && width == 1) {
			for end < len(text) && strings.HasPrefix(text[end:], text[i:i+width]) {
				end += width
				count++
			}
		}
		if r == ' ' && u.spaces > 0 && count >= u.spaces || u.repeats > 0 && count >= u.repeats {
			ids = u.encodeUnigram(ids, text[start:i], special)
			ids = u.encodeUnigram(ids, text[i:end], special)
			start = end
		}
		i = end
	}
	return u.encodeUnigram(ids, text[start:], special)
}

func (u *unigram) encodeUnigram(ids []int, text string, special bool) []int {
	if text == "" {
		return ids
	}
	type step struct {
		score int64
		end   int
		id    int
	}
	path := make([]step, len(text)+1)
	for end := len(text); end > 0; {
		_, width := utf8.DecodeLastRuneInString(text[:end])
		start := end - width
		best := step{score: path[end].score + byteFallbackScore, end: end, id: -1}
		node := 0
		for i := start; i < len(text); i++ {
			next, ok := u.trie.edges[trieEdge{node: node, b: text[i]}]
			if !ok {
				break
			}
			node = next
			id := u.trie.ids[node]
			if id < 0 {
				continue
			}
			p := u.pieces[id]
			if !special && p.kind != normal {
				continue
			}
			total := p.score + path[i+1].score
			if total >= best.score {
				best = step{score: total, end: i + 1, id: id}
			}
		}
		path[start] = best
		end = start
	}
	for i := 0; i < len(text); {
		step := path[i]
		if step.id >= 0 {
			ids = append(ids, step.id)
		} else {
			for j := i; j < step.end; j++ {
				ids = append(ids, u.byteID[text[j]])
			}
		}
		i = step.end
	}
	return ids
}
