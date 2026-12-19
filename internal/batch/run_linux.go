//go:build linux

package batch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/sh4869221b/yakuori/internal/adapter/genericjson"
	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/localize"
	"github.com/sh4869221b/yakuori/internal/publication"
	"github.com/sh4869221b/yakuori/internal/tm"
	"github.com/sh4869221b/yakuori/internal/validate"
	"golang.org/x/sys/unix"
)

// Options uses a single, already selected local model and canonical profile.
// The caller owns the engine and store. Rebuild the plan from the locked source.
type Options struct {
	Mode, Source, Output, Directory string
	Retry                           int
	Model, Backend                  string
	ModelSHA256                     [32]byte
	Profile                         validate.Profile
	Core                            localize.Core
	Store                           *tm.Store
	Progress                        func(completed, total int)
}

type Result struct {
	Completed, Total, Retry int
	State                   string
	TMCommitted             bool
	Publication             publication.Result
}

type work struct {
	Options
	plan       *genericjson.BatchPlan
	log        *journal
	validation validate.UnitValidation
}

func (o Options) Execute(ctx context.Context, originalSHA256 string, reserve int) (result Result, err error) {
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if !validDigest(originalSHA256) || o.Store == nil || o.Model == "" || o.Backend == "" ||
		o.ModelSHA256 == ([32]byte{}) || o.Profile.Digest() == ([32]byte{}) || o.Retry < 0 ||
		(o.Mode != "run" && o.Mode != "resume" && o.Mode != "verify") || (o.Retry > 0 && o.Mode != "resume") {
		return result, ErrManifest
	}
	validation, err := o.Profile.WithAdditionalTerms(nil)
	if err != nil {
		return result, err
	}
	dir, err := filepath.Abs(o.Directory)
	if err != nil {
		return result, ErrWork
	}
	destination, err := filepath.Abs(o.Output)
	if err != nil || dir == destination || strings.HasPrefix(destination, dir+"/") {
		return result, ErrWork
	}
	limits := config.DefaultLimits()
	limits.ArtifactBytes = genericjson.PlanBytes
	var original []byte
	var target *publication.Run
	if o.Mode == "verify" {
		original, err = readFile(o.Source, limits.ArtifactBytes, false)
		if err != nil {
			return result, err
		}
	} else {
		target, err = publication.ReserveCreate(ctx, o.Source, o.Output, limits)
		if err != nil {
			return result, err
		}
		defer func() { err = errors.Join(err, target.Close()) }()
		original = target.SourceSnapshot()
	}
	if digest(original) != originalSHA256 {
		return result, ErrChanged
	}
	// Accept no caller-supplied split, IDs or offsets. Planning also checked
	// the envelope before opening a model in the CLI.
	plan, err := genericjson.PlanBatches(ctx, original, reserve)
	if err != nil {
		return result, err
	}
	w := work{Options: o, plan: plan, validation: validation}
	result.Total = len(plan.Batches)
	h := header{Schema: "yakuori.batch-run/v1", Plan: plan, Backend: o.Backend, Model: o.Model,
		ModelSHA256: fmt.Sprintf("%x", o.ModelSHA256), Profile: fmt.Sprintf("%x", o.Profile.Digest()), Destination: digest([]byte(destination))}
	w.log, err = openJournal(o.Directory, h, o.Mode == "run", o.Mode == "verify")
	if err != nil {
		return result, err
	}
	defer func() {
		result.Completed = len(w.log.complete)
		if w.log.current.Number != 0 {
			result.Retry = w.log.current.Number
			result.State = w.log.current.State
			if result.State == running {
				result.State = "interrupted"
			}
			result.TMCommitted = w.log.current.Committed
		} else if w.log.final.State != "" {
			result.State = w.log.final.State
		} else {
			result.State = "pending"
		}
		err = errors.Join(err, w.log.close())
	}()
	a, err := w.checkParts(ctx, original)
	if err != nil {
		return result, err
	}
	if o.Mode == "verify" {
		return result, w.verifyTarget(a)
	}
	if w.log.final.State == published {
		return result, ErrChanged
	}
	if o.Retry != w.log.current.Number {
		return result, ErrRetry
	}
	if a == nil {
		for len(w.log.complete) < w.log.total {
			if err = ctx.Err(); err != nil {
				return result, err
			}
			if err = w.translate(ctx); err != nil {
				return result, err
			}
			if o.Progress != nil {
				o.Progress(len(w.log.complete), w.log.total)
			}
		}
		// Re-read earlier successes after later batches, even in the first process.
		a, err = w.checkParts(ctx, original)
		if err != nil {
			return result, err
		}
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	if w.log.final.State == "" {
		if err = w.log.append(event{State: ready, Output: digest(a.raw)}); err != nil {
			return result, err
		}
	}
	if err = target.Stage(ctx, func(out io.Writer) error {
		_, err := io.Copy(out, bytes.NewReader(a.raw))
		return err
	}, a.check); err != nil {
		return result, err
	}
	if err = w.log.check(); err != nil {
		return result, err
	}
	result.Publication, err = target.Publish(ctx)
	if result.Publication.State == publication.Published {
		err = errors.Join(err, w.log.append(event{State: published, Output: w.log.final.Output}))
	}
	return result, err
}

func (w *work) translate(ctx context.Context) error {
	part := w.plan.Batches[len(w.log.complete)]
	e := event{State: running, Number: part.Number, Attempt: w.log.current.Attempt + 1}
	if err := w.log.append(e); err != nil {
		return err
	}
	res, err := w.attempt(ctx, part, e)
	e.Committed = res.TMCommitted
	if err == nil {
		_, e.Output, err = w.inspect(ctx, e)
	}
	if err == nil {
		e.State = done
	} else {
		e.State = failed
		if ctx.Err() != nil {
			e.State = canceled
		}
	}
	return errors.Join(err, w.log.append(e))
}

func (w *work) attempt(ctx context.Context, part genericjson.Batch, e event) (localize.Result, error) {
	dir := w.log.attempt(e)
	if err := unix.Mkdirat(int(w.log.dir.Fd()), filepath.Base(dir), 0700); err != nil {
		return localize.Result{}, ErrWork
	}
	if err := w.log.dir.Sync(); err != nil {
		return localize.Result{}, err
	}
	source := filepath.Join(dir, inputName)
	input := part.Input()
	f, err := openPrivate(unix.AT_FDCWD, source, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0600)
	if err != nil {
		return localize.Result{}, err
	}
	_, err = f.Write(input)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return localize.Result{}, err
	}
	a, err := w.adapter(config.DefaultLimits())
	if err != nil {
		return localize.Result{}, err
	}
	core := w.Core.WithAcceptanceObservation(&localize.AcceptanceObservation{SourceSHA256: sha256.Sum256(input)})
	return core.FileWithTM(ctx, publication.Options{Mode: publication.Create, Source: source, Output: filepath.Join(dir, outputName)}, a, w.Profile, w.Store, w.scope())
}
