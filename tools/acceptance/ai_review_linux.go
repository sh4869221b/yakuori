//go:build linux

package acceptance

import (
	"crypto/sha256"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

// AIReview is one private, independent record for one measured comparison.
// Neither a human sheet nor a source of accepted translations.
type AIReview struct {
	Binding   AIBinding    `json:"binding"`
	Evaluator *AIEvaluator `json:"evaluator"`
	Fixtures  []AIFixture  `json:"fixtures"`
}

type AIBinding struct {
	Schema          string `json:"schema"`
	ManifestVersion string `json:"manifest_version"`
	CriteriaVersion string `json:"criteria_version"`
	CriteriaDigest  string `json:"criteria_digest"`
	RunSHA256       string `json:"run_sha256"`
	Revision        string `json:"revision"`
	ModelID         string `json:"model_id"`
	ModelRevision   string `json:"model_revision"`
	ModelSHA256     string `json:"model_sha256"`
	Backend         string `json:"backend"`
	Profile         string `json:"profile"`
	GlossarySHA256  string `json:"glossary_sha256"`
}

type AIEvaluator struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Date    string `json:"date"`
}

type AIFixture struct {
	ID               string        `json:"fixture_id"`
	Kind             string        `json:"kind"`
	Revision         string        `json:"fixture_revision"`
	SourceSHA256     string        `json:"source_sha256"`
	OutputSHA256     string        `json:"output_sha256"`
	RunID            string        `json:"run_id"`
	PublicationRunID string        `json:"publication_run_id"`
	Rows             []AIReviewRow `json:"rows"`
}

type AIReviewRow struct {
	ID          string        `json:"unit_id"`
	Categories  []string      `json:"categories"`
	Source      string        `json:"source"`
	Translation string        `json:"translation"`
	Assessment  *AIAssessment `json:"assessment"`
	Reversed    *AIAssessment `json:"reversed"`
}

// All verdicts and rationales are supplied by the evaluator. Do not infer
// any of them from spelling, dictionaries, source equality or validation.
type AIAssessment struct {
	Verdict     string `json:"verdict"`
	Meaning     string `json:"meaning"`
	Coverage    string `json:"omission_addition"`
	Logic       string `json:"negation_condition_number"`
	Terminology string `json:"terminology"`
	Readability string `json:"readability"`
	Protection  string `json:"protection"`
	Rationale   string `json:"rationale"`
}

var errAIBinding = errors.New("AI review requires matching fresh measurements, identities and published output")

// Reuse the same backend, metadata and process checks as the runner. A status
// label alone cannot establish that these rows came from fresh GPU generation.
func measuredFresh(run RunRecord, entry FixtureRun) bool {
	rec, m := run.Measurement, entry.Measurement
	if rec == nil || m == nil || entry.RunID != m.RunID || entry.MeasurementStatus != "complete" ||
		len(entry.MeasurementMissing) != 0 || entry.MeasurementStopReason != "" || entry.MeasurementWallSeconds == nil ||
		m.RSSBytes == nil || m.ProcessVRAMBytes == nil || entry.WorkerExit != "pass" ||
		entry.Oracle.Execution != "exited" || entry.Oracle.ExitCode == nil || *entry.Oracle.ExitCode != 0 ||
		entry.Oracle.GroupStatus != "cleared" || entry.OracleRecordsCleanup != "pass" ||
		len(workerMeasurementMissing(rec.Environment, rec.ModelQuant, rec.ModelQuantSource, entry)) != 0 {
		return false
	}
	if entry.GenerateCalls == nil || *entry.GenerateCalls <= 0 || *entry.GenerateCalls != *m.GenerationCalls ||
		*m.GenerateCompleted != *entry.GenerateCalls || *m.GenerateFailed != 0 ||
		entry.FinalValidated == nil || !*entry.FinalValidated || entry.TMCommitted == nil || !*entry.TMCommitted ||
		entry.ReusedUnits == nil || *entry.ReusedUnits != 0 || entry.AcceptedUnits == nil || *entry.AcceptedUnits != len(entry.Units) ||
		entry.TMVerifiedUnits == nil || *entry.TMVerifiedUnits != len(entry.Units) {
		return false
	}
	generated := 0
	for _, unit := range entry.Units {
		switch unit.Kind {
		case "generated":
			generated++
		case "unchanged":
		default:
			return false
		}
	}
	return generated > 0 && entry.GeneratedUnits != nil && *entry.GeneratedUnits == generated &&
		entry.UnchangedUnits != nil && *entry.UnchangedUnits == len(entry.Units)-generated
}

