package native

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/sh4869221b/yakuori/internal/contextselection"
	"github.com/sh4869221b/yakuori/internal/prompt"
)

// Only the fixed, public synthetic fixtures may be logged by the trial.
//
//go:embed testdata/pfml-selective-v1.tsv
var selectivePFML string

const selectiveDigest = "655f588974eff667afd7498d340a731f378a5135e0335d1c2360a52837a7102c"

type selectiveSample struct {
	ID, Variant, Selection, Prompt string
	Input, Output                  int
	Translation                    string
	Microseconds                   []int64
}

type selectiveFixture struct {
	id     string
	inputs [2]prompt.Input
}

func selectiveFixtures(t *testing.T) []selectiveFixture {
	t.Helper()
	if fmt.Sprintf("%x", sha256.Sum256([]byte(selectivePFML))) != selectiveDigest {
		t.Fatal("selective PFML fixture has changed")
	}
	var fixtures []selectiveFixture
	for line := range strings.Lines(selectivePFML) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(fields) != 3 {
			t.Fatal("want ID, source and reference")
		}
		id, source, reference := fields[0], fields[1], fields[2]
		category, _, _ := strings.Cut(id, "-")
		a := prompt.Input{SourceLanguage: "en", TargetLanguage: "ja", Text: source}
		b := a
		var err error
		b.ResolvedContext, err = contextselection.New([]contextselection.Item{{Category: contextselection.Category(category), Text: reference}})
		if err != nil {
			t.Fatal(err)
		}
		fixtures = append(fixtures, selectiveFixture{id, [2]prompt.Input{a, b}})
	}
	return fixtures
}

// TestPFMLSelectiveEvidence checks the recorded A/B identities and coverage.
// It neither runs the model nor judges the translations.
func TestPFMLSelectiveEvidence(t *testing.T) {
	data, err := os.ReadFile("testdata/pfml-selective-v1.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	fixtures := selectiveFixtures(t)
	if len(fixtures) != 18 || len(lines) != 2*len(fixtures) {
		t.Fatal("incomplete comparison")
	}
	variants := [2]string{prompt.Plamo3Identity().Variant, prompt.Plamo3ContextIdentity().Variant}
	for i, fixture := range fixtures {
		for j, in := range fixture.inputs {
			var s selectiveSample
			if err := json.Unmarshal([]byte(lines[2*i+j]), &s); err != nil {
				t.Fatal(err)
			}
			spans, err := plamo3Segments(in, true)
			if err != nil {
				t.Fatal(err)
			}
			hash := sha256.New()
			for _, span := range spans {
				hash.Write([]byte(span.Text))
			}
			if s.ID != fixture.id || s.Variant != variants[j] || s.Selection != fmt.Sprintf("%x", in.ResolvedContext.Fingerprint()) ||
				s.Prompt != fmt.Sprintf("%x", hash.Sum(nil)) || s.Input <= 0 || s.Output <= 0 || strings.TrimSpace(s.Translation) == "" ||
				len(s.Microseconds) != 12 || slices.Min(s.Microseconds) <= 0 {
				t.Fatalf("invalid evidence %s/%d", fixture.id, j)
			}
		}
	}
}
