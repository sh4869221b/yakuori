// Package localize connects generation to shared translation validation.
package localize

import (
	"context"
	"errors"
	"fmt"

	"github.com/sh4869221b/yakuori/internal/artifact"
	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/contextresolve"
	"github.com/sh4869221b/yakuori/internal/dictionary"
	"github.com/sh4869221b/yakuori/internal/glossary"
	"github.com/sh4869221b/yakuori/internal/identity"
	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/protect"
	"github.com/sh4869221b/yakuori/internal/segment"
	"github.com/sh4869221b/yakuori/internal/unit"
	"github.com/sh4869221b/yakuori/internal/validate"
)

type Finish string

const (
	Stop          Finish = "stop"
	MaxTokens     Finish = "max_tokens"
	ContextLimit  Finish = "context_limit"
	Timeout       Finish = "timeout"
	Canceled      Finish = "canceled"
	DecodeError   Finish = "decode_error"
	InvalidOutput Finish = "invalid_output"
)

var ErrIncompleteGeneration = errors.New("generation did not finish with stop")

type Generation struct {
	Text   string
	Finish Finish
}

type Engine interface {
	Generate(context.Context, unit.UnitID, string) (Generation, error)
}

// Error identifies the failed phase without including source or backend text.
type Error struct {
	Phase  string
	UnitID unit.UnitID
	Err    error
}

func (e *Error) Error() string {
	if e.UnitID == (unit.UnitID{}) {
		return fmt.Sprintf("localize %s failed", e.Phase)
	}
	return fmt.Sprintf("localize %s failed for unit %s", e.Phase, e.UnitID.StableID())
}

func (e *Error) Unwrap() error { return e.Err }

type Core struct {
	limits      config.Limits
	engine      Engine
	inference   *InferenceEngine
	segmented   *segmentedGenerator
	observation *AcceptanceObservation
}

// WithAcceptanceObservation enables the bounded, per-run evidence used by the
// explicit acceptance runner. Ordinary product execution does not use it.
func (c Core) WithAcceptanceObservation(observation *AcceptanceObservation) Core {
	c.observation = observation
	if c.inference != nil {
		engine := *c.inference
		engine.observation = observation
		c.inference = &engine
	}
	return c
}

func NewCore(engine Engine) Core {
	return newCore(engine, config.DefaultLimits())
}

func NewCoreWithLimits(engine Engine, limits config.Limits) (Core, error) {
	if err := limits.Check(); err != nil {
		return Core{}, err
	}
	return newCore(engine, limits), nil
}

func newCore(engine Engine, limits config.Limits) Core {
	core := Core{engine: engine, limits: limits}
	switch e := engine.(type) {
	case InferenceEngine:
		e.limits = limits
		core.inference = &e
	case *InferenceEngine:
		copy := *e
		copy.limits = limits
		core.inference = &copy
	}
	return core
}

// Generate returns no usable subset when any unit fails.
func (c Core) Generate(ctx context.Context, session unit.Session, profile validate.Profile) ([]validate.AcceptedTranslation, error) {
	return c.generate(ctx, session, profile, nil)
}

// GenerateWithResolvedContext evaluates an already resolved selection for each
// unit. It returns the complete validated texts for evaluation only.
func (c Core) GenerateWithResolvedContext(ctx context.Context, session unit.Session, profile validate.Profile, resolved map[unit.UnitID]contextresolve.ResolvedContext) (map[unit.UnitID]string, error) {
	accepted, err := c.WithAcceptanceObservation(nil).generateWithContext(ctx, session, profile, nil, resolved)
	if err != nil {
		return nil, err
	}
	translations := make(map[unit.UnitID]string, len(accepted))
	for _, translation := range accepted {
		translations[translation.UnitID()] = translation.Text()
	}
	return translations, nil
}

func (c Core) generate(ctx context.Context, session unit.Session, profile validate.Profile, memory *tmExecution) ([]validate.AcceptedTranslation, error) {
	return c.generateWithContext(ctx, session, profile, memory, nil)
}

