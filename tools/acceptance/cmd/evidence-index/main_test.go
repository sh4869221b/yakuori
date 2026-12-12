package main

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/sh4869221b/yakuori/tools/acceptance"
)

func TestEffectiveWebGPUPin(t *testing.T) {
	const module = "github.com/sh4869221b/goinfer/backend/webgpu"
	const revision = "994cbf5ee38dd8dcc612aad6e6803ac79f772f3b"
	source := []byte("const webGPUBackendPin = \"" + module + "@" + revision + "\"\n")
	pin, err := effectiveWebGPUPin(module, "v0.0.0-20261106011512-994cbf5ee38d", source)
	if err != nil || pin != module+"@"+revision {
		t.Fatalf("pin = %q, error = %v", pin, err)
	}
	if _, err := effectiveWebGPUPin(module, "v0.0.0-20261106011512-000000000000", source); err == nil {
		t.Fatal("a stale worker pin matched a new WebGPU module replacement")
	}
}

func TestTargetNativeInferencePins(t *testing.T) {
	const mod = "require (\n\tgithub.com/townsendmerino/aikit/v2 v2.2.1\n\tgithub.com/ebitengine/purego v0.11.2\n)\n"
	read := func(path string) ([]byte, error) {
		switch path {
		case "internal/inference/native/engine.go":
			return []byte("const backendPin = \"yakuori/native-v1\"\n"), nil
		case "internal/inference/native/webgpu.go":
			return []byte("const webGPUBackendPin = \"yakuori/vulkan-v1\"\n"), nil
		default:
			return nil, os.ErrNotExist
		}
	}
	pins := make(map[string]string)
	amd, err := targetInferencePins([]byte(mod), read, pins)
	want := map[string]string{
		"inference_runtime": "yakuori/native-v1",
		"gpu_backend":       "yakuori/vulkan-v1",
		"aikit":             "github.com/townsendmerino/aikit/v2@v2.2.1",
		"gpu_driver_module": "github.com/ebitengine/purego@v0.11.2",
	}
	if err != nil || !amd || !maps.Equal(pins, want) {
		t.Fatalf("AMD=%t pins=%v error=%v, want AMD and pins %v", amd, pins, err, want)
	}
	for _, line := range []string{
		"replace github.com/ebitengine/purego => ../purego\n",
		"require github.com/townsendmerino/goinfer v0.27.0\n",
	} {
		if _, err := targetInferencePins([]byte(mod+line), read, make(map[string]string)); err == nil {
			t.Fatalf("accepted target module mismatch in %q", line)
		}
	}
}

func TestNativeGPUOfflineEvidenceRequiresRuntimeAndModules(t *testing.T) {
	required := requirement{"R10.gpu-offline", "gpu-offline"}
	record := index{TargetRevision: "current"}
	pins := map[string]string{
		"inference_runtime": "yakuori/native-v1",
		"aikit":             "github.com/townsendmerino/aikit/v2@v2.2.1",
		"gpu_backend":       "yakuori/vulkan-v1",
		"gpu_driver_module": "github.com/ebitengine/purego@v0.11.2",
	}
	s := source{
		Kind: required.kind, Status: "pass", Revision: record.TargetRevision, Covers: []string{required.id},
		Location: "https://example.invalid/run", Command: "run test", Environment: "test host", Pins: maps.Clone(pins),
	}
	if err := checkSource(".", s, required, record, pins); err != nil {
		t.Fatal(err)
	}
	for pin := range pins {
		s.Pins = maps.Clone(pins)
		s.Pins[pin] = "stale"
		if err := checkSource(".", s, required, record, pins); err == nil || !strings.Contains(err.Error(), "pin mismatch for "+pin) {
			t.Fatalf("stale %s validation error = %v", pin, err)
		}
	}
}

func TestCheckAMDLimits(t *testing.T) {
	limits := gpuLimits{WallSeconds: 60, WorkerRSSBytes: 24 << 30, SampledVRAMBytes: 12 << 30}
	values := map[string]acceptance.Criterion{
		"duration_seconds": {Value: "60"},
		"ram_bytes":        {Value: "25769803776"},
		"vram_bytes":       {Value: "12884901888"},
	}
	if err := checkAMDLimits(values, limits); err != nil {
		t.Fatal(err)
	}
	values["vram_bytes"] = acceptance.Criterion{Value: "10737418240"}
	if err := checkAMDLimits(values, limits); err == nil || !strings.Contains(err.Error(), "vram_bytes") {
		t.Fatalf("error = %v, want AMD VRAM ceiling mismatch", err)
	}
}

