package cli

import (
	"context"
	"errors"
	"flag"
	"os"
	"strconv"

	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/contextresolve"
	"github.com/sh4869221b/yakuori/internal/contextselection"
	"github.com/sh4869221b/yakuori/internal/inference"
	"github.com/sh4869221b/yakuori/internal/localize"
	"github.com/sh4869221b/yakuori/internal/prompt"
	"github.com/sh4869221b/yakuori/internal/unit"
)

var errUnsupportedContext = errors.New("unsupported translation context")
var errUnconfirmed = errors.New("unconfirmed context pack")

type translationContext struct {
	path       string
	categories contextresolve.Categories
	tokens     int
}

func (o *translationContext) flags(f *flag.FlagSet) {
	f.Func("context-pack", "confirmed Context Pack v1 file for local ChatML models (world context)", func(value string) error {
		if value == "" || value == "-" || o.path != "" {
			return errInvalidLocalizeArguments
		}
		o.path = value
		return nil
	})
	f.Func("context-category", "also enable scene, speaker or neighbor (repeatable, experimental)", func(value string) error {
		switch value {
		case "scene":
			o.categories.Scene = true
		case "speaker":
			o.categories.Speaker = true
		case "neighbor":
			o.categories.Neighbor = true
		default:
			return errInvalidLocalizeArguments
		}
		return nil
	})
	f.Func("context-max-tokens", "cap complete prompts containing context (default 2048)", func(value string) error {
		n, err := strconv.Atoi(value)
		limits := config.DefaultLimits()
		if err != nil || n < 1 || n > limits.ContextTokens-limits.MaxOutputTokens || o.tokens != 0 {
			return errInvalidLocalizeArguments
		}
		o.tokens = n
		return nil
	})
}

func (o translationContext) valid(backend string) bool {
	if o.path == "" {
		return o == (translationContext{})
	}
	return isLocalBackend(backend)
}

func (o translationContext) load(output string) (localize.ContextPackOptions, error) {
	var result localize.ContextPackOptions
	if o.path == "" {
		return result, nil
	}
	if output != "" {
		if dst, err := os.Stat(output); err == nil {
			src, err := os.Stat(o.path)
			if err != nil || os.SameFile(src, dst) {
				return result, errInvalidLocalizeArguments
			}
		}
	}
	doc, err := readContextPackFile(o.path)
	if err != nil {
		return result, err
	}
	// Pack validation checks provenance, including sources for confirmed
	// records. Never promote or silently drop a candidate in this CLI path.
	p := doc.Pack
	for _, x := range p.World {
		if x.Provenance.Status != "confirmed" {
			return result, errUnconfirmed
		}
	}
	for _, x := range p.Characters {
		if x.Provenance.Status != "confirmed" {
			return result, errUnconfirmed
		}
	}
	for _, x := range p.Scenes {
		if x.Provenance.Status != "confirmed" {
			return result, errUnconfirmed
		}
	}
	for _, x := range p.Units {
		if x.Provenance.Status != "confirmed" {
			return result, errUnconfirmed
		}
	}
	for _, x := range p.GlossaryRefs {
		if x.Provenance.Status != "confirmed" {
			return result, errUnconfirmed
		}
	}
	result.Pack = doc
	result.RequireSelection = true
	result.Categories = o.categories
	// Beyond world entries there can be one scene, speaker and neighbor.
	result.Budget = contextresolve.Budget{MaxItems: len(p.World) + 3, MaxTokens: o.tokens}
	return result, nil
}

func bindTranslationContext(selection *localize.ContextPackOptions, engine inference.Engine, info inference.ModelInfo, policy inference.GenerationPolicy, build localize.TermsRequestBuilder) error {
	if _, ok := prompt.ResolvedContextIdentity(info.Prompt); !ok || info.Template.Family != "chatml" {
		return errUnsupportedContext
	}
	limit := min(info.ContextTokens, config.DefaultLimits().ContextTokens) - policy.MaxOutputTokens()
	if limit <= 0 {
		return contextresolve.ErrBudget
	}
	if selection.Budget.MaxTokens == 0 || selection.Budget.MaxTokens > limit {
		selection.Budget.MaxTokens = limit
	}
	// Count an empty-source rendering to admit the complete selection. The
	// builder and Core recheck every actual prompt with protected source and
	// terms before the first generation, including on a would-be TM hit.
	selection.CountTokens = func(ctx context.Context, items []contextresolve.Item) (int, error) {
		resolved, err := contextselection.New(items)
		if err != nil {
			return 0, err
		}
		req, err := build(ctx, unit.UnitID{}, localize.RequestInput{ResolvedContext: resolved})
		if err != nil {
			return 0, err
		}
		count, err := engine.CountTokens(ctx, req)
		if err != nil {
			return 0, err
		}
		if count <= 0 || count != len(req.TokenIDs()) || !resolved.Equal(req.ResolvedContext()) {
			return 0, contextresolve.ErrTokenCount
		}
		return count, nil
	}
	return nil
}
