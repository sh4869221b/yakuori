//go:build cpusmoke && rocm && linux && amd64

package cli

import "testing"

func TestPlamoROCmCLI(t *testing.T) {
	testPlamoGPU(t, "rocm")
}