func TestEvaluateEvidence(t *testing.T) {
	const revision = "current"
	pins := map[string]string{
		"goinfer": "current-module", "cpu_model_sha256": "cpu-model",
		"gpu_model_sha256": "gpu-model", "gpu_device": "AMD Radeon RX 9070 XT", "gpu_backend": "test-backend",
		"manifest": "fixtures-v2", "criteria": "criteria-amd-v1", "fixture/example": "example-pin",
		"w3_cpu_fixture_sha256": "w3-cpu-fixture",
	}
	limits := gpuLimits{WallSeconds: 60, WorkerRSSBytes: 24 << 30, SampledVRAMBytes: 12 << 30}
	newIndex := func() index {
		record := index{TargetRevision: revision, GPULimits: limits, Sources: make(map[string]source)}
		for _, required := range requirements {
			row := observation{
				ID: required.id, Status: "pass", Checks: []string{"executed test"},
				Sources: []string{required.id}, Notes: "Observed pass.",
			}
			sourcePins := make(map[string]string)
			for k, v := range pins {
				sourcePins[k] = v
			}
			evidence := source{
				Kind: required.kind, Status: "pass", Revision: revision, Pins: sourcePins, Covers: []string{required.id},
				Location: "https://example.invalid/run", Command: "run test", Environment: "test host",
			}
			if required.kind == "gpu-approval" {
				evidence.Revision, evidence.Command, evidence.Environment = "", "", ""
				evidence.GPULimits = limits
			}
			if required.id == "R9.gpu-performance" {
				evidence.GPULimits = limits
			}
			for _, check := range requiredSourceChecks[required.id] {
				observed := evidence
				observed.Checks = []string{check}
				record.Sources[check] = observed
				row.Sources = append(row.Sources, check)
			}
			record.Sources[required.id] = evidence
			record.Requirements = append(record.Requirements, row)
		}
		record.History = []observation{
			{ID: "issue-87-scope", Status: "deferred", Notes: "After v1."},
			{ID: "issue-87-verdict", Status: "fail", Notes: "Historical human failure."},
			{ID: "issue-87-review", Status: "human_incomplete", Notes: "Historical missing rows."},
		}
		return record
	}
	const gpu = "R7.gpu-resident-pipeline"
	const cpu = "R7.w3-cpu"
	for _, tc := range []struct {
		name      string
		edit      func(*index)
		omitCheck string
		blocker   string
		wantErr   string
	}{
		{name: "complete with deferred human review"},
		{name: "missing GPU despite CPU pass", edit: func(i *index) {
			i.Requirements = slices.DeleteFunc(i.Requirements, func(row observation) bool { return row.ID == gpu })
		}, blocker: gpu + ": missing"},
		{name: "required status cannot be deferred", edit: func(i *index) {
			i.Requirements[0].Status = "deferred"
		}, wantErr: "invalid required status"},
		{name: "skip cannot be relabeled as pass", edit: func(i *index) {
			s := i.Sources[gpu]
			s.Status = "skip"
			i.Sources[gpu] = s
		}, wantErr: `source recorded "skip"`},
		{name: "CUDA device mismatch", edit: func(i *index) {
			i.Sources[gpu].Pins["gpu_device"] = "NVIDIA RTX 4070"
		}, wantErr: "pin mismatch for gpu_device"},
		{name: "CUDA offline cannot serve AMD", edit: func(i *index) {
			i.Sources["R10.gpu-offline"].Pins["gpu_device"] = "NVIDIA RTX 4070"
		}, wantErr: "pin mismatch for gpu_device"},
		{name: "fixture selection criteria mismatch", edit: func(i *index) {
			i.Sources["R8.confirmation"].Pins["criteria"] = "criteria-v3"
		}, wantErr: "pin mismatch for criteria"},
		{name: "GPU execution used legacy criteria", edit: func(i *index) {
			i.Sources[gpu].Pins["criteria"] = "criteria-v4"
		}, wantErr: "pin mismatch for criteria"},
		{name: "GPU offline observer used a different WebGPU build", edit: func(i *index) {
			i.Sources["R10.gpu-offline"].Pins["gpu_backend"] = "old-backend"
		}, wantErr: "pin mismatch for gpu_backend"},
		{name: "old GPU performance ceiling", edit: func(i *index) {
			s := i.Sources["R9.gpu-performance"]
			s.GPULimits.SampledVRAMBytes = 10 << 30
			i.Sources["R9.gpu-performance"] = s
		}, wantErr: "gpu_limits differ"},
		{name: "GPU fixture mismatch", edit: func(i *index) {
			delete(i.Sources[gpu].Pins, "fixture/example")
		}, wantErr: "pin mismatch for fixture/example"},
		{name: "GPU replacement mismatch", edit: func(i *index) {
			i.Sources[gpu].Pins["goinfer"] = "old-module"
		}, wantErr: "pin mismatch for goinfer"},
		{name: "wrong model pin", edit: func(i *index) {
			i.Sources[cpu].Pins["cpu_model_sha256"] = "wrong-model"
		}, wantErr: "pin mismatch for cpu_model_sha256"},
		{name: "missing W3 CPU fixture pin", edit: func(i *index) {
			delete(i.Sources[cpu].Pins, "w3_cpu_fixture_sha256")
		}, wantErr: "pin mismatch for w3_cpu_fixture_sha256"},
		{name: "W3 CPU regression cannot prove offline tracing", edit: func(i *index) {
			i.Sources["R10.cpu-offline-real"] = i.Sources[cpu]
		}, wantErr: "source does not cover this requirement"},
		{name: "CPU offline requires both CLI and Core observations", omitCheck: "internal/localize/TestOfflineCoreMatrix"},
		{name: "segmented Core tests cannot prove pipeline cancellation", omitCheck: "TestPipelinePrecommitSegmented"},
		{name: "parser tests cannot prove active fuzzing", omitCheck: "internal/adapter/w3strings/FuzzParse (active fuzzing)"},
		{name: "CI observers cannot prove model-free CLI observation", omitCheck: "TestOfflineCLIMatrix/model-free"},
		{name: "pull unit tests cannot prove CLI pull failure", omitCheck: "TestPullCLIFailure"},
		{name: "CLI pull test cannot prove pull cleanup", omitCheck: "TestPullLeftovers"},
		{name: "filesystem CI cannot prove diagnostics checks", omitCheck: "TestPipelineDiagnostics"},
		{name: "different executed revision", edit: func(i *index) {
			s := i.Sources[gpu]
			s.Revision = "historical"
			i.Sources[gpu] = s
		}, wantErr: "got gpu at historical"},
		{name: "CPU evidence cannot serve GPU", edit: func(i *index) {
			s := i.Sources[cpu]
			s.Covers = []string{gpu}
			i.Sources[gpu] = s
		}, wantErr: "got cpu"},
		{name: "missing source", edit: func(i *index) {
			delete(i.Sources, gpu)
		}, wantErr: "unknown source"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := newIndex()
			if tc.edit != nil {
				tc.edit(&record)
			}
			wantErr := tc.wantErr
			if tc.omitCheck != "" {
				for i := range record.Requirements {
					row := &record.Requirements[i]
					row.Sources = slices.DeleteFunc(row.Sources, func(ref string) bool { return ref == tc.omitCheck })
				}
				wantErr = "missing observed check " + tc.omitCheck
			}
			result, err := evaluate(".", record, pins)
			if wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), wantErr) {
					t.Fatalf("error = %v, want %q", err, wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.blocker != "" {
				if result.Status != "incomplete" || !slices.Contains(result.Blockers, tc.blocker) {
					t.Fatalf("decision = %+v, want blocker %q", result, tc.blocker)
				}
			} else if result.Status != "pass" || len(result.Blockers) != 0 {
				t.Fatalf("decision = %+v, want pass", result)
			}
		})
	}
}

func TestEvaluateRequiredNonPassStatuses(t *testing.T) {
	for _, status := range []string{"fail", "not_run", "skip", "not_reached", "unavailable"} {
		t.Run(status, func(t *testing.T) {
			record := index{Requirements: []observation{{ID: "R1.bindings", Status: status, Notes: "Observed."}}}
			result, err := evaluate(".", record, nil)
			if err != nil {
				t.Fatal(err)
			}
			want := "R1.bindings: " + status + " — Observed."
			if result.Status != "incomplete" || !slices.Contains(result.Blockers, want) {
				t.Fatalf("decision = %+v, want blocker %q", result, want)
			}
		})
	}
}
