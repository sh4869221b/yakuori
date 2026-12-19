package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/contextpack"
	"github.com/sh4869221b/yakuori/internal/dictionary"
	"github.com/sh4869221b/yakuori/internal/glossary"
	"github.com/sh4869221b/yakuori/internal/inference"
)

func termFile(t *testing.T, raw string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "terms.json")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func dictionaryFiles(t *testing.T, e dictionary.Entry, r dictionary.Review) (string, string) {
	t.Helper()
	raw, err := json.Marshal(dictionary.Document{Version: 1, Entries: []dictionary.Entry{e}})
	if err != nil {
		t.Fatal(err)
	}
	ds, err := json.Marshal(map[string]any{"schema": "yakuori.dictionary-decisions/v1", "dictionary_sha256": reviewHash(raw),
		"decisions": []any{map[string]any{"id": e.ID, "review": r}}})
	if err != nil {
		t.Fatal(err)
	}
	return termFile(t, string(raw)), termFile(t, string(ds))
}

func cliTerm() dictionary.Entry {
	return dictionary.Entry{ID: "t1", Kind: dictionary.Term, SourceLanguage: "en", TargetLanguage: "ja", Source: "lantern", Target: "信号灯",
		Provenance: "private attribution", License: dictionary.License{Name: "fixture", Permission: dictionary.Allowed}, Confirmation: dictionary.Confirmed}
}

func TestLocalTerms(t *testing.T) {
	cmd, paths, base := translationFixture(t, "Carry lantern")
	model := &contextCLIEngine{translationEngine: base}
	check := func(ok bool, output string, wantCalls, wantRows int, flags ...string) string {
		t.Helper()
		base.text = output
		var out, diag bytes.Buffer
		args := translationArgs("translate", append(flags, cmd.options.Source)...)
		code := runWithTranslationOpener(t.Context(), args, &out, &diag, func() (config.Paths, error) { return paths, nil }, nil, model.open)
		if (code == ExitOK) != ok || ok && out.String() != output || !ok && out.Len() != 0 || base.generated != wantCalls || len(readTranslationTM(t, paths)) != wantRows ||
			strings.Contains(diag.String(), "lantern") || strings.Contains(diag.String(), "private") || strings.Contains(diag.String(), "信号灯") {
			t.Fatalf("exit=%d generated=%d rows=%d diag=%s", code, base.generated, len(readTranslationTM(t, paths)), diag.String())
		}
		return diag.String()
	}
	g := termFile(t, `[{"source":"lantern","target":"信号灯","mode":"mandatory","match":"word"},{"source":"unused","target":"他","mode":"prefer","match":"literal"}]`)
	check(true, "運ぶ", 1, 1)
	check(false, "訳文", 2, 1, "--glossary", g)
	check(true, "信号灯を運ぶ", 3, 2, "--glossary", g)
	check(true, "信号灯を運ぶ", 3, 2, "--glossary", g)
	if terms, err := model.requests[2].Terms().Entries(); err != nil || len(terms) != 1 || terms[0].Source != "lantern" || terms[0].Mode != glossary.Mandatory {
		t.Fatal("wrong request terms")
	}
	e := cliTerm()
	accept := dictionary.Review{Decision: dictionary.Accept, Mode: glossary.Mandatory, Match: glossary.Word}
	a, b := dictionaryFiles(t, e, accept)
	check(true, "信号灯を運搬", 4, 3, "--dictionary", a, "--dictionary-decisions", b)
	check(true, "信号灯を運搬", 4, 3, "--dictionary", a, "--dictionary-decisions", b)
	if model.requests[3].Terms() != model.requests[2].Terms() {
		t.Fatal("executable terms differ")
	}
	a, b = dictionaryFiles(t, e, dictionary.Review{Decision: dictionary.Reject})
	check(true, "運ぶ", 4, 3, "--dictionary", a, "--dictionary-decisions", b)
	e.Target = "ランタン"
	a, b = dictionaryFiles(t, e, accept)
	check(true, "ランタン", 5, 4, "--dictionary", a, "--dictionary-decisions", b)
	if diag := check(false, "", 5, 4, "--glossary", g, "--dictionary", a, "--dictionary-decisions", b); !strings.Contains(diag, "conflicting terminology") {
		t.Fatal(diag)
	}
	e.Context.Scene = "elsewhere"
	a, b = dictionaryFiles(t, e, accept)
	if diag := check(true, "運ぶ", 5, 4, "--dictionary", a, "--dictionary-decisions", b); !strings.Contains(diag, "context-mismatch=1") {
		t.Fatal(diag)
	}
	e.Context.Scene = ""
	accept.Mode = glossary.Prefer
	a, b = dictionaryFiles(t, e, accept)
	check(true, "灯りを運べ", 6, 5, "--dictionary", a, "--dictionary-decisions", b)
	if items, _ := model.requests[5].Terms().Entries(); len(items) != 1 || items[0].Mode != glossary.Prefer {
		t.Fatal("missing preference")
	}
}

