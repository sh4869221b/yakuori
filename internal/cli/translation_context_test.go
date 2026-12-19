package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/contextpack"
	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/prompt"
)

type contextCLIEngine struct {
	*translationEngine
	requests []inference.GenerationRequest
}

func (e *contextCLIEngine) open(ctx context.Context, be string) (string, inference.Engine, error) {
	id, _, err := e.translationEngine.open(ctx, be)
	return id, e, err
}

func (e *contextCLIEngine) NewRequest(ctx context.Context, input prompt.Input, policy inference.GenerationPolicy) (inference.GenerationRequest, error) {
	req, err := e.translationEngine.NewRequest(ctx, input, policy)
	if err != nil || input.ResolvedContext.Empty() {
		return req, err
	}
	identity := req.Identity()
	identity.Prompt, _ = prompt.ResolvedContextIdentity(e.info.Prompt)
	messages, err := prompt.BuildResolvedContext(input)
	if err != nil {
		return inference.GenerationRequest{}, err
	}
	return inference.NewGenerationRequest(inference.PreparedRequest{
		Identity: identity, ResolvedContext: input.ResolvedContext, Terms: input.Terms,
		RenderedPrompt: messages.System + "\n" + messages.User, ProtectedSource: input.Text,
		TokenIDs: make([]int, 2+len(input.Text)), StopIDs: []int{42},
	}, policy)
}

func (e *contextCLIEngine) Generate(ctx context.Context, r inference.GenerationRequest) (inference.GenerationResult, error) {
	e.requests = append(e.requests, r)
	return e.translationEngine.Generate(ctx, r)
}

const contextSource = "Open."

func translationPack() contextpack.Pack {
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(contextSource)))
	provenance := contextpack.Provenance{Method: "manual", Version: "v1", Status: "confirmed", UserEdited: new(true),
		Sources: []contextpack.Source{{Kind: "manual", Reference: new("reference-01")}}}
	return contextpack.Pack{Schema: contextpack.Schema, SourceLanguage: "en", TargetLanguage: "ja",
		Scope: contextpack.Scope{GameNamespace: "qa", Artifacts: []contextpack.Artifact{{ArtifactNamespace: "sample", OriginalArtifactDigest: hash}}},
		World: []contextpack.World{{ID: "world", Text: "Private gate", Provenance: provenance}},
		Units: []contextpack.Unit{{ID: "unit", ArtifactNamespace: "sample", Adapter: "text", FormatSchema: "text-v1", StableID: "document", RawSourceDigest: hash, Provenance: provenance}},
	}
}

