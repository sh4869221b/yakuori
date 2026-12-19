//go:build pfmlcontext && (cpusmoke || gpu)

package native

import (
	"crypto/sha256"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/sh4869221b/yakuori/internal/contextselection"
	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/inference/native/tokenizer"
	"github.com/sh4869221b/yakuori/internal/prompt"
)

// Explicitly requested local run only. All text in this test is synthetic.
func TestPFMLReferenceTrial(t *testing.T) {
	e := openPlamo(t)
	ctx := t.Context()
	info, err := e.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id, ok := inference.ResolvedContextPrompt(info)
	if !ok || id != prompt.Plamo3ContextIdentity() {
		t.Fatal("requires the pinned 0.8B GGUF and template")
	}
	for _, mutate := range []func(*inference.ModelInfo){
		func(i *inference.ModelInfo) { i.ModelSHA256[0] ^= 1 },
		func(i *inference.ModelInfo) { i.Template.Source += " " },
		func(i *inference.ModelInfo) { i.RemoteModel = "remote" },
		func(i *inference.ModelInfo) { i.Prompt = prompt.PlainIdentity() },
	} {
		changed := info
		mutate(&changed)
		if _, ok := inference.ResolvedContextPrompt(changed); ok {
			t.Fatal("accepted different identity")
		}
	}
	policy, err := inference.NewGenerationPolicy(inference.PolicySchemaV1, 128, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.NewContextRequest(ctx, "reference", policy); !errors.Is(err, ErrUnknownTemplate) {
		t.Fatal("enabled extraction")
	}
	source := "The seal is broken."
	var requests []inference.GenerationRequest
	for i, scene := range []string{"", "The door is protected by a spell.", "The wax on the envelope has a crack."} {
		in := prompt.Input{SourceLanguage: "en", TargetLanguage: "ja", Text: source}
		if i > 0 {
			in.ResolvedContext, err = contextselection.New([]contextselection.Item{{Category: contextselection.Scene, Text: scene}})
			if err != nil {
				t.Fatal(err)
			}
		}
		req, err := e.NewRequest(ctx, in, policy)
		if err != nil || req.ProtectedSource() != source || !req.ResolvedContext().Equal(in.ResolvedContext) || (i > 0) != (req.Identity().Prompt == id) {
			t.Fatalf("wrong reference request %d: %v", i, err)
		}
		// This authored fixture contains no literal PFML controls.
		full, err := e.tokenizer.EncodeSegments([]tokenizer.Segment{{Text: req.RenderedPrompt(), Special: true}}, false)
		if err != nil || !slices.Equal(full, req.TokenIDs()) {
			t.Fatal("segment and complete PFML token IDs differ")
		}
		t.Logf("case=%d model=%x renderer=%s selection=%x prompt=%x stops=%v", i, info.ModelSHA256, req.Identity().Prompt.Variant, req.ResolvedContext().Fingerprint(), sha256.Sum256([]byte(req.RenderedPrompt())), req.Policy().StopIDs)
		requests = append(requests, req)
	}
	if _, err = e.Generate(ctx, requests[0]); err != nil {
		t.Fatal(err)
	}
	for round := range 6 {
		for j := range requests {
			i := (round/2 + j) % len(requests)
			if round%2 != 0 {
				i = (round/2 + len(requests) - 1 - j) % len(requests)
			}
			req := requests[i]
			n, err := e.CountTokens(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			result, err := e.Generate(ctx, req)
			elapsed := time.Since(start)
			if err != nil || result.Finish != inference.Stop || result.Text == "" || result.PromptTokens != n {
				t.Fatalf("case=%d: finish=%s count=%d err=%v", i, result.Finish, n, err)
			}
			t.Logf("round=%d case=%d input=%d output=%d us=%d synthetic=%q", round+1, i, n, result.OutputTokens, elapsed.Microseconds(), result.Text)
		}
	}
}
