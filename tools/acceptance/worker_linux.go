//go:build linux

package acceptance

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"runtime/debug"
	"time"

	"github.com/sh4869221b/yakuori/internal/cli"
	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/localize"
	"github.com/sh4869221b/yakuori/internal/models"
	"github.com/sh4869221b/yakuori/internal/prompt"
)

// WorkerRequest describes one production translation; it is also the direct
// child-process interface for a performance supervisor.
type WorkerRequest struct {
	Glossary                           string `json:",omitempty"`
	GlossarySHA256                     string `json:",omitempty"`
	RunID, FixtureID, Mode             string
	Source, Output, SourceLanguage     string
	SourceSHA256, ModelID, ModelSHA256 string
	Backend, Game, Artifact            string
	GPUPCI                             string `json:",omitempty"`
	TMData                             string
	ModelPaths                         config.Paths
}

const (
	goinferModule = "github.com/townsendmerino/goinfer"
	goinferFork   = "github.com/sh4869221b/goinfer"
	webGPUModule  = goinferModule + "/backend/webgpu"
	aikitModule   = "github.com/townsendmerino/aikit/v2"
	puregoModule  = "github.com/ebitengine/purego"
	cudaModule    = "github.com/eitamring/gocudrv"
)

type BuildInfo struct {
	Revision         string            `json:"revision"`
	Modified         string            `json:"modified"`
	GoVersion        string            `json:"go_version"`
	Modules          map[string]string `json:"modules"`
	WebGPUModulePath string            `json:"webgpu_module_path,omitempty"`
}

func CurrentBuild() BuildInfo {
	out := BuildInfo{Modules: make(map[string]string)}
	if info, ok := debug.ReadBuildInfo(); ok {
		out.GoVersion = info.GoVersion
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				out.Revision = s.Value
			case "vcs.modified":
				out.Modified = s.Value
			}
		}
		for _, dep := range info.Deps {
			if dep.Path == webGPUModule {
				out.WebGPUModulePath = dep.Path
				if dep.Replace != nil {
					out.WebGPUModulePath = dep.Replace.Path
				}
			}
			if dep.Replace != nil {
				out.Modules[dep.Path] = dep.Replace.Version
				switch dep.Path {
				case aikitModule, puregoModule, cudaModule:
					out.Modules[dep.Path] = dep.Replace.Path + "@" + dep.Replace.Version
				}
			} else {
				out.Modules[dep.Path] = dep.Version
			}
		}
	}
	return out
}

func (b BuildInfo) matches(worker BuildInfo) bool {
	return b.Revision != "" && b.Modified != "" &&
		b.Revision == worker.Revision && b.Modified == worker.Modified &&
		b.GoVersion == worker.GoVersion && b.WebGPUModulePath == worker.WebGPUModulePath &&
		maps.Equal(b.Modules, worker.Modules)
}

type WorkerResult struct {
	RunID        string                         `json:"run_id"`
	FixtureID    string                         `json:"fixture_id"`
	Mode         string                         `json:"mode"`
	Build        BuildInfo                      `json:"build"`
	Details      cli.AcceptanceDetails          `json:"details"`
	Observation  localize.AcceptanceObservation `json:"observation"`
	Result       localize.Result                `json:"result"`
	FailurePhase string                         `json:"failure_phase,omitempty"`
	LoadSeconds  *float64                       `json:"load_seconds"`
	LoadStatus   string                         `json:"load_status"`
	AMDActivity  *AMDActivity                   `json:"amd_generation_activity,omitempty"`
}

type EngineOpener func(context.Context, string) (string, inference.Engine, error)

func decodeDigest(s string) ([32]byte, error) {
	var digest [32]byte
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != len(digest) || hex.EncodeToString(raw) != s {
		return digest, errors.New("invalid SHA-256")
	}
	copy(digest[:], raw)
	return digest, nil
}