func (c Core) generateWithContext(ctx context.Context, session unit.Session, profile validate.Profile, memory *tmExecution, resolved map[unit.UnitID]contextresolve.ResolvedContext) ([]validate.AcceptedTranslation, error) {
	ctx, cancel := context.WithTimeout(ctx, c.limits.GenerationTimeout)
	defer cancel()
	if err := session.Check(); err != nil {
		return nil, &Error{Phase: "input", Err: err}
	}
	if profile.Digest() == ([32]byte{}) {
		return nil, &Error{Phase: "input", Err: validate.ErrInvalidProfile}
	}
	baseValidation, err := profile.WithAdditionalTerms(nil)
	if err != nil {
		return nil, &Error{Phase: "input", Err: err}
	}
	expectedSegmentation := validate.SegmentationInput{}
	if c.segmented != nil {
		expectedSegmentation = segment.ProfileInput()
	}
	if profile.Segmentation() != expectedSegmentation {
		return nil, &Error{Phase: "input", Err: validate.ErrInvalidProfile}
	}
	units, err := c.inputUnits(session)
	if err != nil {
		return nil, &Error{Phase: "input", Err: err}
	}
	hasContext := false
	var dictionarySelections map[unit.UnitID]dictionary.Selection
	if memory != nil && (memory.contextPack.Pack != nil || memory.contextPack.Dictionary != nil) {
		resolved, dictionarySelections, err = memory.resolveInputs(ctx, session, units)
		if err != nil {
			return nil, err
		}
		hasContext = len(resolved) != 0
	}
	canonical := profile.CanonicalIdentity()
	if memory == nil {
		for id, selection := range resolved {
			if _, err := session.Unit(id); err != nil {
				return nil, &Error{Phase: "input", UnitID: id, Err: err}
			}
			hasContext = hasContext || !selection.Empty()
		}
	}
	if hasContext && (canonical == (identity.ProfileIdentity{}) || c.segmented == nil && c.inference == nil) {
		return nil, &Error{Phase: "input", Err: ErrInferenceProfile}
	}
	var info inference.ModelInfo
	if canonical != (identity.ProfileIdentity{}) {
		segmentation := identity.SegmentationInput{Mode: "none"}
		if c.segmented != nil {
			segmentation = identity.SegmentationInput{Mode: "enabled", Schema: segment.Schema, BoundaryFixtures: segment.BoundaryFixtures, UnitTextBytes: c.limits.UnitTextBytes, Segments: c.limits.Segments}
		}
		if !canonical.MatchesEntry(segmentation, identity.SchemaInput{Schema: protect.Schema, FixtureSet: ProtectionFixtures}, identity.SchemaInput{Schema: validate.Schema, FixtureSet: ValidationFixtures}) {
			return nil, &Error{Phase: "input", Err: ErrInferenceProfile}
		}
		var engine inference.Engine
		if c.segmented != nil {
			engine = c.segmented.engine
		} else if c.inference != nil {
			engine = c.inference.engine
		}
		if hasContext && engine == nil {
			return nil, &Error{Phase: "input", Err: ErrInferenceProfile}
		}
		if engine != nil {
			var err error
			info, err = engine.Info(ctx)
			if err != nil {
				return nil, &Error{Phase: "input", Err: err}
			}
			effective, err := EffectiveModelProfile(info, c.limits, c.segmented != nil)
			if err != nil {
				return nil, &Error{Phase: "input", Err: err}
			}
			if matches, err := canonical.MatchesModel(effective); err != nil || !matches {
				return nil, &Error{Phase: "input", Err: errors.Join(ErrInferenceProfile, err)}
			}
			if _, ok := inference.ResolvedContextPrompt(info); hasContext && !ok {
				return nil, &Error{Phase: "input", Err: ErrInferenceProfile}
			}
		}
	}
	// Finish every unit's protection and plan before any generation starts.
	preparedUnits := make([]protect.Prepared, 0, len(units))
	plans := make([]segment.Plan, 0, len(units))
	inferencePlans := make([]inferencePlan, len(units))
	unitValidations := make(map[unit.UnitID]validate.UnitValidation)
	segments := 0
	for _, u := range units {
		id := u.ID()
		if err := ctx.Err(); err != nil {
			return nil, &Error{Phase: "plan", UnitID: id, Err: err}
		}
		validation := baseValidation
		selected, hasDictionary := dictionarySelections[id]
		if hasDictionary {
			if len(selected.Terms) != 0 {
				validation, err = profile.WithAdditionalTerms(selected.Terms)
				if err != nil {
					return nil, &Error{Phase: "protect", UnitID: id, Err: err}
				}
				unitValidations[id] = validation
			}
			memory.recordDictionary(id, selected.Target, validation.AdditionalTerms())
		}
		if !resolved[id].Empty() {
			validation = validation.WithResolvedContext()
			unitValidations[id] = validation
		}
		termsDefinition := validation.Glossary()
		prepared, err := protect.PrepareWithGlossary(session, id, termsDefinition)
		if err != nil {
			return nil, &Error{Phase: "protect", UnitID: id, Err: err}
		}
		matches, err := termsDefinition.Match(string(u.Source()))
		if err != nil {
			return nil, &Error{Phase: "protect", UnitID: id, Err: err}
		}
		var entries []glossary.Entry
		for _, match := range matches {
			if match.Entry.Mode != glossary.Protect {
				entries = append(entries, match.Entry)
			}
		}
		terms, err := glossary.New(glossary.Schema, entries)
		if err != nil {
			return nil, &Error{Phase: "plan", UnitID: id, Err: err}
		}
		input := RequestInput{Text: prepared.Text(), Terms: terms, ResolvedContext: resolved[id]}
		var plan segment.Plan
		if c.segmented != nil {
			limits := c.limits
			limits.Segments -= segments
			if limits.Segments <= 0 {
				return nil, &Error{Phase: "plan", UnitID: id, Err: c.limits.CheckSegments(segments + 1)}
			}
			plan, err = c.segmented.planWithInput(ctx, id, prepared, limits, input)
			if err != nil {
				return nil, &Error{Phase: "plan", UnitID: id, Err: err}
			}
			segments += len(plan.Segments())
			if canonical != (identity.ProfileIdentity{}) {
				for _, piece := range plan.Segments() {
					if piece.GenerationRequired() {
						if err := c.checkRequestProfile(profile, info, piece.Request()); err != nil {
							return nil, &Error{Phase: "plan", UnitID: id, Err: err}
						}
						memory.recordContextRequest(id, piece.Request())
					}
				}
			}
		} else {
			segments++
			if err := c.limits.CheckSegments(segments); err != nil {
				return nil, &Error{Phase: "plan", UnitID: id, Err: err}
			}
			if c.inference != nil && prepared.GenerationRequired() {
				planner := *c.inference
				if canonical != (identity.ProfileIdentity{}) {
					planner.limits.ContextTokens = min(planner.limits.ContextTokens, info.ContextTokens)
				}
				inferencePlans[len(preparedUnits)], err = planner.planWithTerms(ctx, id, input)
				if err != nil {
					return nil, &Error{Phase: "plan", UnitID: id, Err: err}
				}
				if canonical != (identity.ProfileIdentity{}) {
					request := inferencePlans[len(preparedUnits)].request
					if err := c.checkRequestProfile(profile, info, request); err != nil {
						return nil, &Error{Phase: "plan", UnitID: id, Err: err}
					}
					memory.recordContextRequest(id, request)
				}
			}
			if c.inference == nil && prepared.GenerationRequired() && !terms.Empty() {
				return nil, &Error{Phase: "plan", UnitID: id, Err: ErrInferenceProfile}
			}
		}
		preparedUnits = append(preparedUnits, prepared)
		plans = append(plans, plan)
	}
	if memory != nil && (memory.template != nil || memory.contextPack.Reviewed != nil) {
		draft, err := memory.reviewBindings(session, profile, units, preparedUnits)
		if err != nil {
			return nil, &Error{Phase: "review", Err: err}
		}
		if memory.template != nil {
			*memory.template = draft
			return nil, ctx.Err()
		}
		if err = memory.applyReview(draft, units, dictionarySelections); err != nil {
			return nil, &Error{Phase: "review", Err: err}
		}
	}
	if memory != nil {
		memory.observation = c.observation
		if err := memory.begin(session, profile); err != nil {
			return nil, &Error{Phase: "tm_begin", Err: err}
		}
	}
	accepted := make([]validate.AcceptedTranslation, 0, len(units))
	for i, u := range units {
		id, prepared := u.ID(), preparedUnits[i]
		if err := ctx.Err(); err != nil {
			return nil, &Error{Phase: "generate", UnitID: id, Err: err}
		}
		validation, found := unitValidations[id]
		if !found {
			validation = baseValidation
		}
		suppliedTarget, kind := dictionarySelections[id].Target, "dictionary"
		if memory != nil && memory.contextPack.Reviewed != nil {
			suppliedTarget = memory.contextPack.Reviewed.doc.Units[i].Translation
			kind = "reviewed"
		}
		if memory != nil {
			expectedTarget := suppliedTarget
			if memory.contextPack.Reviewed != nil && !prepared.GenerationRequired() {
				expectedTarget = string(u.Source())
			}
			translation, found, err := memory.lookup(ctx, session, id, validation, expectedTarget)
			if err != nil {
				return nil, &Error{Phase: "tm_lookup", UnitID: id, Err: err}
			}
			if found {
				accepted = append(accepted, translation)
				c.observeAccepted(translation, "tm")
				continue
			}
		}
		restored := suppliedTarget
		if suppliedTarget == "" {
			candidate := prepared.Text()
			kind = "unchanged"
			if prepared.GenerationRequired() {
				var generated Generation
				var err error
				if c.segmented != nil {
					generated, err = c.segmented.generate(ctx, plans[i])
				} else {
					requestCtx, cancelRequest := context.WithTimeout(ctx, c.limits.RequestTimeout)
					if err = requestCtx.Err(); err == nil {
						if c.inference != nil {
							generated, err = c.inference.generate(requestCtx, inferencePlans[i])
						} else {
							generated, err = c.engine.Generate(requestCtx, id, candidate)
						}
					}
					err = errors.Join(err, requestCtx.Err())
					cancelRequest()
				}
				if err != nil {
					return nil, &Error{Phase: "generate", UnitID: id, Err: err}
				}
				if err := ctx.Err(); err != nil {
					return nil, &Error{Phase: "generate", UnitID: id, Err: err}
				}
				if generated.Finish != Stop {
					return nil, &Error{Phase: "generate", UnitID: id, Err: ErrIncompleteGeneration}
				}
				candidate = generated.Text
				kind = "generated"
			}
			restored, err = prepared.Restore(session, id, candidate)
			if err != nil {
				return nil, &Error{Phase: "restore", UnitID: id, Err: err}
			}
		}
		translation, err := validation.Validate(session, id, restored)
		if c.observation != nil {
			c.observation.Validation.record(err)
		}
		if err != nil {
			return nil, &Error{Phase: "validate", UnitID: id, Err: err}
		}
		accepted = append(accepted, translation)
		c.observeAccepted(translation, kind)
	}
	if err := ctx.Err(); err != nil {
		return nil, &Error{Phase: "prepare_export", Err: err}
	}
	if _, err := artifact.PrepareExport(session, profile, accepted); err != nil {
		return nil, &Error{Phase: "prepare_export", Err: err}
	}
	if err := ctx.Err(); err != nil {
		return nil, &Error{Phase: "prepare_export", Err: err}
	}
	return accepted, nil
}

