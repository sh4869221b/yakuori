//go:build linux

package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/inference"
)

type batchFixture struct {
	t                    *testing.T
	source, output, work string
	paths                config.Paths
	engine               *translationEngine
	loads                int
}

const batchThree = batchPrefix + `{"id":"first","source":"private first","context":{"speaker":"keeper"}},{"id":"second","source":"private second"},{"id":"third","source":"private third"}]}`

func newBatchFixture(t *testing.T, raw string) *batchFixture {
	t.Helper()
	root := t.TempDir()
	if !translationPublicationSupported(t, root) {
		t.Skip("needs ext4 or Btrfs")
	}
	cmd, paths, e := translationFixtureAt(t, root, raw)
	e.info.RequestedBackend = "cpu"
	return &batchFixture{t: t, source: cmd.options.Source, output: filepath.Join(root, "final.json"), work: filepath.Join(root, "work"), paths: paths, engine: e}
}

func (f *batchFixture) path(parts ...string) string {
	return filepath.Join(append([]string{f.work}, parts...)...)
}

func (f *batchFixture) call(ctx context.Context, want int, mode string, options ...string) string {
	f.t.Helper()
	args := []string{"batch", mode, "--work-dir", f.work, "--backend", "cpu", "--output", f.output, "--reserve-bytes", "800"}
	args = append(args, options...)
	args = append(args, f.source)
	var diag, out bytes.Buffer
	before, closed := f.loads, f.engine.closed
	code := runWithTranslationOpener(ctx, args, &out, &diag, func() (config.Paths, error) { return f.paths, nil }, nil, func(ctx context.Context, be string) (string, inference.Engine, error) {
		f.loads++
		return f.engine.open(ctx, be)
	})
	if code != want || out.Len() != 0 || strings.Contains(diag.String(), "private") || strings.Contains(diag.String(), "訳文") {
		f.t.Fatalf("%s code=%d want %d, stdout=%d diag=%s", mode, code, want, out.Len(), diag.String())
	}
	if f.loads-before > 1 || f.engine.closed-closed != f.loads-before {
		f.t.Fatal("model ownership mismatch")
	}
	return diag.String()
}

func batchRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func batchPut(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
func (f *batchFixture) absent() {
	f.t.Helper()
	if _, err := os.Lstat(f.output); !errors.Is(err, os.ErrNotExist) {
		f.t.Fatal("partial output")
	}
}

func TestBatchExecutionAndReadOnlyVerification(t *testing.T) {
	f := newBatchFixture(t, batchThree)
	if s := f.call(t.Context(), ExitOK, "run", "--progress"); strings.Count(s, "completed ") != 3 || !strings.Contains(s, "batches=3/3 state=published") || f.loads != 1 || f.engine.generated != 3 {
		t.Fatal(s)
	}
	if len(readTranslationTM(t, f.paths)) != 3 {
		t.Fatal("wrong TM scope")
	}
	data := batchRead(t, f.output)
	var doc struct {
		Units []struct {
			ID, Source, Translation string
			Context                 map[string]string
		}
	}
	if json.Unmarshal(data, &doc) != nil || len(doc.Units) != 3 || doc.Units[0].Context["speaker"] != "keeper" {
		t.Fatal("metadata lost")
	}
	for i, id := range []string{"first", "second", "third"} {
		r := doc.Units[i]
		if r.ID != id || r.Source != "private "+id || r.Translation != f.engine.text {
			t.Fatal("changed order or text")
		}
	}
	manifest := batchRead(t, f.path("manifest.jsonl"))
	if bytes.Contains(manifest, []byte("private")) || bytes.Contains(manifest, []byte(f.engine.text)) {
		t.Fatal("plaintext in manifest")
	}
	f.call(t.Context(), ExitOK, "verify")
	f.call(t.Context(), ExitFailure, "run")
	f.call(t.Context(), ExitFailure, "resume")
	if f.engine.generated != 3 || !bytes.Equal(manifest, batchRead(t, f.path("manifest.jsonl"))) || !bytes.Equal(data, batchRead(t, f.output)) {
		t.Fatal("verify changed files")
	}
	batchPut(t, f.output, append(data, ' '))
	f.call(t.Context(), ExitFailure, "verify")
	batchPut(t, f.output, data)
	f.output += ".again"
	f.work += "-again"
	f.call(t.Context(), ExitOK, "run")
	if f.engine.generated != 3 || !bytes.Equal(data, batchRead(t, f.output)) {
		t.Fatal("exact TM not reused")
	}
}

func TestBatchVerifyRespectsTMOwnership(t *testing.T) {
	f := newBatchFixture(t, batchThree)
	f.call(t.Context(), ExitFailure, "verify")
	if _, err := os.Lstat(config.ResolveStoragePaths(f.paths).TMFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("verify created a new TM")
	}
	f.call(t.Context(), ExitOK, "run")
	old := batchRead(t, f.path("manifest.jsonl"))
	owner, err := openTranslationTM(t.Context(), f.paths, false)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if s := f.call(t.Context(), ExitFailure, "verify"); !strings.Contains(s, "translation memory is busy") {
		t.Fatal(s)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	f.call(t.Context(), ExitOK, "verify")
	if f.engine.generated != 3 || !bytes.Equal(old, batchRead(t, f.path("manifest.jsonl"))) {
		t.Fatal("verification changed completed work")
	}
}

func TestBatchInterruptedAfterFinalRename(t *testing.T) {
	f := newBatchFixture(t, batchThree)
	f.call(t.Context(), ExitOK, "run")
	file := f.path("manifest.jsonl")
	m := batchRead(t, file)
	ready := m[:bytes.LastIndexByte(m[:len(m)-1], '\n')+1]
	batchPut(t, file, ready)
	raw := batchRead(t, f.output)
	if s := f.call(t.Context(), ExitFailure, "verify"); !strings.Contains(s, "publication is unconfirmed") {
		t.Fatal(s)
	}
	f.call(t.Context(), ExitFailure, "resume")
	if !bytes.Equal(ready, batchRead(t, file)) || !bytes.Equal(raw, batchRead(t, f.output)) || f.engine.generated != 3 {
		t.Fatal("claimed or modified an unconfirmed publication")
	}
	batchPut(t, f.output, append(raw, ' '))
	if s := f.call(t.Context(), ExitFailure, "verify"); strings.Contains(s, "output matches") {
		t.Fatal("accepted different bytes")
	}
}

func TestBatchActualOutputOverflow(t *testing.T) {
	f := newBatchFixture(t, batchPrefix+`{"id":"one","source":"ok"},{"id":"two","source":"`+strings.Repeat("x", 430)+`"}]}`)
	f.engine.duringGenerate = func(context.Context) error {
		if f.engine.generated == 2 {
			f.engine.text = strings.Repeat("長", 320)
		}
		return nil
	}
	s := f.call(t.Context(), ExitFailure, "run")
	if !strings.Contains(s, "batches=1/2 state=failed") || !strings.Contains(s, "attempt_TMCommitted=false") ||
		f.engine.generated != 2 || len(readTranslationTM(t, f.paths)) != 1 {
		t.Fatal(s)
	}
	f.absent()
	f.call(t.Context(), ExitOK, "verify")
	f.call(t.Context(), ExitFailure, "resume")
	if f.engine.generated != 2 {
		t.Fatal("retried automatically")
	}
}

func TestBatchGlossaryOverlappingProtectedText(t *testing.T) {
	f := newBatchFixture(t, batchPrefix+`{"id":"tag","source":"Use {name}","protection":[{"start":4,"end":10,"kind":"placeholder","ordered":true}]}]}`)
	gloss := termFile(t, `[{"source":"name","target":"名前","mode":"mandatory","match":"literal"}]`)
	f.call(t.Context(), ExitFailure, "run", "--glossary", gloss)
	f.absent()
	if f.engine.generated != 0 || len(readTranslationTM(t, f.paths)) != 0 {
		t.Fatal("conflicting protected text reached generation")
	}
}

func TestBatchExplicitRetry(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		name := "failed"
		if cancelled {
			name = "canceled"
		}
		t.Run(name, func(t *testing.T) {
			f := newBatchFixture(t, batchThree)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.engine.duringGenerate = func(context.Context) error {
				if f.engine.generated == 2 {
					if cancelled {
						cancel()
						return ctx.Err()
					}
					return errors.New("private generation failure")
				}
				return nil
			}
			s := f.call(ctx, ExitFailure, "run")
			if !strings.Contains(s, "batches=1/3 state="+name) || f.engine.generated != 2 || len(readTranslationTM(t, f.paths)) != 1 {
				t.Fatal(s)
			}
			f.absent()
			manifest := f.path("manifest.jsonl")
			before := batchRead(t, manifest)
			first := f.path("batch-0001-attempt-0001", "output.json")
			info, err := os.Stat(first)
			if err != nil {
				t.Fatal(err)
			}
			f.call(t.Context(), ExitOK, "verify")
			f.call(t.Context(), ExitFailure, "resume")
			f.call(t.Context(), ExitFailure, "resume", "--retry-failed", "1")
			f.call(t.Context(), ExitFailure, "resume", "--retry-failed", "3")
			if f.engine.generated != 2 || !bytes.Equal(before, batchRead(t, manifest)) {
				t.Fatal("implicit or incorrect retry")
			}
			f.absent()
			f.engine.duringGenerate = nil
			f.call(t.Context(), ExitOK, "resume", "--retry-failed", "2")
			f.call(t.Context(), ExitOK, "verify")
			after, err := os.Stat(first)
			if err != nil || !os.SameFile(info, after) || info.ModTime() != after.ModTime() || f.engine.generated != 4 || len(readTranslationTM(t, f.paths)) != 3 {
				t.Fatal("regenerated completed batch or did not commit")
			}
			if !bytes.HasPrefix(batchRead(t, manifest), before) {
				t.Fatal("erased earlier attempt")
			}
			batchRead(t, f.path("batch-0002-attempt-0002", "output.json"))
		})
	}
}

func TestBatchRetryAfterCommitKeepsPrivateEvidence(t *testing.T) {
	f := newBatchFixture(t, batchThree)
	conflict := f.path("batch-0002-attempt-0001", "output.json")
	f.engine.duringGenerate = func(context.Context) error {
		if f.engine.generated == 2 {
			batchPut(t, conflict, []byte("external"))
		}
		return nil
	}
	s := f.call(t.Context(), ExitFailure, "run")
	if !strings.Contains(s, "batches=1/3 state=failed") || !strings.Contains(s, "attempt_TMCommitted=true") ||
		f.engine.generated != 2 || len(readTranslationTM(t, f.paths)) != 2 {
		t.Fatal(s)
	}
	f.absent()
	f.call(t.Context(), ExitOK, "verify")
	f.call(t.Context(), ExitFailure, "resume")
	f.absent()
	f.engine.duringGenerate = nil
	f.call(t.Context(), ExitOK, "resume", "--retry-failed", "2")
	f.call(t.Context(), ExitOK, "verify")
	if string(batchRead(t, conflict)) != "external" || f.engine.generated != 3 || len(readTranslationTM(t, f.paths)) != 3 {
		t.Fatal("lost previous evidence or regenerated a committed translation")
	}
	batchRead(t, f.path("batch-0002-attempt-0002", "output.json"))
}

func TestBatchRejectsChangedPlanModelAndTM(t *testing.T) {
	f := newBatchFixture(t, batchThree)
	f.engine.duringGenerate = func(context.Context) error {
		if f.engine.generated == 2 {
			return errors.New("stop")
		}
		return nil
	}
	f.call(t.Context(), ExitFailure, "run")
	f.engine.duringGenerate = nil
	manifest := f.path("manifest.jsonl")
	retry := func() {
		t.Helper()
		f.call(t.Context(), ExitFailure, "resume", "--retry-failed", "2")
		f.absent()
		if f.engine.generated != 2 {
			t.Fatal("generated before checking prior work")
		}
	}
	for _, path := range []string{f.source, manifest, f.path("batch-0001-attempt-0001", "input.json"), f.path("batch-0001-attempt-0001", "output.json")} {
		raw := batchRead(t, path)
		batchPut(t, path, append(raw, ' '))
		retry()
		batchPut(t, path, raw)
	}
	f.output += ".other"
	retry()
	f.output = strings.TrimSuffix(f.output, ".other")
	f.engine.info.ModelSHA256[0] = 2
	f.engine.info.Tokenizer.ModelSHA256[0] = 2
	retry()
	f.engine.info.ModelSHA256[0] = 1
	f.engine.info.Tokenizer.ModelSHA256[0] = 1
	f.engine.info.Template.RendererVersion = "v2"
	retry()
	f.engine.info.Template.RendererVersion = "v1"
	f.call(t.Context(), ExitOK, "verify")
	db, err := sql.Open("sqlite", "file:"+config.ResolveStoragePaths(f.paths).TMFile+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("DELETE FROM tm"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	retry()
	f.call(t.Context(), ExitFailure, "verify")
}

func TestBatchLastCheckAndExplicitResume(t *testing.T) {
	f := newBatchFixture(t, batchThree)
	first := f.path("batch-0001-attempt-0001", "output.json")
	var saved []byte
	f.engine.duringGenerate = func(context.Context) error {
		if f.engine.generated == 3 {
			saved = batchRead(t, first)
			batchPut(t, first, bytes.Replace(saved, []byte(f.engine.text), []byte("edited"), 1))
		}
		return nil
	}
	f.call(t.Context(), ExitFailure, "run")
	f.absent()
	if len(readTranslationTM(t, f.paths)) != 3 {
		t.Fatal("lost earlier TM after final failure")
	}
	f.call(t.Context(), ExitFailure, "verify")
	batchPut(t, first, saved)
	f.call(t.Context(), ExitFailure, "resume", "--retry-failed", "1")
	f.call(t.Context(), ExitOK, "resume")
	if f.engine.generated != 3 {
		t.Fatal("regenerated successful units")
	}
}

func TestBatchRejectsBadOptionsBeforeOpeningModel(t *testing.T) {
	for _, args := range [][]string{
		{"run", "--backend", "openai", "--work-dir", "w", "--output", "o", "s"},
		{"run", "--backend", "cpu", "--work-dir", "w", "--retry-failed", "1", "--output", "o", "s"},
		{"run", "--backend", "cpu", "--work-dir", "w", "--output", "o", "--in-place", "s"},
		{"run", "--backend", "cpu", "--work-dir", "w", "--output", "o", "--backend", "rocm", "s"},
		{"resume", "--backend", "cpu", "--work-dir", "w", "--output", "o", "--retry-failed", "0", "s"},
		{"verify", "--backend", "cpu", "--work-dir", "w", "--output", "o", "--retry-failed", "1", "s"},
	} {
		if code := run(append([]string{"batch"}, args...), io.Discard, io.Discard, func() (config.Paths, error) { t.Fatal("unexpected paths"); return config.Paths{}, nil }); code != ExitUsage {
			t.Fatal("bad options accepted")
		}
	}
}

func TestBatchLostJournalTailAndConcurrentChange(t *testing.T) {
	f := newBatchFixture(t, batchThree)
	f.engine.duringGenerate = func(context.Context) error {
		if f.engine.generated == 2 {
			return errors.New("stop")
		}
		return nil
	}
	f.call(t.Context(), ExitFailure, "run")
	manifest := f.path("manifest.jsonl")
	original := batchRead(t, manifest)
	first := bytes.IndexByte(original, '\n') + 1
	batchPut(t, manifest, original[:first])
	f.call(t.Context(), ExitFailure, "verify")
	f.call(t.Context(), ExitFailure, "resume")
	if !bytes.Equal(batchRead(t, manifest), original[:first]) {
		t.Fatal("lost history treated as pending")
	}
	batchPut(t, manifest, original)
	f.engine.duringGenerate = func(context.Context) error {
		if f.engine.generated == 3 {
			raw := batchRead(t, manifest)
			batchPut(t, manifest, bytes.Replace(raw, []byte("running"), []byte("changed"), 1))
		}
		return nil
	}
	f.call(t.Context(), ExitFailure, "resume", "--retry-failed", "2")
	f.absent()
}

func TestBatchProtectionAndGlossary(t *testing.T) {
	// A protected-only unit and an empty unit must still go through validation.
	raw := batchPrefix + `{"id":"tag","source":"{name}","protection":[{"start":0,"end":6,"kind":"placeholder","ordered":true}]},{"id":"term","source":"Door"},{"id":"empty","source":""}]}`
	f := newBatchFixture(t, raw)
	gloss := f.source + ".terms"
	batchPut(t, gloss, []byte(`[{"source":"Door","target":"訳文","mode":"mandatory","match":"word"}]`))
	f.call(t.Context(), ExitOK, "run", "--glossary", gloss)
	if f.engine.generated != 1 || len(readTranslationTM(t, f.paths)) != 3 {
		t.Fatalf("calls=%d", f.engine.generated)
	}
	f.call(t.Context(), ExitFailure, "verify")
	f.call(t.Context(), ExitOK, "verify", "--glossary", gloss)
	b := batchRead(t, f.output)
	if !bytes.Contains(b, []byte(`"translation":"{name}"`)) || !bytes.Contains(b, []byte(`"translation":""`)) {
		t.Fatal("protection or empty lost")
	}
	batchPut(t, f.output, bytes.Replace(b, []byte(`"translation":"{name}"`), []byte(`"translation":"{edit}"`), 1))
	f.call(t.Context(), ExitFailure, "verify", "--glossary", gloss)
}

func TestBatchRefusesImplicitBackendAndDestinationChanges(t *testing.T) {
	f := newBatchFixture(t, batchThree)
	f.engine.info.RequestedBackend = "webgpu"
	f.call(t.Context(), ExitFailure, "run")
	f.engine.info.RequestedBackend = "cpu"
	if f.engine.generated != 0 {
		t.Fatal("backend mismatch generated")
	}
	f.engine.duringGenerate = func(context.Context) error {
		if f.engine.generated == 2 {
			batchPut(t, f.output, []byte("external"))
		}
		return nil
	}
	f.call(t.Context(), ExitFailure, "run")
	if string(batchRead(t, f.output)) != "external" || len(readTranslationTM(t, f.paths)) != 3 {
		t.Fatal("replaced destination or removed TM")
	}
	// Simulate the external owner unblocking the destination, then resume
	// publication from validated batches. Never promote a prior stage.
	if err := os.Remove(f.output); err != nil {
		t.Fatal(err)
	}
	f.call(t.Context(), ExitOK, "resume")
	if f.engine.generated != 3 {
		t.Fatal("unexpected regeneration")
	}
	f.call(t.Context(), ExitOK, "verify")
}