// GenerateAIReview validates the producer record and uses GenerateReview's
// manifest, category, source and independent published-output checks. Only
// immutable data crosses from the human workflow.
func GenerateAIReview(m Manifest, c Criteria, raw []byte, root, evidence string) (AIReview, error) {
	var run RunRecord
	if jsonv2.Unmarshal(raw, &run, json.FormatByteArrayAsArray(true), json.FormatDurationAsNano(true), jsonv2.RejectUnknownMembers(true)) != nil ||
		run.Status != "pass" || run.Measurement == nil || run.Measurement.Status != "complete" ||
		len(run.Measurement.Missing) != 0 || run.OracleModified == nil || *run.OracleModified || run.OracleRevision != run.RunnerBuild.Revision ||
		run.RunnerBuild.Modified != "false" || run.RunnerBuild.Revision == "" || run.Measurement.ModelQuantSource == "" ||
		c.GPUBackend == "" || !slices.Equal(run.Selected, c.FixtureIDs) || len(run.Selected) == 0 {
		return AIReview{}, errAIBinding
	}
	model, err := decodeDigest(run.ModelSHA256)
	if err != nil {
		return AIReview{}, errAIBinding
	}
	if run.GlossarySHA256 != "" {
		if _, err = decodeDigest(run.GlossarySHA256); err != nil {
			return AIReview{}, errAIBinding
		}
	}
	criteria, err := json.Marshal(c)
	if err != nil {
		return AIReview{}, errAIBinding
	}
	group := AIReview{Binding: AIBinding{
		Schema: "yakuori.ai-review/v1", ManifestVersion: m.Version, CriteriaVersion: c.Version, CriteriaDigest: fmt.Sprintf("%x", sha256.Sum256(criteria)),
		RunSHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Revision: run.RunnerBuild.Revision,
		ModelID: run.ModelID, ModelRevision: run.Measurement.ModelQuantSource, ModelSHA256: run.ModelSHA256, Backend: c.GPUBackend, GlossarySHA256: run.GlossarySHA256,
	}}
	fresh := make(map[string]FixtureRun)
	publications := make(map[string]bool)
	for _, entry := range run.Runs {
		if entry.Mode == "reuse" {
			continue
		}
		d := entry.Details
		if entry.Mode != "fresh" || !slices.Contains(c.FixtureIDs, entry.FixtureID) || entry.RunID == "" || fresh[entry.FixtureID].RunID != "" ||
			entry.Status != "pass" || !measuredFresh(run, entry) || entry.Publication != "published" || entry.PublicationStatus != "pass" || entry.Oracle.Comparison != "pass" ||
			entry.FinalValidationStatus != "pass" || entry.TMVerificationStatus != "pass" || entry.CommitStatus != "pass" ||
			!run.RunnerBuild.matches(entry.WorkerBuild) || entry.PublicationRunID == "" || publications[entry.PublicationRunID] ||
			!filepath.IsLocal(entry.OutputPath) || d == nil || d.Profile == ([32]byte{}) ||
			d.GlossarySHA256 != run.GlossarySHA256 || d.Info.ModelSHA256 != model || d.Info.Backend != c.GPUBackend || d.Info.RequestedBackend != c.GPUBackend {
			return AIReview{}, errAIBinding
		}
		profile := fmt.Sprintf("%x", d.Profile)
		if group.Binding.Profile != "" && group.Binding.Profile != profile {
			return AIReview{}, errAIBinding
		}
		group.Binding.Profile = profile
		fresh[entry.FixtureID] = entry
		publications[entry.PublicationRunID] = true
	}
	for _, id := range c.FixtureIDs {
		entry, ok := fresh[id]
		if !ok {
			return AIReview{}, errAIBinding
		}
		sheet, checked, err := GenerateReview(m, c, run, root, evidence, entry.RunID)
		if err != nil || !checked.AcceptanceReady {
			return AIReview{}, errAIBinding
		}
		f := AIFixture{ID: id, Revision: sheet.Revision, SourceSHA256: sheet.SourceSHA256, OutputSHA256: sheet.OutputSHA256, RunID: sheet.RunID, PublicationRunID: sheet.PublicationRunID}
		for _, fixture := range m.Fixtures {
			if fixture.ID == id {
				f.Kind = fixture.Kind
				break
			}
		}
		for _, u := range sheet.Rows {
			if !u.Available {
				return AIReview{}, errAIBinding
			}
			f.Rows = append(f.Rows, AIReviewRow{ID: u.ID, Categories: u.Categories, Source: u.Source, Translation: u.Translation})
		}
		group.Fixtures = append(group.Fixtures, f)
	}
	return group, nil
}

