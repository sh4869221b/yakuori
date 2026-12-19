package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sh4869221b/yakuori/internal/adapter/genericjson"
	"github.com/sh4869221b/yakuori/internal/config"
)

const batchPrefix = `{"schema":"yakuori.generic-json","version":1,"source_language":"en","target_language":"ja","scope":{"game_namespace":"game","artifact_namespace":"table"},"units":[`

func TestBatchCLIPlan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input.json")
	raw := batchPrefix + `{"id":"01","source":"` + strings.Repeat("private", 100) + `"},{"id":"02","source":"` + strings.Repeat("private", 100) + `"}]}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	var plan genericjson.BatchPlan
	resolve := func() (config.Paths, error) { t.Fatal("unexpected storage access"); return config.Paths{}, nil }
	if code := run([]string{"batch", "plan", path}, &out, &diag, resolve); code != ExitOK || diag.Len() != 0 || strings.Contains(out.String(), "private") ||
		json.Unmarshal(out.Bytes(), &plan) != nil || len(plan.Batches) != 2 {
		t.Fatalf("plan failed %d: %s", code, diag.String())
	}
	for _, args := range [][]string{{"plan", "--reserve-bytes", "0", path}, {"plan", path, path}, {"plan", "--reserve-bytes", "981", path}, {"unknown"}} {
		out.Reset()
		if runBatch(t.Context(), args, &out, io.Discard) != ExitUsage || out.Len() != 0 {
			t.Fatal("invalid usage")
		}
	}
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if code := runBatch(cancelCtx, []string{"plan", path}, &out, io.Discard); code != ExitFailure || out.Len() != 0 {
		t.Fatal("cancelled plan")
	}
	for _, bad := range []string{raw + " private", strings.Replace(raw, `"02"`, `"01"`, 1), strings.Repeat("x", genericjson.PlanBytes+1)} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if runBatch(t.Context(), []string{"plan", path}, &out, &diag) != ExitFailure || out.Len() != 0 || strings.Contains(diag.String(), "private") {
			t.Fatal("invalid plan was published or leaked")
		}
	}
}

func TestBatchOutputOverflowBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	if !translationPublicationSupported(t, dir) {
		t.Skip("needs ext4 or Btrfs")
	}
	raw := batchPrefix + `{"id":"a","source":"` + strings.Repeat("s", 800) + `"}]}`
	p, err := genericjson.PlanBatches(t.Context(), []byte(raw), 128)
	if err != nil {
		t.Fatal(err)
	}
	original, paths, engine := translationFixtureAt(t, dir, string(p.Batches[0].Input()))
	engine.text = strings.Repeat("あ", 250)
	resultPath := filepath.Join(dir, "output.json")
	cmd, _, err := parseTranslation("localize", []string{"--format", "generic-json", "--game", "game", "--artifact", "table", "--source-language", "en", "--target-language", "ja", "--backend", "cpu", "--output", resultPath, original.options.Source})
	if err != nil {
		t.Fatal(err)
	}
	r, err := cmd.execute(t.Context(), io.Discard, paths, engine.open)
	if !errors.Is(err, config.ErrLimitExceeded) || r.TMCommitted || engine.generated != 1 {
		t.Fatalf("overflow, generated=%d committed=%v err=%v", engine.generated, r.TMCommitted, err)
	}
	if _, err := os.Stat(resultPath); !os.IsNotExist(err) || len(readTranslationTM(t, paths)) != 0 {
		t.Fatal("published output or TM after overflow")
	}
}
