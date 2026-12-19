package localize

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/dictionary"
	"github.com/sh4869221b/yakuori/internal/identity"
	"github.com/sh4869221b/yakuori/internal/protect"
	"github.com/sh4869221b/yakuori/internal/tm"
	"github.com/sh4869221b/yakuori/internal/unit"
	"github.com/sh4869221b/yakuori/internal/validate"
)

const reviewSchema = "yakuori.reviewed-translations/v1"
const ReviewFileBytes = 256 << 10

var ErrReview = errors.New("invalid or mismatched external review")

// ReviewedTranslations owns a validated, private copy of the submitted
// decisions. Its binding is checked against the current import at use time.
type ReviewedTranslations struct{ doc reviewFile }

type reviewFile struct {
	Binding  reviewBinding `json:"binding"`
	Reviewer reviewAuthor  `json:"reviewer"`
	Units    []reviewRow   `json:"units"`
}

type reviewBinding struct {
	Schema         string `json:"schema"`
	Game           string `json:"game_namespace"`
	Artifact       string `json:"artifact_namespace"`
	ArtifactSHA256 string `json:"artifact_sha256"`
	SourceLanguage string `json:"source_language"`
	TargetLanguage string `json:"target_language"`
	ProfileSHA256  string `json:"profile_sha256"`
}

type reviewAuthor struct {
	Kind       string             `json:"kind"`
	Name       string             `json:"name"`
	Provenance string             `json:"provenance"`
	License    dictionary.License `json:"license"`
}

type reviewRow struct {
	Binding     reviewUnit `json:"binding"`
	Decision    string     `json:"decision"`
	Translation string     `json:"translation"`
}

type reviewUnit struct {
	Adapter         string `json:"adapter"`
	Format          string `json:"format_schema"`
	StableID        string `json:"stable_id"`
	SourceSHA256    string `json:"source_sha256"`
	IdentitySHA256  string `json:"source_identity_sha256"`
	ProfileSHA256   string `json:"profile_sha256"`
	SelectionSHA256 string `json:"selection_sha256"`
	Mode            string `json:"mode"`
}

