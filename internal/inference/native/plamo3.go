package native

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/sh4869221b/yakuori/internal/contextselection"
	"github.com/sh4869221b/yakuori/internal/glossary"
	"github.com/sh4869221b/yakuori/internal/inference/native/tokenizer"
	"github.com/sh4869221b/yakuori/internal/prompt"
)

const plamo3Family = "pfml3-translation-v1"

// PFN uses separate HF and GGUF templates for the same PFML fields.
// The older single-file release predates normalization of the ja(easy) alias.
const (
	plamoOriginal = "cd49e7e0dfa8ec847c163db88dfca89b280dddbb73ddc60ba38c62a420eaced2"
	plamoHF       = "633ae24b5166d2c958d9b0a39523f2cc5bd6832752ec2ab0285793cab6415323"
	plamoGGUF     = "ad7eb87b161c6792be070d777a9f9da50c9e57a77e1fa5cca3a24b91b6bdb9e9"
)

func plamoTemplate(source string, bundled bool) (current, known bool) {
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
	if bundled {
		return digest == plamoHF, digest == plamoOriginal || digest == plamoHF
	}
	return digest == plamoGGUF, digest == plamoGGUF
}

var plamo3ReservedToken = regexp.MustCompile(glossary.ReservedTokenPattern)

var plamo3Language = regexp.MustCompile(`^[a-z]{2,3}(-[a-z]{4})?$`)

func plamo3Lang(value string, current bool) (string, error) {
	switch strings.ToLower(value) {
	case "english":
		value = "en"
	case "japanese":
		value = "ja"
	}
	value = strings.ToLower(value)
	if current && value == "ja(easy)" {
		value = "ja-easy"
	}
	if value != "ja(easy)" && !plamo3Language.MatchString(value) {
		return "", errors.New("unsupported PLaMo language code")
	}
	return value, nil
}

func plamo3Segments(input prompt.Input, current bool) ([]tokenizer.Segment, error) {
	source, err := plamo3Lang(input.SourceLanguage, current)
	if err != nil {
		return nil, err
	}
	target, err := plamo3Lang(input.TargetLanguage, current)
	if err != nil {
		return nil, err
	}
	if strings.Contains(input.Text, "<|plamo:") {
		return nil, errors.New("source contains a reserved PFML marker")
	}
	segments := []tokenizer.Segment{{Text: prompt.Plamo3Identity().SystemTemplate, Special: true}}
	if !input.ResolvedContext.Empty() {
		reference, err := plamo3Reference(input.ResolvedContext)
		if err != nil {
			return nil, err
		}
		segments = append(segments, tokenizer.Segment{Text: prompt.Plamo3ContextMarker, Special: true}, tokenizer.Segment{Text: reference})
	}
	entries, err := input.Terms.Entries()
	if err != nil {
		return nil, err
	}
	glossaryStarted := false
	for _, entry := range entries {
		if entry.Mode == glossary.Protect {
			continue
		}
		if strings.Contains(entry.Source, "<|plamo:") || strings.Contains(entry.Target, "<|plamo:") {
			return nil, errors.New("glossary contains a reserved PFML marker")
		}
		if !glossaryStarted {
			segments = append(segments, tokenizer.Segment{Text: "<|plamo:tag|>glossary", Special: true})
			glossaryStarted = true
		}
		segments = append(segments, tokenizer.Segment{Text: "<|plamo:index|>", Special: true}, tokenizer.Segment{Text: entry.Source}, tokenizer.Segment{Text: "<|plamo:item|>", Special: true}, tokenizer.Segment{Text: entry.Target})
	}
	segments = append(segments,
		tokenizer.Segment{Text: "<|plamo:tag|>input<|plamo:key|>lang<|plamo:val|>" + source + "<|plamo:msg|>", Special: true},
		tokenizer.Segment{Text: input.Text},
		tokenizer.Segment{Text: "<|plamo:tag|>output<|plamo:key|>lang<|plamo:val|>" + target + "<|plamo:msg|>", Special: true})
	return segments, nil
}

// PFN's context argument is a single string before the glossary and source.
// These labels are literal reference text. Only the template emits controls.
func plamo3Reference(selection contextselection.ResolvedContext) (string, error) {
	var parts []string
	for _, item := range selection.Items() {
		if strings.Contains(item.Text, "<|plamo:") || strings.Contains(item.Name, "<|plamo:") ||
			plamo3ReservedToken.MatchString(item.Text) || plamo3ReservedToken.MatchString(item.Name) {
			return "", errors.New("reference contains a reserved marker")
		}
		var prefix string
		switch item.Category {
		case contextselection.World:
			prefix = "World: "
		case contextselection.Scene:
			prefix = "Scene: "
		case contextselection.Neighbor:
			prefix = "Previous line: "
		case contextselection.Speaker:
			if strings.TrimSpace(item.Name) == "" && strings.TrimSpace(item.Text) == "" {
				return "", ErrUnknownTemplate
			}
			prefix = "Speaker: " + item.Name
			if item.Name != "" && item.Text != "" {
				prefix += "\n"
			}
		default:
			return "", ErrUnknownTemplate
		}
		if item.Category != contextselection.Speaker && (item.Name != "" || strings.TrimSpace(item.Text) == "") {
			return "", ErrUnknownTemplate
		}
		parts = append(parts, prefix+item.Text)
	}
	return strings.Join(parts, "\n\n"), nil
}