type AIReviewSummary struct {
	Schema        string                            `json:"schema"`
	RunSHA256     string                            `json:"run_sha256"`
	Status        string                            `json:"status"`
	Units         ReviewCount                       `json:"units"`
	Material      map[string]ReviewCount            `json:"material"`
	Categories    map[string]map[string]ReviewCount `json:"categories"`
	Rechecked     int                               `json:"rechecked"`
	Disagreements int                               `json:"disagreements"`
}

func validAssessment(a AIAssessment, r AIReviewRow) bool {
	if strings.TrimSpace(a.Rationale) == "" {
		return false
	}
	empty := r.Source == ""
	if (a.Meaning == "na") != empty || a.Coverage == "na" || !empty && a.Readability == "na" ||
		(a.Terminology != "na") != slices.Contains(r.Categories, "terminology") ||
		(slices.Contains(r.Categories, "tags_placeholders") || empty) && a.Protection == "na" ||
		empty && r.Translation != "" && a.Verdict == "pass" {
		return false
	}
	fail, hold := false, false
	for _, item := range []string{a.Meaning, a.Coverage, a.Logic, a.Terminology, a.Readability, a.Protection} {
		switch item {
		case "pass", "na":
		case "fail":
			fail = true
		case "hold":
			hold = true
		default:
			return false
		}
	}
	return a.Verdict == "fail" && fail || a.Verdict == "hold" && !fail && hold || a.Verdict == "pass" && !fail && !hold
}

// SummarizeAIReview takes a newly regenerated expected group. Only assessment
// fields are editable. No fixture text, model metadata, rationale or path is
// copied into the summary. Keep both judgments for reversed-order checks.
func SummarizeAIReview(expected, actual AIReview) (AIReviewSummary, error) {
	var empty AIReviewSummary
	if expected.Binding != actual.Binding || len(expected.Fixtures) == 0 || len(expected.Fixtures) != len(actual.Fixtures) {
		return empty, errAIBinding
	}
	if e := actual.Evaluator; e != nil {
		if _, err := time.Parse(time.RFC3339, e.Date); err != nil || e.Kind != "ai" || strings.TrimSpace(e.Name) == "" || strings.TrimSpace(e.Version) == "" {
			return empty, errors.New("invalid AI evaluation provenance")
		}
	}
	out := AIReviewSummary{Schema: "yakuori.ai-review-summary/v1", RunSHA256: expected.Binding.RunSHA256, Status: "incomplete", Material: map[string]ReviewCount{}, Categories: map[string]map[string]ReviewCount{}}
	for i, want := range expected.Fixtures {
		got := actual.Fixtures[i]
		rows, base := got.Rows, want.Rows
		got.Rows, want.Rows = nil, nil
		if !reflect.DeepEqual(got, want) || len(rows) != len(base) {
			return empty, errAIBinding
		}
		if out.Categories[want.Kind] == nil {
			out.Categories[want.Kind] = map[string]ReviewCount{}
		}
		for j, r := range rows {
			a, b := r.Assessment, r.Reversed
			r.Assessment, r.Reversed = nil, nil
			if !reflect.DeepEqual(r, base[j]) {
				return empty, errAIBinding
			}
			state := "unreviewed"
			if a != nil || b != nil {
				if actual.Evaluator == nil || a == nil || !validAssessment(*a, r) || b != nil && !validAssessment(*b, r) {
					return empty, errors.New("invalid AI assessment")
				}
				state = a.Verdict
				if b != nil {
					out.Rechecked++
					initial, reversed := *a, *b
					initial.Rationale, reversed.Rationale = "", ""
					if initial != reversed {
						out.Disagreements++
						state = "hold"
						if a.Verdict == "fail" || b.Verdict == "fail" {
							state = "fail"
						}
					}
				}
			}
			addReviewCount(&out.Units, state)
			count := out.Material[want.Kind]
			addReviewCount(&count, state)
			out.Material[want.Kind] = count
			for _, cat := range r.Categories {
				count := out.Categories[want.Kind][cat]
				addReviewCount(&count, state)
				out.Categories[want.Kind][cat] = count
			}
		}
	}
	if out.Units.Total > 0 && out.Units.Reviewed == out.Units.Total {
		out.Status = "pass"
		if out.Units.Fail > 0 {
			out.Status = "fail"
		}
	}
	return out, nil
}
