//go:build linux

package acceptance

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/localize"
)

// Synthetic producer data and judgments for schema tests only.
func aiFixture(t *testing.T) (Manifest, Criteria, RunRecord, string) {
	t.Helper()
	m, c, r, root, _ := reviewFixture(t)
	c.GPUBackend = "webgpu"
	r.Status = "pass"
	r.RunnerBuild = BuildInfo{Revision: strings.Repeat("a", 40), Modified: "false", GoVersion: "test", Modules: map[string]string{aikitModule: "v2.0.0", puregoModule: "v0.1.0"}}
	r.OracleRevision, r.OracleModified = r.RunnerBuild.Revision, new(false)
	r.Measurement = &MeasurementRecord{Status: "complete", ModelQuant: "test", ModelQuantSource: "test-revision",
		Environment: SupervisorEnvironment{GPUStatus: "complete", GPUName: "test", GPUPCI: "0000:01:00.0", Driver: "test", GPUMemoryBytes: new(int64(1)),
			CPUModel: "test", LogicalCPUs: 1, RAMBytes: new(int64(1)), Kernel: "test", OS: "test", Architecture: "test", GoVersion: "test"}}
	f := &r.Runs[0]
	f.WorkerBuild, f.Mode, f.WorkerExit, f.Publication = r.RunnerBuild, "fresh", "pass", "published"
	f.Details.Policy.Schema = 1
	pin, err := decodeDigest(r.ModelSHA256)
	if err != nil {
		t.Fatal(err)
	}
	f.Details.Info = inference.ModelInfo{ModelSHA256: pin, RequestedBackend: "webgpu", Backend: "webgpu", BackendPin: nativeRuntimePin,
		ResidentActive: true, ResidentContextCap: 4096, KVPrecision: "f32", WebGPUBackendPin: nativeVulkanPin,
		DecodePath: "vulkan-resident", GPUName: "test", GPUDriver: "test", Tokenizer: inference.TokenizerIdentity{BackendPin: nativeRuntimePin},
		Template: inference.TemplateIdentity{RendererVersion: nativeRuntimePin}, ContextTokens: 4096, ConfiguredContextTokens: 4096, ModelContextTokens: 4096, ComputeQuant: "test"}
	f.Oracle = OracleResult{Comparison: "pass", Execution: "exited", ExitCode: new(0), GroupStatus: "cleared"}
	f.OracleRecordsCleanup = "pass"
	for i, u := range f.Units {
		if u.ID == "20" {
			f.Units[i].Kind = "unchanged"
		}
	}
	f.GenerateCalls, f.GeneratedUnits, f.ReusedUnits, f.UnchangedUnits = new(2), new(2), new(0), new(1)
	f.AcceptedUnits, f.TMVerifiedUnits = new(3), new(3)
	f.FinalValidationStatus, f.CommitStatus, f.TMVerificationStatus = "pass", "pass", "pass"
	f.FinalValidated, f.TMCommitted = new(true), new(true)
	f.MeasurementStatus, f.MeasurementWallSeconds = "complete", new(0.1)
	f.Measurement = &Measurement{
		RunID: f.RunID, ResourceStatus: "complete", ResultStatus: "available", ReapStatus: "reaped", GroupStatus: "cleared",
		ChildOutcome: "exited", ExitCode: new(0), StopReason: "none", LoadStatus: "complete", LoadSeconds: new(0.01),
		GenerationStatus: "complete", GenerationSeconds: new(0.05), GenerationCalls: new(2), GenerateCompleted: new(2), GenerateFailed: new(0),
		Validation: &localize.ValidationCounts{}, TMValidation: &localize.ValidationCounts{}, RSSBytes: new(int64(1)), ProcessVRAMBytes: new(int64(1)), AMDActivity: &AMDActivity{Observed: 2, Advanced: 2}}
	return m, c, r, root
}

func aiJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAIRequiresFreshGPUAndBoundOutput(t *testing.T) {
	m, c, run, root := aiFixture(t)
	raw := aiJSON(t, run)
	for _, bad := range [][]byte{
		append([]byte(`{"status":"pass",`), raw[1:]...),
		append([]byte(`{"Status":"pass",`), raw[1:]...),
		append(raw, '{', '}'),
	} {
		if _, err := GenerateAIReview(m, c, bad, root, root); err == nil {
			t.Fatal("accepted ambiguous producer JSON")
		}
	}
	cases := map[string]func(*RunRecord){
		"unmeasured": func(r *RunRecord) { r.Measurement = nil },
		"partial":    func(r *RunRecord) { r.Runs[0].Measurement = nil },
		"activity":   func(r *RunRecord) { r.Runs[0].Measurement.AMDActivity.Advanced-- },
		"missing":    func(r *RunRecord) { r.Runs = nil },
		"duplicate":  func(r *RunRecord) { r.Runs = append(r.Runs, r.Runs[0]) },
		"reuse only": func(r *RunRecord) { r.Runs[0].Mode = "reuse" },
		"mixed":      func(r *RunRecord) { r.Runs[0].Units[0].Kind = "tm" },
		"calls":      func(r *RunRecord) { r.Runs[0].GenerateCalls = new(0) },
		"pin":        func(r *RunRecord) { r.ModelSHA256 = strings.Repeat("e", 64) },
		"cpu":        func(r *RunRecord) { r.Runs[0].Details.Info.Backend = "cpu" },
		"worker":     func(r *RunRecord) { r.Runs[0].WorkerBuild.Modified = "true" },
		"glossary":   func(r *RunRecord) { r.GlossarySHA256 = strings.Repeat("a", 64) },
		"output":     func(r *RunRecord) { r.Runs[0].OutputSHA256 = strings.Repeat("1", 64) },
		"oracle":     func(r *RunRecord) { r.Runs[0].Oracle.Comparison = "fail" },
		"tm":         func(r *RunRecord) { r.Runs[0].TMCommitted = new(false) },
		"unit":       func(r *RunRecord) { r.Runs[0].Units[0].ID = "wrong" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			m, c, r, root := aiFixture(t)
			change(&r)
			if _, err := GenerateAIReview(m, c, aiJSON(t, r), root, root); err == nil {
				t.Fatal("accepted invalid run")
			}
		})
	}
}

