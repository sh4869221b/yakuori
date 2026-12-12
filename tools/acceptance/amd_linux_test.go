//go:build linux

package acceptance

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sh4869221b/yakuori/internal/inference"
)

func TestAMDClientsAndActivity(t *testing.T) {
	dir := t.TempDir()
	write := func(fd, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, fd), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const pci = "0000:03:00.0"
	const device = "drm-driver: amdgpu\ndrm-pdev: " + pci + "\n"
	write("1", device+"drm-client-id: 42\ndrm-resident-vram: 3 MiB\ndrm-memory-vram: 3 MiB\ndrm-engine-gfx: 80 ns\n")
	write("2", device+"drm-client-id: 42\ndrm-resident-vram: 3 MiB\ndrm-engine-gfx: 80 ns\n")
	write("3", device+"drm-client-id: 43\ndrm-memory-vram: 5 KiB\ndrm-cycles-compute: 100\n")
	write("4", "drm-driver: amdgpu\ndrm-pdev: 0000:05:00.0\ndrm-client-id: 99\n")
	before, err := readAMDClients(dir, pci)
	if err != nil || len(before) != 2 || before["42"].vram != 3<<20 || before["43"].vram != 5<<10 {
		t.Fatalf("AMD clients = %v, %v", before, err)
	}
	if observed, advanced := amdEngineActivity(before, before); !observed || advanced {
		t.Fatalf("unchanged activity = %v, %v", observed, advanced)
	}
	write("1", device+"drm-client-id: 42\ndrm-resident-vram: 3 MiB\ndrm-engine-gfx: 100 ns\n")
	write("3", device+"drm-client-id: 43\ndrm-memory-vram: 5 KiB\ndrm-cycles-compute: 99\n")
	after, err := readAMDClients(dir, pci)
	if observed, advanced := amdEngineActivity(before, after); err != nil || !observed || !advanced {
		t.Fatalf("active engine = %v, %v, %v", observed, advanced, err)
	}
	write("1", device+"drm-client-id: 42\ndrm-resident-vram: 3 MiB\ndrm-engine-gfx: 100 ns\ndrm-engine-compute: 200 ns\n")
	started, err := readAMDClients(dir, pci)
	if observed, advanced := amdEngineActivity(after, started); err != nil || !observed || !advanced {
		t.Fatalf("previously unused engine = %v, %v, %v", observed, advanced, err)
	}
	if observed, advanced := amdEngineActivity(before, nil); observed || advanced {
		t.Fatalf("missing activity = %v, %v", observed, advanced)
	}
	write("5", device+"drm-client-id: 44\n")
	if _, err := readAMDClients(dir, pci); err == nil {
		t.Fatal("missing VRAM was treated as observed")
	}
}

func TestWebGPUModelPinMatchesWorkerReplace(t *testing.T) {
	const fork = "github.com/sh4869221b/goinfer/backend/webgpu"
	const revision = "994cbf5ee38dd8dcc612aad6e6803ac79f772f3b"
	const version = "v0.0.0-20261106011512-994cbf5ee38d"
	build := BuildInfo{WebGPUModulePath: fork, Modules: map[string]string{webGPUModule: version}}
	if !webGPUPinMatches(build, fork+"@"+revision) {
		t.Fatal("full revision did not match the worker pseudo-version")
	}
	for _, pin := range []string{webGPUModule + "@" + revision, fork + "@" + version, fork + "@0" + revision[1:]} {
		if webGPUPinMatches(build, pin) {
			t.Fatalf("accepted mismatched model pin %q", pin)
		}
	}
}

func TestNativeWorkerBackendPins(t *testing.T) {
	for _, backend := range []string{"webgpu", "cuda"} {
		t.Run(backend, func(t *testing.T) {
			gpuModule := puregoModule
			if backend == "cuda" {
				gpuModule = cudaModule
			}
			build := BuildInfo{Modules: map[string]string{aikitModule: "v2.2.1", gpuModule: "v0.1.0"}}
			info := inference.ModelInfo{
				RequestedBackend: backend, Backend: backend, BackendPin: nativeRuntimePin,
				ResidentActive: true, ResidentContextCap: 4096, KVPrecision: "f32",
				WebGPUBackendPin: nativeVulkanPin, CUDABackendPin: nativeCUDAPin,
				DecodePath: "vulkan-resident", GPUName: "test GPU", GPUDriver: "test driver",
				Tokenizer: inference.TokenizerIdentity{BackendPin: nativeRuntimePin},
				Template:  inference.TemplateIdentity{RendererVersion: nativeRuntimePin},
			}
			if !workerBackendMatches(build, info, backend) {
				t.Fatal("native worker pins did not match")
			}
			changed := info
			changed.Backend = "cpu"
			if workerBackendMatches(build, changed, backend) {
				t.Fatal("CPU fallback matched the GPU backend")
			}
			changed = info
			changed.WebGPUBackendPin, changed.CUDABackendPin = "yakuori/vulkan-v0", "yakuori/cuda-v0"
			if workerBackendMatches(build, changed, backend) {
				t.Fatal("stale GPU implementation matched")
			}
			build.Modules[gpuModule] = "github.com/example/fork@v0.1.0"
			if workerBackendMatches(build, info, backend) {
				t.Fatal("GPU module replacement matched")
			}
		})
	}
}

func TestWorkerBuildMatchesModuleVersions(t *testing.T) {
	runner := BuildInfo{Revision: "test", Modified: "false", GoVersion: "go1.27.3", Modules: map[string]string{aikitModule: "v2.2.1"}}
	worker := runner
	worker.Modules = map[string]string{aikitModule: "v2.2.1"}
	if !runner.matches(worker) {
		t.Fatal("equal module versions did not match")
	}
	worker.Modules[aikitModule] = "v2.2.0"
	if runner.matches(worker) {
		t.Fatal("different aikit version matched the runner build")
	}
}