// RunWorker accepts an opener only so tests can exercise the identical process
// protocol with a controlled Engine. The command always supplies OpenSelected.
func RunWorker(ctx context.Context, req WorkerRequest, open EngineOpener) (result WorkerResult, err error) {
	result = WorkerResult{RunID: req.RunID, FixtureID: req.FixtureID, Mode: req.Mode, Build: CurrentBuild(), LoadStatus: "not_run"}
	defer func() {
		if err != nil {
			result.FailurePhase = "worker"
			var failure *localize.Error
			if errors.As(err, &failure) {
				result.FailurePhase = failure.Phase
			}
		}
	}()
	if req.RunID == "" || req.FixtureID == "" || (req.Mode != "fresh" && req.Mode != "reuse") || req.Source == "" || req.Output == "" || req.TMData == "" || req.ModelID == "" || req.Game == "" || req.Artifact == "" || (req.Backend != "cuda" && req.Backend != "webgpu") || (req.Backend == "webgpu" && !pciAddress.MatchString(req.GPUPCI)) || open == nil {
		return result, errors.New("invalid worker request")
	}
	source, err := decodeDigest(req.SourceSHA256)
	if err != nil {
		return result, err
	}
	model, err := decodeDigest(req.ModelSHA256)
	if err != nil {
		return result, err
	}
	result.Observation.SourceSHA256 = source
	if (req.Glossary == "") != (req.GlossarySHA256 == "") {
		return result, errors.New("worker requires glossary and pin together")
	}
	result.Details.ExpectedGlossarySHA256 = req.GlossarySHA256
	result.Details.ExpectedModelID, result.Details.ExpectedModelSHA256 = req.ModelID, model
	paths := req.ModelPaths
	paths.Data = req.TMData
	args := []string{"--format", "w3strings", "--source-language", req.SourceLanguage, "--target-language", "ja", "--game", req.Game, "--artifact", req.Artifact, "--backend", req.Backend, "--output", req.Output}
	if req.Glossary != "" {
		args = append(args, "--glossary", req.Glossary)
	}
	args = append(args, req.Source)
	timedOpen := func(ctx context.Context, backend string) (string, inference.Engine, error) {
		started := time.Now()
		id, engine, openErr := open(ctx, backend)
		elapsed := time.Since(started).Seconds()
		result.LoadSeconds = &elapsed
		result.LoadStatus = "complete"
		if openErr != nil {
			result.LoadStatus = "failed"
		} else if backend == "webgpu" {
			factory, ok := engine.(interface {
				NewRequest(context.Context, prompt.Input, inference.GenerationPolicy) (inference.GenerationRequest, error)
			})
			if !ok {
				// Keep the original engine so the CLI can report the missing request factory.
				return id, engine, nil
			}
			result.AMDActivity = &AMDActivity{}
			engine = &amdObservedEngine{Engine: engine, newRequest: factory.NewRequest, pci: req.GPUPCI, activity: result.AMDActivity}
		}
		return id, engine, openErr
	}
	result.Result, err = cli.RunW3Acceptance(ctx, args, paths, timedOpen, &result.Observation, &result.Details)
	return result, err
}

type AMDActivity struct {
	Observed int `json:"observed"`
	Advanced int `json:"advanced"`
}

type amdObservedEngine struct {
	inference.Engine
	newRequest func(context.Context, prompt.Input, inference.GenerationPolicy) (inference.GenerationRequest, error)
	pci        string
	activity   *AMDActivity
}

func (e *amdObservedEngine) NewRequest(ctx context.Context, input prompt.Input, policy inference.GenerationPolicy) (inference.GenerationRequest, error) {
	return e.newRequest(ctx, input, policy)
}

func (e *amdObservedEngine) Generate(ctx context.Context, req inference.GenerationRequest) (inference.GenerationResult, error) {
	before, _ := readAMDProcess(os.Getpid(), e.pci)
	result, err := e.Engine.Generate(ctx, req)
	if err == nil {
		after, _ := readAMDProcess(os.Getpid(), e.pci)
		if observed, advanced := amdEngineActivity(before, after); observed {
			e.activity.Observed++
			if advanced {
				e.activity.Advanced++
			}
		}
	}
	return result, err
}

func OpenRegistered(paths config.Paths) EngineOpener { return models.New(paths).OpenSelected }

func (r WorkerResult) CheckRequest(req WorkerRequest) error {
	if r.RunID != req.RunID || r.FixtureID != req.FixtureID || r.Mode != req.Mode || r.Details.GlossarySHA256 != req.GlossarySHA256 {
		return fmt.Errorf("worker result does not match request")
	}
	return nil
}