func TestAIReviewScopeAndDisagreements(t *testing.T) {
	m, c, r, root := aiFixture(t)
	raw := aiJSON(t, r)
	want, err := GenerateAIReview(m, c, raw, root, root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := GenerateAIReview(m, c, raw, root, root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := SummarizeAIReview(want, got)
	if err != nil || s.Status != "incomplete" || s.Units.Unreviewed != 3 || s.Units.Pass != 0 {
		t.Fatalf("blank summary: %+v %v", s, err)
	}
	got.Evaluator = &AIEvaluator{Kind: "ai", Name: "example", Version: "example-1", Date: "2026-01-02T03:04:05Z"}
	a := AIAssessment{Verdict: "pass", Meaning: "pass", Coverage: "pass", Logic: "na", Terminology: "pass", Readability: "pass", Protection: "pass", Rationale: "private test note"}
	rows := got.Fixtures[0].Rows
	rows[0].Assessment = &a
	rev := a
	rev.Rationale = "alternate private note"
	rows[0].Reversed = &rev
	s, err = SummarizeAIReview(want, got)
	if err != nil || s.Rechecked != 1 || s.Disagreements != 0 || s.Units.Pass != 1 || s.Material["mod"].Unreviewed != 2 || s.Categories["mod"]["short_names"].Pass != 1 {
		t.Fatalf("partial: %+v %v", s, err)
	}
	for _, private := range []string{"Hello", "private", root, "example-1"} {
		if bytes.Contains(aiJSON(t, s), []byte(private)) {
			t.Fatal("private data in summary")
		}
	}
	empty, passage := a, a
	empty.Meaning, empty.Readability, empty.Terminology = "na", "na", "na"
	passage.Terminology = "na"
	rows[1].Assessment, rows[2].Assessment = &empty, &passage
	s, err = SummarizeAIReview(want, got)
	if err != nil || s.Status != "pass" || s.Units.Pass != 3 {
		t.Fatalf("complete: %+v %v", s, err)
	}
	rev.Logic = "pass"
	s, err = SummarizeAIReview(want, got)
	if err != nil || s.Status != "incomplete" || s.Disagreements != 1 || s.Units.Hold != 1 {
		t.Fatalf("dimension mismatch: %+v %v", s, err)
	}
	rev.Verdict, rev.Logic = "fail", "fail"
	s, err = SummarizeAIReview(want, got)
	if err != nil || s.Status != "fail" || s.Disagreements != 1 || s.Units.Fail != 1 {
		t.Fatalf("failure: %+v %v", s, err)
	}
	rows[2].Assessment = nil
	s, err = SummarizeAIReview(want, got)
	if err != nil || s.Status != "incomplete" || s.Units.Unreviewed != 1 || s.Units.Fail != 1 {
		t.Fatal("incomplete summary lost failing row")
	}
	rows[2].Assessment = &passage
	for name, change := range map[string]func(*AIReview){
		"empty meaning":     func(g *AIReview) { g.Fixtures[0].Rows[1].Assessment.Meaning = "pass" },
		"run":               func(g *AIReview) { g.Binding.RunSHA256 = "wrong" },
		"profile":           func(g *AIReview) { g.Binding.Profile = "wrong" },
		"criteria":          func(g *AIReview) { g.Binding.CriteriaDigest = "wrong" },
		"revision":          func(g *AIReview) { g.Fixtures[0].Revision = "wrong" },
		"human":             func(g *AIReview) { g.Evaluator.Kind = "human" },
		"missing evaluator": func(g *AIReview) { g.Evaluator = nil },
		"missing version":   func(g *AIReview) { g.Evaluator.Version = " " },
		"date":              func(g *AIReview) { g.Evaluator.Date = "unknown" },
		"drop":              func(g *AIReview) { g.Fixtures[0].Rows = g.Fixtures[0].Rows[:2] },
		"duplicate":         func(g *AIReview) { g.Fixtures[0].Rows[1] = g.Fixtures[0].Rows[0] },
		"source":            func(g *AIReview) { g.Fixtures[0].Rows[1].Source = "wrong" },
		"output":            func(g *AIReview) { g.Fixtures[0].Rows[1].Translation = "wrong" },
		"category":          func(g *AIReview) { g.Fixtures[0].Rows[0].Categories = nil },
		"empty protection":  func(g *AIReview) { g.Fixtures[0].Rows[1].Assessment.Protection = "na" },
		"term":              func(g *AIReview) { g.Fixtures[0].Rows[0].Assessment.Terminology = "na" },
		"rationale":         func(g *AIReview) { g.Fixtures[0].Rows[0].Assessment.Rationale = " " },
		"reverse only":      func(g *AIReview) { g.Fixtures[0].Rows[0].Assessment = nil },
		"contradiction":     func(g *AIReview) { g.Fixtures[0].Rows[0].Assessment.Coverage = "fail" },
	} {
		t.Run(name, func(t *testing.T) {
			var bad AIReview
			if err := json.Unmarshal(aiJSON(t, got), &bad); err != nil {
				t.Fatal(err)
			}
			change(&bad)
			if _, err := SummarizeAIReview(want, bad); err == nil {
				t.Fatal("accepted edited evidence")
			}
		})
	}
}

func TestAIReviewCommand(t *testing.T) {
	m, c, r, root := aiFixture(t)
	bin := filepath.Join(root, "review")
	if b, err := exec.Command("go", "build", "-o", bin, "./cmd/review").CombinedOutput(); err != nil {
		t.Fatalf("build: %s %v", b, err)
	}
	write := func(name string, b []byte) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	common := []string{"--manifest", write("manifest.json", aiJSON(t, m)), "--criteria", write("criteria.json", aiJSON(t, c)), "--run", write("run.json", aiJSON(t, r)), "--root", root}
	invoke := func(success bool, action, path string, extra ...string) []byte {
		t.Helper()
		args := append([]string{action}, common...)
		args = append(args, "--sheet", path)
		b, err := exec.Command(bin, append(args, extra...)...).CombinedOutput()
		if (err == nil) != success || bytes.Contains(b, []byte("Hello")) {
			t.Fatalf("%s: %v", action, err)
		}
		return b
	}
	sheet := filepath.Join(root, "ai.json")
	invoke(true, "generate-ai", sheet)
	if info, err := os.Stat(sheet); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("sheet permissions")
	}
	invoke(false, "generate-ai", sheet)
	invoke(false, "summarize-ai", sheet, "--sheet", sheet)
	invoke(false, "summarize-ai", sheet, "--run-id", "synthetic-fresh")
	invoke(false, "summarize", sheet)
	var s AIReviewSummary
	if err := json.Unmarshal(invoke(true, "summarize-ai", sheet), &s); err != nil || s.Units.Unreviewed != 3 {
		t.Fatal("blank summary")
	}
	human := filepath.Join(root, "human.json")
	invoke(true, "generate", human, "--run-id", "synthetic-fresh")
	invoke(false, "summarize-ai", human)
	raw, err := os.ReadFile(sheet)
	if err != nil {
		t.Fatal(err)
	}
	for _, edit := range [][2]string{
		{`"source": ""`, `"source": null`},
		{`"translation": "",`, ``},
		{`"evaluator": null`, `"evaluator": null,"evaluator": null`},
		{`"evaluator": null`, `"evaluator": null,"unknown": 1`},
	} {
		modified := bytes.Replace(raw, []byte(edit[0]), []byte(edit[1]), 1)
		if bytes.Equal(modified, raw) {
			t.Fatal("missing test field")
		}
		invoke(false, "summarize-ai", write("edited.json", modified))
	}
}
