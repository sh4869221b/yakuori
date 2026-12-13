//go:build gpu && linux && amd64

package vulkan

import (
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

func BenchmarkResidentForward(b *testing.B) {
	gputest.BenchmarkResidentForward(b, func(w *model.Weights, capacity int) (gputest.Device, error) {
		d, err := New(b.Context(), w, capacity)
		if err == nil {
			b.Logf("%s %s wave=%d", d.Name, d.Driver, d.subgroup)
		}
		return d, err
	})
}
