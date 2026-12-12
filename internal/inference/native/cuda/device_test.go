//go:build cuda && linux && amd64

package cuda

import (
	"strings"
	"testing"

	driver "github.com/eitamring/gocudrv/cuda"
	"github.com/sh4869221b/yakuori/internal/inference/native/internal/gputest"
	"github.com/sh4869221b/yakuori/internal/inference/native/model"
)

func TestUnavailableDevice(t *testing.T) {
	if driver.Init() == nil {
		if n, err := driver.DeviceCount(); err == nil && n > 0 {
			t.Skip("CUDA adapter available")
		}
	}
	w := &model.Weights{Config: model.Config{MaxPositions: 1}}
	d, err := New(t.Context(), w, 1)
	if d != nil || err == nil || !strings.Contains(err.Error(), "CUDA") {
		t.Fatalf("device=%v error=%v, want explicit CUDA refusal", d, err)
	}
}

func TestResidentForward(t *testing.T) {
	if err := driver.Init(); err != nil {
		t.Skipf("CUDA driver unavailable: %v", err)
	}
	if n, err := driver.DeviceCount(); err != nil || n == 0 {
		t.Skipf("no CUDA device: %v", err)
	}
	gputest.Compare(t, func(w *model.Weights, capacity int) (gputest.Device, error) {
		return New(t.Context(), w, capacity)
	})
}
