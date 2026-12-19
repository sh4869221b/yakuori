//go:build linux

package batch

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/sh4869221b/yakuori/internal/adapter/genericjson"
	"github.com/sh4869221b/yakuori/internal/artifact"
	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/tm"
	"github.com/sh4869221b/yakuori/internal/unit"
	"github.com/sh4869221b/yakuori/internal/validate"
	"golang.org/x/sys/unix"
)

const inputName = "input.json"
const outputName = "output.json"

func readFile(path string, limit int, private bool) ([]byte, error) {
	f, err := openPrivate(unix.AT_FDCWD, path, unix.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > int64(limit) || private && !privateFile(f, false) {
		return nil, ErrChanged
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(data) > limit {
		return nil, ErrChanged
	}
	return data, nil
}

func (w *work) adapter(limits config.Limits) (*genericjson.Adapter, error) {
	p := w.plan
	return genericjson.New(genericjson.Metadata{SourceLanguage: p.SourceLanguage, TargetLanguage: p.TargetLanguage, GameNamespace: p.Scope.Game, ArtifactNamespace: p.Scope.Artifact}, limits)
}

// Digests alone do not authorize a completed batch. Require the planned bytes,
// preserved metadata, exact keys, current TM text and original validations.
func (w *work) inspect(ctx context.Context, e event) ([]artifact.ObservedUnit, string, error) {
	part := w.plan.Batches[e.Number-1]
	dir := w.log.attempt(e)
	f, err := openPrivate(unix.AT_FDCWD, dir, unix.O_DIRECTORY|unix.O_RDONLY, 0)
	if err != nil {
		return nil, "", ErrChanged
	}
	defer f.Close()
	if !privateFile(f, true) {
		return nil, "", ErrChanged
	}
	limits := config.DefaultLimits()
	src, err := readFile(filepath.Join(dir, inputName), limits.ArtifactBytes, true)
	if err != nil || !bytes.Equal(src, part.Input()) {
		return nil, "", ErrChanged
	}
	raw, err := readFile(filepath.Join(dir, outputName), limits.ArtifactBytes, true)
	if err != nil || part.CheckOutput(raw) != nil {
		return nil, "", ErrChanged
	}
	sha := digest(raw)
	if e.Output != "" && sha != e.Output {
		return nil, "", ErrChanged
	}
	a, err := w.adapter(limits)
	if err != nil {
		return nil, "", err
	}
	session, err := a.Import(src, w.Profile)
	if err != nil {
		return nil, "", err
	}
	seen, err := a.Observe(bytes.NewReader(raw))
	if err != nil || len(seen.Units) != session.UnitCount() {
		return nil, "", ErrChanged
	}
	r, err := w.Store.BeginRun(session, w.Profile, w.scope())
	if err != nil {
		return nil, "", err
	}
	for i, u := range session.Units() {
		row := seen.Units[i]
		if row.ID != u.ID() || row.TargetLanguage != u.TargetLanguage() {
			return nil, "", ErrChanged
		}
		candidate, ok, err := r.Lookup(ctx, u.ID())
		if err != nil || !ok || candidate != row.Text {
			return nil, "", ErrChanged
		}
		if _, err = w.validation.Validate(session, u.ID(), candidate); err != nil {
			return nil, "", ErrChanged
		}
	}
	return seen.Units, sha, nil
}

func (w *work) scope() tm.Scope {
	return tm.Scope{GameNamespace: w.plan.Scope.Game, ArtifactNamespace: w.plan.Scope.Artifact}
}

// An assembly is bounded by the sum of all private artifact limits. This
// adapter never enters the inference pipeline or creates another TM scope.
type assembly struct {
	raw      []byte
	adapter  *genericjson.Adapter
	manifest artifact.Manifest
	expected artifact.ExpectedTranslations
	units    []unit.TranslationUnit
}

func (w *work) checkParts(ctx context.Context, original []byte) (*assembly, error) {
	if err := w.log.check(); err != nil {
		return nil, err
	}
	var rows []artifact.ObservedUnit
	for _, e := range w.log.complete {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		seen, _, err := w.inspect(ctx, e)
		if err != nil {
			return nil, err
		}
		rows = append(rows, seen...)
	}
	if len(w.log.complete) != w.log.total {
		return nil, nil
	}
	limits := config.DefaultLimits()
	limits.ArtifactBytes = max(genericjson.PlanBytes, limits.ArtifactBytes*w.log.total)
	limits.Units, limits.TotalTextBytes = genericjson.PlanUnits, genericjson.PlanBytes
	a, err := w.adapter(limits)
	if err != nil {
		return nil, err
	}
	session, err := a.Import(original, w.Profile)
	if err != nil || len(rows) != session.UnitCount() {
		return nil, ErrChanged
	}
	units := session.Units()
	accepted := make([]validate.AcceptedTranslation, len(units))
	for i, u := range units {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if rows[i].ID != u.ID() || rows[i].TargetLanguage != u.TargetLanguage() {
			return nil, ErrChanged
		}
		// An accepted value cannot be copied from another import.
		accepted[i], err = w.validation.Validate(session, u.ID(), rows[i].Text)
		if err != nil {
			return nil, ErrChanged
		}
	}
	expected, err := artifact.PrepareExport(session, w.Profile, accepted)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	manifest, err := a.Export(&b, session, w.Profile, accepted)
	if err != nil || manifest.CheckInput(session) != nil {
		return nil, ErrChanged
	}
	if b.Len() > w.log.total*config.DefaultLimits().ArtifactBytes {
		return nil, ErrChanged
	}
	if w.log.final.Output != "" && w.log.final.Output != digest(b.Bytes()) {
		return nil, ErrChanged
	}
	return &assembly{b.Bytes(), a, manifest, expected, units}, nil
}

func (a *assembly) check(r io.Reader) error {
	data, err := io.ReadAll(io.LimitReader(r, int64(len(a.raw)+1)))
	if err != nil || !bytes.Equal(a.raw, data) {
		return ErrChanged
	}
	final, err := a.adapter.Observe(bytes.NewReader(data))
	if err != nil || len(final.Units) != len(a.units) {
		return ErrChanged
	}
	for i, u := range final.Units {
		if u.ID != a.units[i].ID() {
			return ErrChanged
		}
	}
	return artifact.CompareFinal(a.manifest, a.expected, final)
}

func (w *work) verifyTarget(a *assembly) error {
	if w.log.final.State != published {
		if _, err := os.Lstat(w.Output); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil || w.log.final.State != ready {
			return ErrChanged
		}
	}
	if a == nil {
		return ErrManifest
	}
	raw, err := readFile(w.Output, len(a.raw), false)
	if err != nil {
		return ErrChanged
	}
	if err := a.check(bytes.NewReader(raw)); err != nil {
		return err
	}
	// A process can die between rename and the journal append. Even an
	// exact byte match is not proof of ownership. Leave both files alone.
	if w.log.final.State == ready {
		return ErrUnconfirmed
	}
	return nil
}
