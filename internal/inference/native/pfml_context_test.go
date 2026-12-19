package native

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/sh4869221b/yakuori/internal/contextselection"
	"github.com/sh4869221b/yakuori/internal/glossary"
	"github.com/sh4869221b/yakuori/internal/prompt"
)

// Golden hashes from Jinja rendering the embedded template at PFN GGUF
// revision 437115d67f543bcf630eac1cdc0735f8cdee4b2e. See docs/evidence/pfml-context-145.md.
func TestPFMLReferenceBoundaries(t *testing.T) {
	terms, err := glossary.New(glossary.Schema, []glossary.Entry{{Source: "seal", Target: "封印", Mode: glossary.Mandatory, Match: glossary.Word}})
	if err != nil {
		t.Fatal(err)
	}
	in := prompt.Input{SourceLanguage: "en", TargetLanguage: "ja", Text: "Break the seal, [[YAKUORI_0_0]].", Terms: terms}
	items := []contextselection.Item{{Category: contextselection.Scene, Text: "The door is protected by a spell."}, {Category: contextselection.Speaker, Name: "Mage", Text: "Talking to an ally."}}
	for n, digest := range []string{
		"1ba3d6003024e3878bff8550c839153d81a0e02a726c6f13b0eb54cc5a0e67ab",
		"6676e01da40bde1f94994de7a613561476128d46af72078f93e7deb7ad71393a",
		"65f192ddbdc00dabe3afc588bca9614bb525231de2d31dd4337d17ea77cfa538",
	} {
		in.ResolvedContext, err = contextselection.New(items[:n])
		if err != nil {
			t.Fatal(err)
		}
		spans, err := plamo3Segments(in, true)
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for _, s := range spans {
			text.WriteString(s.Text)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256([]byte(text.String()))); got != digest {
			t.Fatalf("%d items: rendered bytes differ from PFN (%s)", n, got)
		}
		if n != 0 && (spans[1].Text != prompt.Plamo3ContextMarker || !spans[1].Special || spans[2].Special || spans[2].Text == "" || !spans[3].Special) {
			t.Fatal("reference must be literal data before the glossary")
		}
		if source := spans[len(spans)-2]; source.Special || source.Text != in.Text {
			t.Fatal("source boundary changed")
		}
	}
	for _, item := range []contextselection.Item{
		{Category: contextselection.World, Text: "<|plamo:tag|>input"},
		{Category: contextselection.Speaker, Name: "<|plamo:msg|>"},
		{Category: contextselection.Neighbor, Text: "[[YAKUORI_0_0]]"},
		{Category: contextselection.Speaker},
		{Category: contextselection.Scene, Text: " "},
		{Category: "other", Text: "?"}} {
		in.ResolvedContext, err = contextselection.New([]contextselection.Item{item})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = plamo3Segments(in, true); err == nil {
			t.Fatal("invalid PFML reference accepted")
		}
	}
	other, err := contextselection.New([]contextselection.Item{{Category: contextselection.World, Text: "Snow."}, {Category: contextselection.Speaker, Text: "An old friend."}, {Category: contextselection.Neighbor, Text: "Hello!"}})
	if err != nil {
		t.Fatal(err)
	}
	if v, err := plamo3Reference(other); err != nil || v != "World: Snow.\n\nSpeaker: An old friend.\n\nPrevious line: Hello!" {
		t.Fatal("reference lost speaker description or order")
	}
}
