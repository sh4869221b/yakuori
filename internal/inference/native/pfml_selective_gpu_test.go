//go:build pfmlcontext && gpu && linux && amd64

package native

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/prompt"
)

// TestSelectivePFML compares actual, unmodified native requests on one engine.
// Keep build, counting, assertions and output outside the Generate timer.
func TestSelectivePFML(t *testing.T) {
	fixtures := selectiveFixtures(t)
	ctx := t.Context()
	e := openPlamo(t)
	info, err := e.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	contextID, ok := inference.ResolvedContextPrompt(info)
	if !ok || contextID != prompt.Plamo3ContextIdentity() || info.Prompt != prompt.Plamo3Identity() ||
		info.Backend != "webgpu" || !info.ResidentActive || info.KVPrecision != "f32" ||
		info.DecodePath != "vulkan-resident" || info.ComputeQuant != "q4k" || info.ContextTokens != 4096 {
		t.Fatalf("expected pinned PLaMo PFML on resident Vulkan: pinned=%t backend=%s path=%s kv=%s quant=%s context=%d", ok, info.Backend, info.DecodePath, info.KVPrecision, info.ComputeQuant, info.ContextTokens)
	}
	policy, err := inference.NewGenerationPolicy(inference.PolicySchemaV1, 128, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	warm, err := e.NewRequest(ctx, prompt.Input{SourceLanguage: "en", TargetLanguage: "ja", Text: "The library is open."}, policy)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := warm.Policy()
	if !slices.Equal(snapshot.StopIDs, []int{1, 16}) {
		t.Fatalf("unexpected stops %v", snapshot.StopIDs)
	}
	t.Logf("fixture=%s model=%x backend=%s quant=%s path=%s GPU=%q driver=%q policy=%+v", selectiveDigest, info.ModelSHA256, info.Backend, info.ComputeQuant, info.DecodePath, info.GPUName, info.GPUDriver, snapshot)
	type trial struct {
		req    inference.GenerationRequest
		sample selectiveSample
	}
	var pairs [][2]trial
	for _, fixture := range fixtures {
		id := fixture.id
		var pair [2]trial
		for i, in := range fixture.inputs {
			req, err := e.NewRequest(ctx, in, policy)
			want := warm.Identity()
			if i == 1 {
				want.Prompt = contextID
			}
			if err != nil || req.Identity() != want || req.ProtectedSource() != in.Text ||
				!req.ResolvedContext().Equal(in.ResolvedContext) || !reflect.DeepEqual(req.Policy(), snapshot) {
				t.Fatalf("changed request %s/%d: %v", id, i, err)
			}
			count, err := e.CountTokens(ctx, req)
			if err != nil || count <= 0 || count != len(req.TokenIDs()) {
				t.Fatalf("count %s/%d: %v", id, i, err)
			}
			pair[i] = trial{req, selectiveSample{
				ID: id, Variant: want.Prompt.Variant, Input: count,
				Selection: fmt.Sprintf("%x", in.ResolvedContext.Fingerprint()),
				Prompt:    fmt.Sprintf("%x", sha256.Sum256([]byte(req.RenderedPrompt()))),
			}}
		}
		pairs = append(pairs, pair)
	}
	if result, err := e.Generate(ctx, warm); err != nil || result.Finish != inference.Stop || result.Text == "" {
		t.Fatalf("warmup: %v, %v", result.Finish, err)
	}
	for round := range 12 {
		for j := range pairs {
			// Rotate the starting row; each fixture sees six AB and six BA runs.
			i := (round + j) % len(pairs)
			for pos := range 2 {
				item := &pairs[i][(round+i+pos)%2]
				s := &item.sample
				start := time.Now()
				out, err := e.Generate(ctx, item.req)
				us := time.Since(start).Microseconds()
				if err != nil || out.Finish != inference.Stop || out.PromptTokens != s.Input ||
					out.OutputTokens <= 0 || strings.TrimSpace(out.Text) == "" || !reflect.DeepEqual(out.Policy, snapshot) {
					t.Fatalf("%s/%s round %d: %v %v", s.ID, s.Variant, round+1, out.Finish, err)
				}
				if round > 0 && (s.Translation != out.Text || s.Output != out.OutputTokens) {
					t.Fatalf("%s/%s unstable output on round %d", s.ID, s.Variant, round+1)
				}
				s.Translation, s.Output = out.Text, out.OutputTokens
				s.Microseconds = append(s.Microseconds, us)
			}
		}
	}
	for _, pair := range pairs {
		for _, item := range pair {
			row, err := json.Marshal(item.sample)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("synthetic=%s", row)
		}
	}
}