// ReadReviewedTranslations accepts only explicit decisions covering every
// unit. Reject a pending or negative decision instead of calling a generator.
func ReadReviewedTranslations(raw []byte) (*ReviewedTranslations, error) {
	if len(raw) == 0 || len(raw) > ReviewFileBytes {
		return nil, ErrReview
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	limits := config.DefaultLimits()
	count := 0
	for {
		token, err := decoder.ReadToken()
		if err != nil || token.Kind() == jsontext.KindNull || decoder.StackDepth() > 5 {
			return nil, ErrReview
		}
		if token.Kind() == jsontext.KindBeginObject && decoder.StackDepth() == 3 && strings.HasPrefix(string(decoder.StackPointer()), "/units/") {
			count++
			if count > limits.Units {
				return nil, ErrReview
			}
		}
		if decoder.StackDepth() == 0 {
			break
		}
	}
	var doc reviewFile
	if err := jsonv2.Unmarshal(raw, &doc, jsonv2.RejectUnknownMembers(true)); err != nil ||
		doc.Binding.Schema != reviewSchema || len(doc.Units) == 0 || len(doc.Units) > limits.Units {
		return nil, ErrReview
	}
	r := doc.Reviewer
	for _, field := range []string{r.Name, r.Provenance, r.License.Name} {
		if len(field) > 256 || strings.TrimSpace(field) == "" || strings.ContainsFunc(field, unicode.IsControl) {
			return nil, ErrReview
		}
	}
	if r.Kind != "human" && r.Kind != "ai" || !r.License.AllowsUse(r.Provenance) {
		return nil, ErrReview
	}
	for _, row := range doc.Units {
		switch row.Binding.Mode {
		case "translate":
			if row.Decision != "accept" || strings.TrimSpace(row.Translation) == "" ||
				strings.ContainsRune(row.Translation, 0) || limits.CheckUnitTextBytes(len(row.Translation)) != nil {
				return nil, ErrReview
			}
		case "preserve":
			if row.Decision != "preserve" || row.Translation != "" {
				return nil, ErrReview
			}
		default:
			return nil, ErrReview
		}
	}
	return &ReviewedTranslations{doc}, nil
}

// ReviewTemplate executes the normal import and planning phases without
// generating, consulting TM or opening a publication transaction.
func (c Core) ReviewTemplate(ctx context.Context, raw []byte, adapter Adapter, profile validate.Profile, scope tm.Scope, selection ContextPackOptions) ([]byte, error) {
	if selection.Reviewed != nil || c.limits.CheckArtifactBytes(len(raw)) != nil {
		return nil, ErrReview
	}
	session, err := adapter.Import(raw, profile)
	if err != nil {
		return nil, err
	}
	var draft reviewFile
	memory := &tmExecution{scope: scope, contextPack: selection, template: &draft}
	if err := memory.bindKeys(session, adapter); err != nil {
		return nil, err
	}
	if _, err = c.generate(ctx, session, profile, memory); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(draft, "", "  ")
	if err != nil || len(data) > ReviewFileBytes {
		return nil, ErrReview
	}
	return data, ctx.Err()
}

func (m *tmExecution) reviewBindings(session unit.Session, profile validate.Profile, units []unit.TranslationUnit, prepared []protect.Prepared) (reviewFile, error) {
	if len(units) == 0 {
		return reviewFile{}, ErrReview
	}
	keys, err := tm.ExactKeys(session, profile, m.scope, m.unitContexts)
	if err != nil {
		return reviewFile{}, err
	}
	draft := reviewFile{Binding: reviewBinding{
		Schema: reviewSchema, Game: m.scope.GameNamespace, Artifact: m.scope.ArtifactNamespace,
		ArtifactSHA256: fmt.Sprintf("%x", session.ArtifactDigest()),
		SourceLanguage: units[0].SourceLanguage(), TargetLanguage: units[0].TargetLanguage(),
		ProfileSHA256: fmt.Sprintf("%x", profile.Digest()),
	}, Reviewer: reviewAuthor{License: dictionary.License{Permission: dictionary.UnknownPermission}}}
	for i, u := range units {
		id := u.ID()
		mode, decision := "translate", "pending"
		if !prepared[i].GenerationRequired() {
			mode, decision = "preserve", "preserve"
		}
		key := keys[id]
		draft.Units = append(draft.Units, reviewRow{Decision: decision, Binding: reviewUnit{
			Adapter: id.Adapter(), Format: id.FormatSchema(), StableID: id.StableID(), Mode: mode,
			SourceSHA256:    fmt.Sprintf("%x", u.SourceDigest()),
			IdentitySHA256:  fmt.Sprintf("%x", sha256.Sum256(key.SourceBytes())),
			ProfileSHA256:   fmt.Sprintf("%x", sha256.Sum256(key.ProfileBytes())),
			SelectionSHA256: fmt.Sprintf("%x", sha256.Sum256(m.unitContexts[id].Selection)),
		}})
	}
	return draft, nil
}

func (m *tmExecution) applyReview(draft reviewFile, units []unit.TranslationUnit, selected map[unit.UnitID]dictionary.Selection) error {
	doc := m.contextPack.Reviewed.doc
	if doc.Binding != draft.Binding || len(doc.Units) != len(units) {
		return ErrReview
	}
	if m.unitContexts == nil {
		m.unitContexts = make(map[unit.UnitID]identity.UnitContext)
	}
	for i, row := range doc.Units {
		id := units[i].ID()
		if row.Binding != draft.Units[i].Binding {
			return ErrReview
		}
		if value := selected[id].Target; value != "" && value != row.Translation {
			return ErrReview
		}
		inputs := m.unitContexts[id]
		r := doc.Reviewer
		inputs.Review = &identity.UnitReview{Schema: reviewSchema, Kind: r.Kind, Reviewer: r.Name,
			Provenance: r.Provenance, License: r.License.Name, Permission: string(r.License.Permission),
			Decision: row.Decision, Translation: row.Translation}
		m.unitContexts[id] = inputs
	}
	return nil
}
