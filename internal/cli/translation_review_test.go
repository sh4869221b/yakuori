package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/localize"
)

const reviewedSource = `{"schema":"yakuori.generic-json","version":1,"source_language":"en","target_language":"ja","scope":{"game_namespace":"qa","artifact_namespace":"sample"},"units":[{"id":"a","source":"Private {name}","protection":[{"start":8,"end":14,"kind":"placeholder","ordered":false}]},{"id":"b","source":"Open"},{"id":"c","source":""}]}`

type reviewFixture struct {
	input, root string
	paths       config.Paths
	engine      *contextCLIEngine
	args        []string
	template    []byte
}

type testReview struct {
	Binding  map[string]string `json:"binding"`
	Reviewer map[string]any    `json:"reviewer"`
	Units    []testReviewRow   `json:"units"`
}

type testReviewRow struct {
	Binding     map[string]string `json:"binding"`
	Decision    string            `json:"decision"`
	Translation string            `json:"translation"`
}

func newReviewFixture(t *testing.T, withContext bool) reviewFixture {
	t.Helper()
	root := t.TempDir()
	cmd, paths, model := translationFixtureAt(t, root, reviewedSource)
	model.generateErr = errors.New("review must not generate")
	f := reviewFixture{input: cmd.options.Source, root: root, paths: paths, engine: &contextCLIEngine{translationEngine: model}, args: translationArgs("localize")}
	f.args[len(f.args)-1] = "generic-json"
	if withContext {
		p := translationPack()
		p.Units = nil
		p.Scope.Artifacts[0].OriginalArtifactDigest = reviewHash([]byte(reviewedSource))
		file := filepath.Join(root, "pack.json")
		writeTranslationPack(t, file, p)
		f.args = append(f.args, "--context-pack", file)
	}
	path := filepath.Join(root, "template.json")
	f.run(t, path, ExitOK, "--review-template")
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("Private")) || bytes.Contains(data, []byte("{name}")) {
		t.Fatalf("bad draft, err=%v", err)
	}
	if _, err := os.Lstat(config.ResolveStoragePaths(paths).TMFile); !os.IsNotExist(err) {
		t.Fatal("template opened TM")
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("template is not private")
	}
	f.template = data
	return f
}

func (f reviewFixture) run(t *testing.T, path string, want int, flags ...string) {
	t.Helper()
	args := append(append([]string{}, f.args...), flags...)
	args = append(args, "--output", path, f.input)
	var out, diag bytes.Buffer
	code := runWithTranslationOpener(t.Context(), args, &out, &diag, func() (config.Paths, error) { return f.paths, nil }, nil, f.engine.open)
	if code != want || out.Len() != 0 || f.engine.generated != 0 || strings.Contains(diag.String(), "Private") || strings.Contains(diag.String(), "検証訳") ||
		want == ExitOK && diag.Len() != 0 {
		t.Fatalf("exit=%d wanted=%d generations=%d diag=%s", code, want, f.engine.generated, diag.String())
	}
}

func (f reviewFixture) draft(t *testing.T) testReview {
	t.Helper()
	var doc testReview
	if err := json.Unmarshal(f.template, &doc); err != nil || len(doc.Units) != 3 || doc.Units[2].Decision != "preserve" {
		t.Fatalf("template: %v", err)
	}
	doc.Reviewer = map[string]any{"kind": "ai", "name": "test-model-v1", "provenance": "synthetic review 1", "license": map[string]string{"name": "MIT", "permission": "allowed"}}
	doc.Units[0].Decision = "accept"
	doc.Units[0].Translation = "検証訳 {name}"
	doc.Units[1].Decision = "accept"
	doc.Units[1].Translation = "開く"
	return doc
}

