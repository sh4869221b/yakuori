package genericjson

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/sh4869221b/yakuori/internal/config"
)

// These bounds apply only to the untranslated envelope read by the planner.
// All inputs to Core and every published batch still use DefaultLimits.
const (
	PlanBytes      = 256 << 10
	PlanUnits      = 4096
	DefaultReserve = 128
)

var ErrBatchSize = errors.New("unit and output reservation do not fit in one batch")

// BatchPlan is derived afresh from the original bytes. A serialized manifest
// does not contain the inputs and cannot authorize a translation.
type BatchPlan struct {
	Schema         string    `json:"schema"`
	OriginalSHA256 string    `json:"original_sha256"`
	OriginalBytes  int       `json:"original_bytes"`
	SourceLanguage string    `json:"source_language"`
	TargetLanguage string    `json:"target_language"`
	Scope          jsonScope `json:"scope"`
	ReserveBytes   int       `json:"reserve_bytes"`
	Batches        []Batch   `json:"batches"`
}

type Batch struct {
	Number               int         `json:"number"`
	InputSHA256          string      `json:"input_sha256"`
	InputBytes           int         `json:"input_bytes"`
	SourceBytes          int         `json:"source_bytes"`
	EstimatedOutputBytes int         `json:"estimated_output_bytes"`
	Units                []BatchUnit `json:"units"`
	input                []byte
}

type BatchUnit struct {
	ID           string `json:"id"`
	SourceSHA256 string `json:"source_sha256"`
}

// Input returns a copy of the exact compact Generic JSON for this batch.
func (b Batch) Input() []byte { return bytes.Clone(b.input) }

func digest(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

// PlanBatches validates the entire envelope and its declared spans before
// returning any work. It never splits a unit or changes its TM namespace.
func PlanBatches(ctx context.Context, raw []byte, reserve int) (*BatchPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limits := config.DefaultLimits()
	if reserve < 1 || reserve > limits.UnitTextBytes {
		return nil, ErrBatchSize
	}
	envelope := limits
	envelope.ArtifactBytes, envelope.TotalTextBytes, envelope.Units = PlanBytes, PlanBytes, PlanUnits
	doc, err := parse(raw, envelope)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := doc.translationUnits(); err != nil {
		return nil, err
	}
	source := doc.sourceDocument()
	all := source.Units
	source.Units = []jsonUnit{}
	header, err := compactJSON(source)
	if err != nil {
		return nil, err
	}
	plan := &BatchPlan{
		Schema:         "yakuori.batch-plan/v1",
		OriginalSHA256: digest(raw),
		OriginalBytes:  len(raw),
		SourceLanguage: source.SourceLanguage,
		TargetLanguage: source.TargetLanguage,
		Scope:          source.Scope,
		ReserveBytes:   reserve,
	}
	var part Batch
	flush := func() error {
		raw, err := compactJSON(source)
		if err != nil {
			return err
		}
		if err := limits.CheckArtifactBytes(len(raw)); err != nil {
			return err
		}
		part.Number = len(plan.Batches) + 1
		part.input, part.InputBytes, part.InputSHA256 = raw, len(raw), digest(raw)
		plan.Batches = append(plan.Batches, part)
		source.Units = source.Units[:0]
		part = Batch{}
		return nil
	}
	for i, u := range all {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if doc.units[i].translation != nil {
			return nil, errors.New("batch source already has a translation")
		}
		empty := ""
		row := u
		row.Translation = &empty
		encoded, err := compactJSON(row)
		if err != nil {
			return nil, err
		}
		added := len(encoded)
		if u.Source != "" {
			added += reserve
		}
		if len(header)+added > limits.ArtifactBytes {
			return nil, fmt.Errorf("%w at position %d", ErrBatchSize, i+1)
		}
		if len(part.Units) > 0 && (part.EstimatedOutputBytes+1+added > limits.ArtifactBytes ||
			part.SourceBytes+len(u.Source) > limits.TotalTextBytes || len(part.Units) >= limits.Units) {
			if err := flush(); err != nil {
				return nil, err
			}
		}
		if len(part.Units) == 0 {
			part.EstimatedOutputBytes = len(header)
		} else {
			part.EstimatedOutputBytes++ // comma between units
		}
		part.EstimatedOutputBytes += added
		part.SourceBytes += len(u.Source)
		part.Units = append(part.Units, BatchUnit{ID: u.ID, SourceSHA256: digest([]byte(u.Source))})
		source.Units = append(source.Units, u)
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return plan, nil
}

// CheckOutput binds all non-translation fields to the planned input. It
// supplements Core validation and cannot establish acceptance on its own.
func (b Batch) CheckOutput(raw []byte) error {
	doc, err := parse(raw, config.DefaultLimits())
	if err != nil {
		return err
	}
	for _, u := range doc.units {
		if u.translation == nil {
			return errRequired
		}
	}
	src, err := compactJSON(doc.sourceDocument())
	if err != nil {
		return err
	}
	if len(b.input) == 0 || !bytes.Equal(src, b.input) {
		return errMetadataMismatch
	}
	return nil
}
