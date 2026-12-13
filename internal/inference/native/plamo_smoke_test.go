//go:build cpusmoke || gpu || rocm

package native

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/modelbundle"
	"github.com/sh4869221b/yakuori/internal/prompt"
)

// YAKUORI_PLAMO_MODEL accepts a distribution directory, a managed bundle or
// a GGUF. Keep setup and disk I/O out of the warm generation measurement.
func openPlamo(t testing.TB) *Engine {
	t.Helper()
	path := os.Getenv("YAKUORI_PLAMO_MODEL")
	if path == "" {
		t.Skip("set YAKUORI_PLAMO_MODEL for real PLaMo inference")
	}
	backend := os.Getenv("YAKUORI_PLAMO_BACKEND")
	if backend == "" {
		backend = "cpu"
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.IsDir() {
		f, err := os.Create(filepath.Join(t.TempDir(), "model.bundle"))
		if err != nil {
			t.Fatal(err)
		}
		err = modelbundle.Pack(t.Context(), f, path)
		if closeErr := f.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
		path = f.Name()
	}
	started := time.Now()
	e, err := OpenWithOptions(t.Context(), path, Options{Backend: backend, ComputeQuant: "int4", ContextTokens: 4096})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	m, err := e.Info(t.Context())
	if err != nil || m.Template.Family != plamo3Family || m.Backend != backend || (backend != "cpu" && !m.ResidentActive) {
		t.Fatalf("expected resident %s or selected CPU with PFML, got backend=%s family=%s resident=%t err=%v", backend, m.Backend, m.Template.Family, m.ResidentActive, err)
	}
	t.Logf("backend=%s GPU=%q load=%s", backend, m.GPUName, time.Since(started))
	return e
}

func plamoRequest(t testing.TB, e *Engine, from, to, text string) inference.GenerationRequest {
	t.Helper()
	policy, err := inference.NewGenerationPolicy(inference.PolicySchemaV1, 96, 90*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.NewRequest(t.Context(), prompt.Input{SourceLanguage: from, TargetLanguage: to, Text: text}, policy)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPlamoTranslate(t *testing.T) {
	e := openPlamo(t)
	for _, tc := range []struct{ from, to, text string }{
		{"en", "ja", "The meeting has been moved to next Monday."},
		{"ja", "en", "会議は来週の月曜日に変更されました。"},
	} {
		r := plamoRequest(t, e, tc.from, tc.to, tc.text)
		started := time.Now()
		out, err := e.Generate(t.Context(), r)
		t.Logf("%s-%s prompt=%d output=%d elapsed=%s PLaMo output=%q", tc.from, tc.to, out.PromptTokens, out.OutputTokens, time.Since(started), out.Text)
		japanese := strings.ContainsFunc(out.Text, func(r rune) bool { return unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Han) })
		if err != nil || out.Finish != inference.Stop || strings.TrimSpace(out.Text) == "" || japanese != (tc.to == "ja") || strings.Contains(out.Text, "<|plamo:") {
			t.Fatalf("translation failed: finish=%s err=%v", out.Finish, err)
		}
	}
}

func BenchmarkPlamoTranslate(b *testing.B) {
	e := openPlamo(b)
	r := plamoRequest(b, e, "en", "ja", "The meeting has been moved to next Monday.")
	warm, err := e.Generate(b.Context(), r)
	if err != nil || warm.Finish != inference.Stop || warm.OutputTokens == 0 {
		b.Fatalf("warmup: finish=%s err=%v", warm.Finish, err)
	}
	b.ResetTimer()
	for b.Loop() {
		out, err := e.Generate(b.Context(), r)
		if err != nil || out.Finish != inference.Stop || out.Text != warm.Text {
			b.Fatalf("unstable generation: finish=%s err=%v", out.Finish, err)
		}
	}
	b.ReportMetric(float64(warm.OutputTokens), "output-tok/op")
	b.ReportMetric(float64(warm.PromptTokens), "prompt-tok/op")
}