func (c Core) checkRequestProfile(profile validate.Profile, info inference.ModelInfo, request inference.GenerationRequest) error {
	expectedPrompt := info.Prompt
	if !request.ResolvedContext().Empty() {
		var ok bool
		expectedPrompt, ok = inference.ResolvedContextPrompt(info)
		if !ok {
			return ErrInferenceProfile
		}
	}
	effective, err := effectiveInferenceProfile(info, request, c.limits, c.segmented != nil, expectedPrompt)
	if err != nil {
		return err
	}
	if matches, err := profile.CanonicalIdentity().MatchesEffective(effective); err != nil || !matches {
		return errors.Join(ErrInferenceProfile, err)
	}
	return nil
}

func (c Core) inputUnits(session unit.Session) ([]unit.TranslationUnit, error) {
	if err := c.limits.CheckArtifactBytes(session.ArtifactBytes()); err != nil {
		return nil, err
	}
	if err := c.limits.CheckUnits(session.UnitCount()); err != nil {
		return nil, err
	}
	units := session.Units()
	total := 0
	for _, u := range units {
		n := u.SourceBytes()
		if err := c.limits.CheckUnitTextBytes(n); err != nil {
			return nil, err
		}
		// Subtract first so the cumulative count cannot wrap before rejection.
		if n > c.limits.TotalTextBytes-total {
			return nil, &config.LimitError{Limit: "total text bytes", Actual: total + n, Maximum: c.limits.TotalTextBytes}
		}
		total += n
	}
	return units, nil
}