func (f reviewFixture) apply(t *testing.T, doc testReview, want int) string {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	input, output := filepath.Join(dir, "review.json"), filepath.Join(dir, "out.json")
	if err = os.WriteFile(input, data, 0600); err != nil {
		t.Fatal(err)
	}
	f.run(t, output, want, "--reviewed", input)
	if want != ExitOK {
		if _, err = os.Stat(output); !os.IsNotExist(err) {
			t.Fatal("invalid review was published")
		}
		return ""
	}
	raw, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestReviewedTemplate(t *testing.T) {
	f := newReviewFixture(t, false)
	doc := f.draft(t)
	if doc.Units[0].Binding["source_sha256"] != reviewHash([]byte("Private {name}")) || doc.Binding["artifact_sha256"] != reviewHash([]byte(reviewedSource)) {
		t.Fatal("incorrect hashes")
	}
	path := filepath.Join(f.root, "template.json")
	f.run(t, path, ExitFailure, "--review-template")
	now, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(f.template, now) {
		t.Fatal("template replaced")
	}
	for _, bad := range []string{string(f.template), `{"binding":{},"binding":{}}`, `{"units":[null]}`, strings.Repeat("a", localize.ReviewFileBytes+1), string([]byte{255})} {
		if _, err := localize.ReadReviewedTranslations([]byte(bad)); err == nil {
			t.Fatal("unreviewed or invalid data")
		}
	}
	approved, _ := json.Marshal(doc)
	for _, prefix := range []string{`"reviewer":{},`, `"unknown":1,`, `"reviewer":null,`} {
		if _, err := localize.ReadReviewedTranslations([]byte("{" + prefix + string(approved[1:]))); err == nil {
			t.Fatal("unknown/duplicate data")
		}
	}
	for _, flags := range [][]string{{"--reviewed", "-"}, {"--reviewed", "a", "--reviewed", "b"}, {"--reviewed", "a", "--review-template"}, {"--reviewed", "a", "--replace-output"}, {"--review-template", "--backend", "openai", "--openai-model", "example"}} {
		f.run(t, filepath.Join(f.root, "new.json"), ExitUsage, flags...)
	}
}

func TestExternalReview(t *testing.T) {
	f := newReviewFixture(t, true)
	if !translationPublicationSupported(t, f.root) {
		t.Skip("requires ext4 or Btrfs")
	}
	doc := f.draft(t)
	published := f.apply(t, doc, ExitOK)
	if !strings.Contains(published, `"translation":"検証訳 {name}"`) || !strings.Contains(published, `"translation":"開く"`) || !strings.Contains(published, `"translation":""`) {
		t.Fatal("missing reviewed or preserved translation")
	}
	if f.apply(t, doc, ExitOK) != published || len(readTranslationTM(t, f.paths)) != 3 {
		t.Fatal("review reuse")
	}
	doc.Reviewer["kind"] = "human"
	doc.Reviewer["name"] = "synthetic-human-role"
	f.apply(t, doc, ExitOK)
	doc.Units[1].Translation = "開ける"
	f.apply(t, doc, ExitOK)
	rows := readTranslationTM(t, f.paths)
	ai, human := 0, 0
	for _, r := range rows {
		var p struct {
			Review struct {
				Kind string `json:"kind"`
			} `json:"external_review"`
		}
		if err := json.Unmarshal(r.Profile, &p); err != nil {
			t.Fatal(err)
		}
		switch p.Review.Kind {
		case "ai":
			ai++
		case "human":
			human++
		default:
			t.Fatal("provenance missing")
		}
	}
	if ai != 3 || human != 4 {
		t.Fatalf("ai=%d, human=%d", ai, human)
	}
	// The source is unchanged but the effective selection is different.
	p := translationPack()
	p.Units = nil
	p.World[0].Text = "different"
	p.Scope.Artifacts[0].OriginalArtifactDigest = reviewHash([]byte(reviewedSource))
	writeTranslationPack(t, filepath.Join(f.root, "pack.json"), p)
	f.apply(t, doc, ExitFailure)
	if len(readTranslationTM(t, f.paths)) != 7 {
		t.Fatal("changed context was imported")
	}
}

func TestExternalReviewRejections(t *testing.T) {
	f := newReviewFixture(t, false)
	if !translationPublicationSupported(t, f.root) {
		t.Skip("requires ext4 or Btrfs")
	}
	cases := map[string]func(*testReview){
		"ai or human":      func(d *testReview) { d.Reviewer["kind"] = "external" },
		"no reviewer":      func(d *testReview) { d.Reviewer["name"] = "" },
		"no provenance":    func(d *testReview) { delete(d.Reviewer, "provenance") },
		"denied":           func(d *testReview) { d.Reviewer["license"].(map[string]string)["permission"] = "denied" },
		"rejected":         func(d *testReview) { d.Units[1].Decision = "reject" },
		"pending":          func(d *testReview) { d.Units[1].Decision = "pending" },
		"missing":          func(d *testReview) { d.Units = d.Units[:2] },
		"additional":       func(d *testReview) { d.Units = append(d.Units, d.Units[0]) },
		"duplicate":        func(d *testReview) { d.Units[1] = d.Units[0] },
		"order":            func(d *testReview) { d.Units[0], d.Units[1] = d.Units[1], d.Units[0] },
		"changed preserve": func(d *testReview) { d.Units[2].Translation = "追加" },
		"forged editable": func(d *testReview) {
			d.Units[2].Binding["mode"] = "translate"
			d.Units[2].Decision = "accept"
			d.Units[2].Translation = "追加"
		},
		"protection": func(d *testReview) { d.Units[0].Translation = "破損" },
		"wrapper":    func(d *testReview) { d.Units[1].Translation = "Translation: 開く" },
		"stage overflow": func(d *testReview) {
			d.Units[0].Translation = strings.Repeat("あ", 260) + " {name}"
			d.Units[1].Translation = strings.Repeat("い", 250)
		},
	}
	for key := range f.draft(t).Binding {
		cases["header-"+key] = func(d *testReview) { d.Binding[key] = "changed" }
	}
	for key := range f.draft(t).Units[0].Binding {
		cases["unit-"+key] = func(d *testReview) { d.Units[0].Binding[key] = "changed" }
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			d := f.draft(t)
			edit(&d)
			f.apply(t, d, ExitFailure)
			if len(readTranslationTM(t, f.paths)) != 0 {
				t.Fatal("committed rejected input")
			}
		})
	}
}

func reviewHash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func TestExternalReviewExcludedFromGenerationEvidence(t *testing.T) {
	args := []string{"--format", "w3strings", "--source-language", "en", "--target-language", "ja", "--game", "game", "--artifact", "a", "--output", "out"}
	for _, flag := range [][]string{{"--reviewed", "file"}, {"--review-template"}} {
		argv := append(append([]string{}, args...), flag...)
		if _, err := RunW3Acceptance(t.Context(), append(argv, "input"), config.Paths{}, nil, nil, nil); !errors.Is(err, errInvalidLocalizeArguments) {
			t.Fatal("review was allowed into a generation run")
		}
	}
}