func writeTranslationPack(t *testing.T, path string, p contextpack.Pack) {
	t.Helper()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestTranslationContextProfile(t *testing.T) {
	cmd, paths, base := translationFixture(t, contextSource)
	engine := &contextCLIEngine{translationEngine: base}
	file := filepath.Join(t.TempDir(), "context.json")
	args := []string{"--context-pack", file, "--context-max-tokens", "7"}
	pack := translationPack()
	writeTranslationPack(t, file, pack)
	check := func(want string, calls, rows int, flags ...string) {
		t.Helper()
		engine.text = want
		var out, diag bytes.Buffer
		code := runWithTranslationOpener(t.Context(), translationArgs("translate", append(flags, cmd.options.Source)...), &out, &diag, func() (config.Paths, error) { return paths, nil }, nil, engine.open)
		if code != ExitOK || out.String() != want || diag.Len() != 0 || len(engine.requests) != calls || len(readTranslationTM(t, paths)) != rows {
			t.Fatalf("exit %d, calls %d, rows %d: %s", code, len(engine.requests), len(readTranslationTM(t, paths)), diag.String())
		}
	}
	check("開く", 1, 1)
	check("門を開く", 2, 2, args...)
	r := engine.requests[1]
	if r.ResolvedContext().Empty() || r.Identity().Prompt.Variant != "plain-resolved-context-v2" ||
		!strings.Contains(r.RenderedPrompt(), "Private gate") || r.ProtectedSource() != contextSource {
		t.Fatal("context was not actually rendered")
	}
	pack.World[0].Provenance.Version = "editor-v2"
	writeTranslationPack(t, file, pack)
	check("門を開く", 2, 2, args...)
	pack.World[0].Text = "Private door"
	writeTranslationPack(t, file, pack)
	check("扉を開く", 3, 3, args...)
	check("開く", 3, 3)
}

func TestTranslationContextRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*contextpack.Pack)
	}{
		{"game", func(p *contextpack.Pack) { p.Scope.GameNamespace = "other" }},
		{"language", func(p *contextpack.Pack) { p.TargetLanguage = "fr" }},
		{"artifact", func(p *contextpack.Pack) {
			p.Scope.Artifacts[0].ArtifactNamespace = "other"
			p.Units[0].ArtifactNamespace = "other"
		}},
		{"snapshot", func(p *contextpack.Pack) { p.Scope.Artifacts[0].OriginalArtifactDigest = strings.Repeat("a", 64) }},
		{"source", func(p *contextpack.Pack) { p.Units[0].RawSourceDigest = strings.Repeat("a", 64) }},
		{"wrong-id", func(p *contextpack.Pack) { p.Units[0].StableID = "other" }},
		{"missing provenance", func(p *contextpack.Pack) { p.World[0].Provenance.Sources = nil }},
		{"candidate", func(p *contextpack.Pack) { p.Units[0].Provenance.Status = "candidate" }},
		{"mixed", func(p *contextpack.Pack) { p.World[0].Provenance.Status = "candidate" }},
		{"nothing selected", func(p *contextpack.Pack) { p.World = nil }},
		{"unsupported", nil}, {"budget", nil}, {"echo", nil}, {"missing file", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, paths, base := translationFixture(t, contextSource)
			engine := &contextCLIEngine{translationEngine: base}
			p := translationPack()
			if tc.edit != nil {
				tc.edit(&p)
			}
			file := filepath.Join(t.TempDir(), "reviewed.json")
			if tc.name != "missing file" {
				writeTranslationPack(t, file, p)
			}
			flags := []string{"--context-pack", file}
			calls := 0
			switch tc.name {
			case "budget":
				flags = append(flags, "--context-max-tokens", "6")
			case "unsupported":
				base.info.Template.Family = "pfml"
			case "echo":
				base.text = `{"source_language":"ja","target_language":"ja","source":"訳","context":[]}`
				calls = 1
			}
			var out, diag bytes.Buffer
			code := runWithTranslationOpener(t.Context(), translationArgs("translate", append(flags, cmd.options.Source)...), &out, &diag, func() (config.Paths, error) { return paths, nil }, nil, engine.open)
			if code != ExitFailure || out.Len() != 0 || len(engine.requests) != calls || len(readTranslationTM(t, paths)) != 0 ||
				strings.Contains(diag.String(), "Private") || strings.Contains(diag.String(), contextSource) ||
				tc.name == "candidate" && !strings.Contains(diag.String(), "unconfirmed records") ||
				tc.name == "unsupported" && !strings.Contains(diag.String(), "does not support translation context") {
				t.Fatalf("exit %d, calls %d: %s", code, len(engine.requests), diag.String())
			}
		})
	}
}

func TestTranslationContextFlags(t *testing.T) {
	for _, flags := range [][]string{
		{"--context-pack", ""}, {"--context-pack", "a", "--context-pack", "b"},
		{"--context-max-tokens", "12"}, {"--context-category", "speaker"},
		{"--context-pack", "a", "--context-max-tokens", "2049"},
		{"--context-pack", "a", "--context-category", "all"},
		{"--backend", "openai", "--openai-model", "snapshot", "--context-pack", "a"},
	} {
		if _, _, err := parseTranslation("translate", translationArgs("translate", append(flags, "src")...)[1:]); err == nil {
			t.Fatalf("accepted %v", flags)
		}
	}
	cmd, _, err := parseTranslation("localize", translationArgs("localize", "--context-pack", "file", "--context-category", "scene", "--context-category", "speaker", "--context-category", "neighbor", "--output", "dst", "src")[1:])
	categories := cmd.contextOptions.categories
	if err != nil || !categories.Scene || !categories.Speaker || !categories.Neighbor {
		t.Fatalf("categories %v: %v", categories, err)
	}
}
