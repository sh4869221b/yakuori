//go:build gpu && rocm && linux && amd64

package rocm

import (
	"math"
	"os"
	"slices"
	"testing"

	"github.com/sh4869221b/yakuori/internal/inference/native/model"
	"github.com/sh4869221b/yakuori/internal/inference/native/vulkan"
)

// Compare independent implementations of packed projections and attention.
// Release the first device before uploading the same model to the second.
func TestVulkanLogits(t *testing.T) {
	path := os.Getenv("YAKUORI_PLAMO_MODEL")
	if path == "" {
		t.Skip("set YAKUORI_PLAMO_MODEL to a local GGUF or checkpoint directory")
	}
	ctx := t.Context()
	w, err := model.Load(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ids := make([]int, Batch+3)
	for i := range ids {
		ids[i] = (i*17 + 7) % w.Config.Vocab
	}
	v, err := vulkan.New(ctx, w, len(ids))
	if err != nil {
		t.Fatal(err)
	}
	logits, err := v.Forward(ctx, ids, 0)
	want := slices.Clone(logits)
	if closeErr := v.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	d, err := New(ctx, w, len(ids))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	got, err := d.Forward(ctx, ids, 0)
	if err != nil {
		t.Fatal(err)
	}
	var worst float64
	for i := range want {
		worst = max(worst, math.Abs(float64(got[i])-float64(want[i])))
	}
	t.Logf("%d logits, max absolute difference %.7g", len(got), worst)
	if !(worst < 0.002) {
		t.Fatal("ROCm and Vulkan logits diverged")
	}
}