type termEcho struct{ *translationEngine }

func (e *termEcho) Generate(ctx context.Context, r inference.GenerationRequest) (inference.GenerationResult, error) {
	e.text = strings.Replace(r.RenderedPrompt(), "Carry", "運べ", 1)
	return e.translationEngine.Generate(ctx, r)
}

func TestLocalTermProtectionAndRevalidation(t *testing.T) {
	cmd, paths, base := translationFixture(t, "Carry lantern")
	file := termFile(t, `[{"source":"lantern","mode":"protect","match":"literal"}]`)
	args := translationArgs("translate", "--glossary", file, cmd.options.Source)
	open := func(ctx context.Context, backend string) (string, inference.Engine, error) {
		id, _, err := base.open(ctx, backend)
		return id, &termEcho{base}, err
	}
	var out, diag bytes.Buffer
	for i := 0; i < 2; i++ {
		out.Reset()
		if code := runWithTranslationOpener(t.Context(), args, &out, &diag, func() (config.Paths, error) { return paths, nil }, nil, open); code != ExitOK || out.String() != "運べ lantern" || base.generated != 1 || diag.Len() != 0 {
			t.Fatalf("protection %d: %s", code, diag.String())
		}
		input := base.inputs[len(base.inputs)-1]
		if !input.Terms.Empty() || strings.Contains(input.Text, "lantern") || !strings.Contains(input.Text, "[[YAKUORI_") {
			t.Fatal("protection passed as a prompt term")
		}
	}
}

func TestLocalTermInputRefusal(t *testing.T) {
	cmd, paths, model := translationFixture(t, "Carry lantern")
	check := func(flags ...string) {
		t.Helper()
		var out, diag bytes.Buffer
		args := translationArgs("translate", append(flags, cmd.options.Source)...)
		if code := runWithTranslationOpener(t.Context(), args, &out, &diag, func() (config.Paths, error) { return paths, nil }, nil, model.open); code == ExitOK ||
			model.closed != 0 || model.generated != 0 || out.Len() != 0 || strings.Contains(diag.String(), "lantern") || strings.Contains(diag.String(), "private") {
			t.Fatalf("invalid settings reached model or leaked text: %d %s", code, diag.String())
		}
	}
	for _, raw := range []string{
		"null", "[]", strings.Repeat(" ", (256<<10)+1), string([]byte{255}),
		`[{"source":"lantern","source":"lantern","match":"literal","mode":"protect"}]`,
		`[{"Source":"lantern","match":"literal","mode":"protect"}]`,
		`[{"source":"lantern","target":null,"mode":"protect","match":"word"}]`,
		`[{"source":"\ud800","mode":"protect","match":"word"}]`,
		`[{"source":"lantern","mode":"protect","match":"word","other":"x"}]`,
	} {
		check("--glossary", termFile(t, raw))
	}
	check("--glossary", "")
	check("--glossary", "a", "--glossary", "b")
	check("--dictionary", "a")
	check("--dictionary-decisions", "a")
	check("--glossary", "a", "--backend", "openai", "--openai-model", "test")
	adopt := dictionary.Review{Decision: dictionary.Accept, Mode: glossary.Mandatory, Match: glossary.Word}
	for _, edit := range []func(*dictionary.Entry){
		func(e *dictionary.Entry) { e.Provenance = "" },
		func(e *dictionary.Entry) { e.License.Permission = dictionary.Denied },
		func(e *dictionary.Entry) { e.Confirmation = dictionary.Unconfirmed },
	} {
		e := cliTerm()
		edit(&e)
		a, b := dictionaryFiles(t, e, adopt)
		check("--dictionary", a, "--dictionary-decisions", b)
	}
	a, b := dictionaryFiles(t, cliTerm(), adopt)
	data, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(string(data), "t1", "absent", 1),
		strings.Replace(string(data), "accept", "unknown", 1),
		strings.Replace(string(data), `"decisions":[`, `"decisions":[{"id":"t1","review":{"decision":"reject"}},`, 1),
		strings.Replace(string(data), `"id":"t1"`, `"id":"t1","id":"t1"`, 1),
		strings.Replace(string(data), `"id":"t1"`, `"id":null`, 1),
	} {
		check("--dictionary", a, "--dictionary-decisions", termFile(t, bad))
	}
	raw, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	check("--dictionary", termFile(t, string(raw)+" "), "--dictionary-decisions", b)
	if len(readTranslationTM(t, paths)) != 0 {
		t.Fatal("wrote TM")
	}
}

