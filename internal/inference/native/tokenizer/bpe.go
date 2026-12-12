package tokenizer

import (
	"container/heap"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var byteSymbols, symbolBytes = gpt2Alphabet()

func gpt2Alphabet() ([256]string, map[rune]byte) {
	var symbols [256]string
	decoded := make(map[rune]byte, 256)
	next := rune(256)
	for i := range symbols {
		r := rune(i)
		if !(r >= '!' && r <= '~' || r >= '¡' && r <= '¬' || r >= '®' && r <= 'ÿ') {
			r = next
			next++
		}
		symbols[i] = string(r)
		decoded[r] = byte(i)
	}
	return symbols, decoded
}

// ByteVocabulary returns the GPT-2 BPE alphabet in raw byte order.
func ByteVocabulary() []string { return append([]string(nil), byteSymbols[:]...) }

// NewBPE constructs a byte-level Qwen tokenizer from GGUF-style vocabulary and
// merge tables. Vocabulary order is token ID order; merge order is priority.
func NewBPE(tokens, merges []string, controlIDs []int, pre, template string) (*Tokenizer, error) {
	pieces := make([]piece, len(tokens))
	for id, text := range tokens {
		pieces[id] = piece{text: text, kind: normal}
	}
	for _, id := range controlIDs {
		if id < 0 || id >= len(tokens) {
			return nil, fmt.Errorf("BPE control token ID %d is outside the vocabulary", id)
		}
		pieces[id].kind = control
	}
	t, err := newTokenizer(template, pieces, -1)
	if err != nil {
		return nil, err
	}
	table := make([]any, len(merges))
	for i, merge := range merges {
		table[i] = merge
	}
	t.bpe, err = newBPE(t, table, pre)
	if err != nil {
		return nil, err
	}
	return t, nil
}

const qwenSpace = `\p{Z}\x09-\x0d\x{85}`

// Both published Qwen expressions handle runs of whitespace before a newline
// first. qwenPiece handles the final whitespace alternatives with lookahead.
func qwenPattern(letters string) *regexp.Regexp {
	return regexp.MustCompile(`^(?:(?i:'s|'t|'re|'ve|'m|'ll|'d)|[^\r\n\p{L}\p{N}]?[` + letters + `]+|\p{N}| ?[^` + qwenSpace + letters + `\p{N}]+[\r\n]*|[` + qwenSpace + `]*[\r\n]+)`)
}

var (
	qwen2Pattern  = qwenPattern(`\p{L}`)
	qwen35Pattern = qwenPattern(`\p{L}\p{M}`)
)

type mergeRule struct {
	rank int
	id   int
}

type bpe struct {
	pattern *regexp.Regexp
	byteID  [256]int
	special trie
	merges  map[[2]int]mergeRule
}

func newBPE(t *Tokenizer, raw []any, pre string) (*bpe, error) {
	b := &bpe{special: newTrie(), merges: make(map[[2]int]mergeRule, len(raw))}
	switch pre {
	case "qwen2":
		b.pattern = qwen2Pattern
	case "qwen35":
		b.pattern = qwen35Pattern
	default:
		return nil, fmt.Errorf("unsupported BPE pre-tokenizer %q", pre)
	}
	normalID := func(text string) (int, bool) {
		id, ok := t.TokenID(text)
		return id, ok && t.pieces[id].kind == normal
	}
	for i, text := range byteSymbols {
		id, ok := normalID(text)
		if !ok {
			return nil, fmt.Errorf("missing BPE alphabet byte 0x%02x", i)
		}
		b.byteID[i] = id
	}
	for id, p := range t.pieces {
		switch p.kind {
		case control, unknown, userDefined:
			b.special.insert(p.text, id)
		case normal:
			for _, r := range p.text {
				if _, ok := symbolBytes[r]; !ok {
					return nil, fmt.Errorf("BPE token %d contains a rune outside the byte alphabet", id)
				}
			}
		case unused:
		default:
			return nil, fmt.Errorf("unsupported type for BPE token %d", id)
		}
	}
	for rank, value := range raw {
		pair, ok := value.(string)
		left, right, split := strings.Cut(pair, " ")
		l, lOK := normalID(left)
		r, rOK := normalID(right)
		combined, combinedOK := normalID(left + right)
		if !ok || !split || !lOK || !rOK || !combinedOK {
			return nil, fmt.Errorf("invalid BPE merge at priority %d", rank)
		}
		key := [2]int{l, r}
		if _, exists := b.merges[key]; exists {
			return nil, fmt.Errorf("duplicate BPE merge at priority %d", rank)
		}
		b.merges[key] = mergeRule{rank: rank, id: combined}
	}
	return b, nil
}

func (b *bpe) encode(ids []int, span Segment) []int {
	if !span.Special {
		return b.encodeLiteral(ids, span.Text)
	}
	start := 0
	for i := 0; i < len(span.Text); {
		id, end := b.special.longest(span.Text, i)
		if id >= 0 {
			ids = b.encodeLiteral(ids, span.Text[start:i])
			ids = append(ids, id)
			start, i = end, end
		} else {
			_, width := utf8.DecodeRuneInString(span.Text[i:])
			i += width
		}
	}
	return b.encodeLiteral(ids, span.Text[start:])
}

func (t *trie) longest(text string, start int) (id, end int) {
	id = -1
	node := 0
	for i := start; i < len(text); i++ {
		next, ok := t.edges[trieEdge{node: node, b: text[i]}]
		if !ok {
			break
		}
		node = next
		if t.ids[node] >= 0 {
			id, end = t.ids[node], i+1
		}
	}
	return id, end
}

func (b *bpe) encodeLiteral(ids []int, text string) []int {
	text = norm.NFC.String(text)
	for text != "" {
		end := b.qwenPiece(text)
		ids = b.merge(ids, text[:end])
		text = text[end:]
	}
	return ids
}

func (b *bpe) qwenPiece(text string) int {
	if match := b.pattern.FindStringIndex(text); match != nil {
		return match[1]
	}
	var end, last int
	for offset, r := range text {
		if !unicode.IsSpace(r) {
			end = offset
			break
		}
		last = offset
		end = len(text)
	}
	if last > 0 && end < len(text) {
		// "\s+(?!\S)" leaves one whitespace rune for the next match.
		return last
	}
	if end == 0 {
		_, end = utf8.DecodeRuneInString(text)
	}
	return end
}

type symbol struct {
	id, prev, next int
}

type candidate struct {
	mergeRule
	left, right     int
	leftID, rightID int
}

type pairs []candidate

func (p pairs) Len() int      { return len(p) }
func (p pairs) Swap(i, j int) { p[i], p[j] = p[j], p[i] }
func (p pairs) Less(i, j int) bool {
	if p[i].rank != p[j].rank {
		return p[i].rank < p[j].rank
	}
	return p[i].left < p[j].left
}
func (p *pairs) Push(v any) { *p = append(*p, v.(candidate)) }
func (p *pairs) Pop() any {
	last := len(*p) - 1
	v := (*p)[last]
	*p = (*p)[:last]
	return v
}

func (b *bpe) merge(ids []int, text string) []int {
	if len(text) == 1 {
		return append(ids, b.byteID[text[0]])
	}
	nodes := make([]symbol, len(text))
	var pending pairs
	add := func(left, right int) {
		if left < 0 || right >= len(nodes) {
			return
		}
		ids := [2]int{nodes[left].id, nodes[right].id}
		if rule, ok := b.merges[ids]; ok {
			heap.Push(&pending, candidate{mergeRule: rule, left: left, right: right, leftID: ids[0], rightID: ids[1]})
		}
	}
	for i := 0; i < len(text); i++ {
		nodes[i] = symbol{id: b.byteID[text[i]], prev: i - 1, next: i + 1}
		add(i-1, i)
	}
	for pending.Len() > 0 {
		pair := heap.Pop(&pending).(candidate)
		left, right := &nodes[pair.left], &nodes[pair.right]
		if left.next != pair.right || left.id != pair.leftID || right.id != pair.rightID {
			continue
		}
		left.id, left.next = pair.id, right.next
		right.id = -1
		if left.next < len(nodes) {
			nodes[left.next].prev = pair.left
		}
		add(left.prev, pair.left)
		add(pair.left, left.next)
	}
	for i := 0; i < len(nodes); i = nodes[i].next {
		ids = append(ids, nodes[i].id)
	}
	return ids
}
