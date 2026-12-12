//go:build gpu && linux && amd64

package vulkan

import (
	"fmt"
	"os"
	"testing"

	"github.com/sh4869221b/yakuori/internal/inference/native/internal/gputest"
	"github.com/sh4869221b/yakuori/internal/inference/native/model"
)

func TestResidentForward(t *testing.T) {
	if _, err := os.Stat("/dev/dri"); os.IsNotExist(err) {
		t.Skip("no DRM device")
	}
	gputest.Compare(t, func(w *model.Weights, capacity int) (gputest.Device, error) {
		return New(t.Context(), w, capacity)
	})
}

// BenchmarkResidentForward measures device time including submission and
// readback, excluding disk I/O and shader compilation. Fixed IDs isolate the
// one-token and prompt workloads from differences in translation length.
func BenchmarkResidentForward(b *testing.B) {
	path := os.Getenv("YAKUORI_PLAMO_MODEL")
	if path == "" {
		b.Skip("set YAKUORI_PLAMO_MODEL to a PLaMo GGUF or safetensors directory")
	}
	w, err := model.Load(b.Context(), path)
	if err != nil {
		b.Fatal(err)
	}
	defer w.Close()
	d, err := New(b.Context(), w, 4096)
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	b.Logf("%s %s wave=%d", d.Name, d.Driver, d.subgroup)
	for _, n := range []int{1, 26, 128} {
		b.Run(fmt.Sprintf("tokens=%d", n), func(b *testing.B) {
			ids := make([]int, n)
			for i := range ids {
				ids[i] = i + 1
			}
			if _, err := d.Forward(b.Context(), ids, 0); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				if _, err := d.Forward(b.Context(), ids, 0); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
