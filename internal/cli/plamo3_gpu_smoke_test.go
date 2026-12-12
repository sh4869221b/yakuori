//go:build cpusmoke && gpu && linux && amd64

package cli

import (
	"os"
	"testing"
)

// Use -tags cpusmoke,gpu to exercise the registry, real resident inference
// and exact TM reuse with a local PLaMo 3 GGUF, including the larger sizes.
func TestPlamoVulkanCLI(t *testing.T) {
	path := os.Getenv("YAKUORI_PLAMO_MODEL")
	if path == "" {
		t.Skip("set YAKUORI_PLAMO_MODEL to a local PLaMo GGUF or checkpoint")
	}
	testPlamoCLI(t, path, "plamo3-gpu", "webgpu")
}