func TestLocalDictionaryTranslationUsesSelectedScene(t *testing.T) {
	cmd, paths, base := translationFixture(t, contextSource)
	model := &contextCLIEngine{translationEngine: base}
	pack := translationPack()
	pack.Scenes = []contextpack.Scene{{ID: "gate", Summary: new("Courtyard entrance"), Artifacts: []string{"sample"}, Provenance: pack.World[0].Provenance}}
	pack.Units[0].SceneID = new("gate")
	path := filepath.Join(t.TempDir(), "pack.json")
	writeTranslationPack(t, path, pack)
	e := cliTerm()
	e.Kind, e.Source, e.Target = dictionary.Translation, contextSource, "門を開けよ"
	e.Scope = dictionary.Scope{Game: "qa", Artifact: "sample"}
	e.Unit = dictionary.Unit{Adapter: "text", FormatSchema: "text-v1", StableID: "document"}
	e.Context.Scene = "gate"
	a, b := dictionaryFiles(t, e, dictionary.Review{Decision: dictionary.Accept})
	check := func(want string, generated, rows int, flags ...string) string {
		t.Helper()
		var out, diag bytes.Buffer
		args := []string{"--dictionary", a, "--dictionary-decisions", b, "--context-pack", path}
		args = append(args, flags...)
		code := runWithTranslationOpener(t.Context(), translationArgs("translate", append(args, cmd.options.Source)...), &out, &diag, func() (config.Paths, error) { return paths, nil }, nil, model.open)
		if (code == ExitOK) != (want != "") || out.String() != want || base.generated != generated || len(readTranslationTM(t, paths)) != rows || strings.Contains(diag.String(), "門") {
			t.Fatalf("scene exit=%d calls=%d rows=%d diag=%s", code, base.generated, len(readTranslationTM(t, paths)), diag.String())
		}
		return diag.String()
	}
	if !strings.Contains(check("訳文", 1, 1), "reference-only=1") {
		t.Fatal("unselected scene permitted")
	}
	check(e.Target, 1, 2, "--context-category", "scene")
	check(e.Target, 1, 2, "--context-category", "scene")
	rule := termFile(t, `[{"source":"Open","target":"開館","mode":"mandatory","match":"word"}]`)
	check("", 1, 2, "--context-category", "scene", "--glossary", rule)
	a, b = dictionaryFiles(t, e, dictionary.Review{Decision: dictionary.Accept, Target: new("開門")})
	check("開門", 1, 3, "--context-category", "scene")
}

func TestLocalDictionaryExample(t *testing.T) {
	o := translationTerms{exchange: "testdata/dictionary-v1.json", decisions: "testdata/decisions-v1.json"}
	cat, err := o.catalog("")
	if err != nil {
		t.Fatal(err)
	}
	selected, err := cat.Select(dictionary.Query{Source: "Carry the signal lantern to the night watch.", SourceLanguage: "en", TargetLanguage: "ja"})
	if err != nil || len(selected.Terms) != 2 {
		t.Fatal("stale dictionary example")
	}
}
