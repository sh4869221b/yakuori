//go:build batchsmoke && linux

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sh4869221b/yakuori/internal/adapter/genericjson"
	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/models"
	"golang.org/x/sys/unix"
)

type batchCounters struct {
	calls, prompt, output, loads int
	load                         time.Duration
}

type countedEngine struct {
	inference.Engine
	requestFactory
	counts *batchCounters
}

func (e countedEngine) Generate(ctx context.Context, r inference.GenerationRequest) (inference.GenerationResult, error) {
	v, err := e.Engine.Generate(ctx, r)
	if err == nil {
		e.counts.calls++
		e.counts.prompt += v.PromptTokens
		e.counts.output += v.OutputTokens
	}
	return v, err
}

// Each subtest can run in a fresh process. Peak RSS includes model setup.
// Acquisition, model registration and test fixture construction are not timed.
func TestBatchSmoke(t *testing.T) {
	for _, size := range []int{1, 64, 256, 4096} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			type row struct {
				ID          string `json:"id"`
				Source      string `json:"source"`
				Translation string `json:"translation,omitempty"`
			}
			rows := make([]row, size)
			for i := range rows {
				s := fmt.Sprintf("Open gate %d.", i+1)
				if i%4 == 3 {
					s = fmt.Sprintf("Do not open gate %d until both guards return.", i+1)
				}
				rows[i] = row{ID: fmt.Sprintf("gate-%04d", i+1), Source: s}
			}
			data, err := json.Marshal(map[string]any{"schema": "yakuori.generic-json", "version": 1,
				"scope":           map[string]string{"game_namespace": "sample", "artifact_namespace": "gates"},
				"source_language": "en", "target_language": "ja", "units": rows})
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			plan, err := genericjson.PlanBatches(ctx, data, genericjson.DefaultReserve)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("units=%d bytes=%d batches=%d plan=%v", size, len(data), len(plan.Batches), time.Since(start))
			peak := func() {
				var usage unix.Rusage
				if err := unix.Getrusage(unix.RUSAGE_SELF, &usage); err != nil {
					t.Fatal(err)
				}
				t.Logf("peak_rss_kib=%d", usage.Maxrss)
			}
			joined := os.Getenv("YAKUORI_BATCH_RUN") == "1"
			if size == 4096 && (!joined || os.Getenv("YAKUORI_BATCH_FULL") != "1") {
				peak()
				return
			}
			model := os.Getenv("YAKUORI_PLAMO_MODEL")
			if model == "" {
				t.Fatal("set YAKUORI_PLAMO_MODEL to a local PLaMo GGUF")
			}
			paths := config.Paths{
				Config: filepath.Join(root, "cfg"), Cache: filepath.Join(root, "cache"),
				Data: filepath.Join(root, "data"), State: filepath.Join(root, "state"),
			}
			// A separate temporary snapshot directory can avoid repeated disk writes.
			if dir := os.Getenv("YAKUORI_BATCH_CACHE"); dir != "" {
				paths.Cache, err = os.MkdirTemp(dir, "batch-smoke-")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.RemoveAll(paths.Cache); err != nil {
						t.Error(err)
					}
				})
			}
			registry := models.New(paths)
			entry, err := registry.Import(ctx, "plamo3-08b", model)
			if err != nil {
				t.Fatal(err)
			}
			if err = registry.Use(ctx, "plamo3-08b"); err != nil {
				t.Fatal(err)
			}

			backend := "cpu"
			if joined && os.Getenv("YAKUORI_BATCH_BACKEND") != "" {
				backend = os.Getenv("YAKUORI_BATCH_BACKEND")
			}
			t.Logf("model=%s backend=%s", entry.SHA256, backend)
			var first []byte

			for _, phase := range []string{"fresh", "reuse"} {
				var counts batchCounters
				open := func(ctx context.Context, be string) (string, inference.Engine, error) {
					start := time.Now()
					id, model, err := registry.OpenSelected(ctx, be)
					counts.load += time.Since(start)
					counts.loads++
					if err != nil {
						return "", nil, err
					}
					return id, countedEngine{model, model.(requestFactory), &counts}, nil
				}
				if joined {
					src := filepath.Join(root, "input.json")
					if err := os.WriteFile(src, data, 0600); err != nil {
						t.Fatal(err)
					}
					out := filepath.Join(root, phase+".json")
					args := []string{"batch", "run", "--output", out, "--work-dir", filepath.Join(root, phase), "--backend", backend, src}
					var diag bytes.Buffer
					begin := time.Now()
					code := runWithTranslationOpener(ctx, args, io.Discard, &diag, func() (config.Paths, error) { return paths, nil }, nil, open)
					elapsed := time.Since(begin)
					if code != ExitOK || counts.loads != 1 || phase == "fresh" && counts.calls != size || phase == "reuse" && counts.calls != 0 {
						t.Fatalf("batch exit=%d loads=%d calls=%d %s", code, counts.loads, counts.calls, diag.String())
					}
					raw, err := os.ReadFile(out)
					if err != nil {
						t.Fatal(err)
					}
					var all struct{ Units []row }
					if err = json.Unmarshal(raw, &all); err != nil || len(all.Units) != len(rows) {
						t.Fatal("invalid combined output")
					}
					for i, u := range all.Units {
						if u.ID != rows[i].ID || u.Source != rows[i].Source || u.Translation == "" {
							t.Fatal("changed unit")
						}
					}
					if phase == "fresh" {
						first = raw
					} else if !bytes.Equal(raw, first) {
						t.Fatal("different bytes on reuse")
					}
					ordered, err := json.Marshal(all.Units)
					if err != nil {
						t.Fatal(err)
					}
					t.Logf("ordered=%x", sha256.Sum256(ordered))
					t.Logf("%s bytes=%d prompt/output_tokens=%d/%d calls=%d loads=%d load=%v elapsed=%v sha256=%x", phase, len(raw), counts.prompt, counts.output, counts.calls, counts.loads, counts.load, elapsed, sha256.Sum256(raw))
					continue
				}
				inputBytes, outputBytes, sourceBytes, targetBytes, maxTarget := 0, 0, 0, 0, 0
				var observedRows []row
				begin := time.Now()
				for _, b := range plan.Batches {
					src := filepath.Join(root, fmt.Sprintf("%s-%d.json", phase, b.Number))
					dst := src + ".out"
					if err := os.WriteFile(src, b.Input(), 0600); err != nil {
						t.Fatal(err)
					}
					args := []string{"localize", "--format", "generic-json", "--game", "sample", "--artifact", "gates",
						"--source-language", "en", "--target-language", "ja", "--backend", "cpu", "--output", dst, src}
					if code := runWithTranslationOpener(ctx, args, io.Discard, io.Discard, func() (config.Paths, error) { return paths, nil }, nil, open); code != ExitOK {
						t.Fatalf("%s batch %d exit %d", phase, b.Number, code)
					}
					out, err := os.ReadFile(dst)
					if err != nil {
						t.Fatal(err)
					}
					if err := b.CheckOutput(out); err != nil {
						t.Fatal(err)
					}
					var observed struct{ Units []row }
					if err := json.Unmarshal(out, &observed); err != nil {
						t.Fatal(err)
					}
					observedRows = append(observedRows, observed.Units...)
					for _, e := range observed.Units {
						if e.Translation == "" {
							t.Fatal("missing translation")
						}
						targetBytes += len(e.Translation)
						maxTarget = max(maxTarget, len(e.Translation))
					}
					inputBytes += b.InputBytes
					outputBytes += len(out)
					sourceBytes += b.SourceBytes
				}
				ordered, err := json.Marshal(observedRows)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("ordered=%x", sha256.Sum256(ordered))
				t.Logf("%s input/output=%d/%d text=%d/%d longest=%d prompt/output_tokens=%d/%d calls=%d load=%v elapsed=%v",
					phase, inputBytes, outputBytes, sourceBytes, targetBytes, maxTarget,
					counts.prompt, counts.output, counts.calls, counts.load, time.Since(begin))
				if phase == "fresh" && counts.calls != size || phase == "reuse" && counts.calls != 0 {
					t.Fatal("wrong generation count")
				}
			}
			peak()
		})
	}
}
