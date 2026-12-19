//go:build rocm && linux && amd64

package rocm

import (
	"math"
	"os"
	"slices"
	"testing"

	"github.com/sh4869221b/yakuori/internal/inference/native/internal/gputest"
	"github.com/sh4869221b/yakuori/internal/inference/native/model"
)

func TestResidentForward(t *testing.T) {
	if _, err := os.Stat("/dev/kfd"); os.IsNotExist(err) {
		t.Skip("no KFD device")
	}
	gputest.Compare(t, func(w *model.Weights, capacity int) (gputest.Device, error) {
		return New(t.Context(), w, capacity)
	})
}

func TestResidentForwardSplit(t *testing.T) {
	path := os.Getenv("YAKUORI_PLAMO_MODEL")
	if path == "" {
		t.Skip("set YAKUORI_PLAMO_MODEL to a PLaMo GGUF or safetensors directory")
	}
	if _, err := os.Stat("/dev/kfd"); os.IsNotExist(err) {
		t.Skip("no KFD device")
	}
	ctx := t.Context()
	w, err := model.Load(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	const maxTokens = 2*Batch + 3
	d, err := New(ctx, w, maxTokens)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	forward := func(ids []int, pos int) []float32 {
		t.Helper()
		logits, err := d.Forward(ctx, ids, pos)
		if err != nil {
			t.Fatalf("forward at position %d with %d tokens: %v", pos, len(ids), err)
		}
		return logits
	}
	// Cross 64 keys (the first staged loads) and 256 keys (a second
	// softmax tile), then reuse the short and long graphs with fresh IDs.
	for seq, chunk := range []int{6, 31, Batch - 1, Batch, 6, Batch} {
		ids := make([]int, 2*chunk+3)
		for i := range ids {
			ids[i] = (1000 + seq + 17*i) % w.Config.Vocab
		}
		want := slices.Clone(forward(ids, 0))
		best := slices.Index(want, slices.Max(want))
		if got, err := d.ForwardToken(ctx, ids, 0); err != nil || got != best {
			t.Fatalf("sequence %d: GPU token=%d, want %d, err=%v", seq, got, best, err)
		}
		forward(ids[:chunk], 0)
		forward(ids[chunk:2*chunk], chunk)
		var got []float32
		for pos := 2 * chunk; pos < len(ids); pos++ {
			got = forward(ids[pos:pos+1], pos)
		}
		if len(got) != len(want) {
			t.Fatalf("sequence %d: got %d logits, want %d", seq, len(got), len(want))
		}
		for i, logit := range got {
			diff := math.Abs(float64(logit) - float64(want[i]))
			if !(diff <= 2e-3) {
				t.Fatalf("sequence %d: logit %d absolute difference %g exceeds 0.002 or is non-finite", seq, i, diff)
			}
		}
	}
}

func BenchmarkResidentForward(b *testing.B) {
	gputest.BenchmarkResidentForward(b, func(w *model.Weights, capacity int) (gputest.Device, error) {
		d, err := New(b.Context(), w, capacity)
		if err == nil {
			b.Logf("%s %s", d.Name(), d.Driver)
		}
		return d, err
	})
}
