package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/dictionary"
	"github.com/sh4869221b/yakuori/internal/glossary"
	"github.com/sh4869221b/yakuori/internal/localize"
	"github.com/sh4869221b/yakuori/internal/unit"
)

type translationTerms struct {
	glossary, exchange, decisions string
}

func (o *translationTerms) flags(f *flag.FlagSet) {
	path := func(dst *string) func(string) error {
		return func(v string) error {
			if v == "" || v == "-" || *dst != "" {
				return errInvalidLocalizeArguments
			}
			*dst = v
			return nil
		}
	}
	f.Func("glossary", "local glossary-v1 JSON entry array", path(&o.glossary))
	f.Func("dictionary", "local neutral dictionary v1 (requires --dictionary-decisions)", path(&o.exchange))
	f.Func("dictionary-decisions", "decisions pinned to the exact --dictionary file", path(&o.decisions))
}

func (o translationTerms) valid(backend string) bool {
	return (o.exchange == "") == (o.decisions == "") && (o == (translationTerms{}) || isLocalBackend(backend))
}

type termDiagnostics struct{ referenceOnly, contextMismatch int }

func (r *termDiagnostics) record(_ unit.UnitID, d dictionary.Diagnostic) {
	switch d.Reason {
	case dictionary.ReasonReferenceOnly:
		r.referenceOnly++
	case dictionary.ReasonContextMismatch:
		r.contextMismatch++
	}
}

func (r termDiagnostics) report(w io.Writer) {
	if r.referenceOnly+r.contextMismatch != 0 {
		fmt.Fprintf(w, "yakuori: dictionary reference-only=%d context-mismatch=%d\n", r.referenceOnly, r.contextMismatch)
	}
}

type decisionFile struct {
	Schema    string `json:"schema"`
	SHA256    string `json:"dictionary_sha256"`
	Decisions []struct {
		ID     string            `json:"id"`
		Review dictionary.Review `json:"review"`
	} `json:"decisions"`
}

var errTerms = errors.New("invalid terminology settings")

func readTermFile(path, output string, limit int) ([]byte, error) {
	if output != "" {
		if dst, err := os.Stat(output); err == nil {
			src, err := os.Stat(path)
			if err != nil || os.SameFile(src, dst) {
				return nil, errTerms
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, errTerms
		}
	}
	limits := config.DefaultLimits()
	limits.ArtifactBytes = limit
	return readTranslationInput(path, limits)
}

// Bound arrays before typed decoding. jsontext also rejects duplicate names,
// malformed UTF-8 and unpaired surrogates. No field admits an explicit null.
func checkTermJSON(raw []byte) error {
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	n := 0
	for {
		parent, _ := d.StackIndex(d.StackDepth())
		token, err := d.ReadToken()
		if err != nil || token.Kind() == jsontext.KindNull || d.StackDepth() > 5 {
			return errTerms
		}
		if parent == jsontext.KindBeginArray && token.Kind() != jsontext.KindEndArray {
			n++
			if n > 4096 {
				return errTerms
			}
		}
		if d.StackDepth() == 0 {
			return nil
		}
	}
}

func (o translationTerms) load(output string, selection *localize.ContextPackOptions, report *termDiagnostics, details *AcceptanceDetails) (glossary.Glossary, error) {
	var terms glossary.Glossary
	if details != nil {
		details.GlossarySHA256 = ""
	}
	if o.glossary != "" {
		raw, err := readTermFile(o.glossary, output, 256<<10)
		if err != nil || checkTermJSON(raw) != nil {
			return terms, errTerms
		}
		var shape []glossary.Entry
		if err = jsonv2.Unmarshal(raw, &shape, jsonv2.RejectUnknownMembers(true)); err != nil {
			return terms, errTerms
		}
		terms, err = glossary.Parse(glossary.Schema, raw)
		if err != nil || terms.Empty() {
			return terms, errTerms
		}
		if details != nil {
			details.GlossarySHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
		}
	}
	if details != nil && details.ExpectedGlossarySHA256 != details.GlossarySHA256 {
		return terms, errTerms
	}
	if o.exchange != "" {
		catalog, err := o.catalog(output)
		if err != nil {
			return terms, err
		}
		selection.Dictionary = catalog
		if report != nil {
			selection.OnDictionaryDiagnostic = report.record
		}
	}
	return terms, nil
}

func (o translationTerms) catalog(output string) (*dictionary.Catalog, error) {
	raw, err := readTermFile(o.exchange, output, 2<<20)
	if err != nil {
		return nil, errTerms
	}
	decisions, err := readTermFile(o.decisions, output, 2<<20)
	if err != nil || checkTermJSON(decisions) != nil {
		return nil, errTerms
	}
	var file decisionFile
	if err = jsonv2.Unmarshal(decisions, &file, jsonv2.RejectUnknownMembers(true)); err != nil ||
		file.Schema != "yakuori.dictionary-decisions/v1" || file.SHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) {
		return nil, errTerms
	}
	doc, err := dictionary.Read(bytes.NewReader(raw))
	if err != nil || len(doc.Entries) == 0 || len(file.Decisions) != len(doc.Entries) {
		return nil, errTerms
	}
	byID := make(map[string]dictionary.Review, len(file.Decisions))
	for _, d := range file.Decisions {
		if _, exists := byID[d.ID]; exists {
			return nil, errTerms
		}
		byID[d.ID] = d.Review
	}
	records := make([]dictionary.ReviewedEntry, 0, len(doc.Entries))
	for _, e := range doc.Entries {
		decision, exists := byID[e.ID]
		if !exists {
			return nil, errTerms
		}
		if decision.Decision == dictionary.Accept {
			if e.Confirmation != dictionary.Confirmed || !e.License.AllowsUse(e.Provenance) || strings.TrimSpace(e.Source) == "" {
				return nil, errTerms
			}
		} else if decision.Target != nil {
			return nil, errTerms
		}
		records = append(records, dictionary.ReviewedEntry{Entry: e, Review: decision})
	}
	return dictionary.NewCatalog(records)
}
