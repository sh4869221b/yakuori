//go:build cpusmoke && gpu && linux && amd64

package cli

import "testing"

// Use -tags cpusmoke,gpu to exercise the registry, real resident inference
// and exact TM reuse with a local PLaMo 3 GGUF, including the larger sizes.
func TestPlamoVulkanCLI(t *testing.T) {
	testPlamoGPU(t, "webgpu")
}
