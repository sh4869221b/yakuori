//go:build linux

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/sh4869221b/yakuori/internal/adapter/genericjson"
	"github.com/sh4869221b/yakuori/internal/batch"
	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/localize"
	"github.com/sh4869221b/yakuori/internal/models"
	"github.com/sh4869221b/yakuori/internal/publication"
	"github.com/sh4869221b/yakuori/internal/tm"
)

func runBatchCommand(ctx context.Context, args []string, stdout, stderr io.Writer, resolve func() (config.Paths, error), open selectedEngineOpener) int {
	if len(args) == 0 || args[0] != "run" && args[0] != "resume" && args[0] != "verify" {
		return runBatch(ctx, args, stdout, stderr)
	}
	if len(args) == 2 && args[1] == "--help" {
		return writeOutput(stdout, stderr, batchUsage, nil)
	}
	options := batch.Options{Mode: args[0]}
	flags := flag.NewFlagSet("batch "+options.Mode, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var glossary string
	once := func(name string, out *string) {
		flags.Func(name, "", func(s string) error {
			if *out != "" || s == "" || s == "-" {
				return errInvalidLocalizeArguments
			}
			*out = s
			return nil
		})
	}
	once("output", &options.Output)
	once("backend", &options.Backend)
	once("work-dir", &options.Directory)
	once("glossary", &glossary)
	reserve := flags.Int("reserve-bytes", genericjson.DefaultReserve, "")
	var progress bool
	if options.Mode != "verify" {
		flags.BoolVar(&progress, "progress", false, "")
	}
	if options.Mode == "resume" {
		flags.Func("retry-failed", "", func(s string) error {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > genericjson.PlanUnits || options.Retry != 0 {
				return errInvalidLocalizeArguments
			}
			options.Retry = n
			return nil
		})
	}
	limits := config.DefaultLimits()
	if flags.Parse(args[1:]) != nil || flags.NArg() != 1 || flags.Arg(0) == "" || flags.Arg(0) == "-" ||
		options.Directory == "" || options.Output == "" || !isLocalBackend(options.Backend) || *reserve < 1 || *reserve > limits.UnitTextBytes {
		return reportFailure(stderr, ExitUsage, "invalid batch arguments, use batch --help")
	}
	options.Source = flags.Arg(0)
	if progress {
		options.Progress = func(n, total int) { fmt.Fprintf(stderr, "yakuori: completed %d/%d batches\n", n, total) }
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	limits.ArtifactBytes = genericjson.PlanBytes
	raw, err := readTranslationInput(options.Source, limits)
	if err != nil {
		return reportFailure(stderr, ExitFailure, "cannot read bounded batch source")
	}
	plan, err := genericjson.PlanBatches(ctx, raw, *reserve)
	if err != nil {
		return reportFailure(stderr, ExitFailure, "cannot plan batches, check input and output reservation")
	}
	paths, err := resolve()
	if err != nil {
		return reportFailure(stderr, ExitFailure, "cannot resolve local storage")
	}
	if open == nil {
		open = models.New(paths).OpenSelected
	}
	result, err := executeBatches(ctx, plan, options, glossary, paths, open)
	return reportBatch(stderr, result, err)
}

func executeBatches(ctx context.Context, plan *genericjson.BatchPlan, options batch.Options, glossary string, paths config.Paths, open selectedEngineOpener) (res batch.Result, err error) {
	command := translationCommand{sourceLanguage: plan.SourceLanguage, targetLanguage: plan.TargetLanguage, backend: options.Backend}
	command.terms.glossary = glossary
	var selection localize.ContextPackOptions
	terms, err := command.terms.load(options.Output, &selection, nil, nil)
	if err != nil {
		return res, err
	}
	id, engine, err := open(ctx, options.Backend)
	if err != nil {
		return res, &localize.Error{Phase: "model", Err: err}
	}
	defer func() { err = errors.Join(err, engine.Close()) }()
	info, err := engine.Info(ctx)
	if err != nil || info.Backend != options.Backend || info.RequestedBackend != options.Backend {
		return res, localize.ErrInferenceProfile
	}
	options.Model, options.ModelSHA256 = id, info.ModelSHA256
	options.Core, options.Profile, err = command.prepareCore(ctx, id, engine, info, &selection, terms, nil)
	if err != nil {
		return res, err
	}
	options.Store, err = openTranslationTM(ctx, paths, options.Mode == "run")
	if err != nil {
		return res, &localize.Error{Phase: "tm_open", Err: err}
	}
	defer func() { err = errors.Join(err, options.Store.Close()) }()
	return options.Execute(ctx, plan.OriginalSHA256, plan.ReserveBytes)
}

func reportBatch(stderr io.Writer, r batch.Result, err error) int {
	// Report position only. IDs, source text, raw errors and working paths may
	// contain material that must stay in the private directory.
	message := fmt.Sprintf("batches=%d/%d", r.Completed, r.Total)
	if r.State != "" {
		message += " state=" + r.State
	}
	if r.Retry != 0 {
		message += fmt.Sprintf(" retry=--retry-failed %d", r.Retry)
		if r.State != "interrupted" {
			message += fmt.Sprintf(" attempt_TMCommitted=%t", r.TMCommitted)
		}
	}
	if r.Publication.State != "" {
		message += fmt.Sprintf(" publication=%s", r.Publication.State)
	}
	if err == nil {
		if _, e := fmt.Fprintln(stderr, "yakuori:", message); e != nil {
			return ExitFailure
		}
		return ExitOK
	}
	var phase *localize.Error
	var recovery *publication.RecoveryError
	switch {
	case errors.As(err, &recovery):
		message += " recovery required, preserve publication records"
	case errors.Is(err, tm.ErrOwnership):
		message += " translation memory is busy, run one command at a time"
	case errors.Is(err, tm.ErrRecoveryRequired):
		message += " translation memory needs explicit recovery, preserve records"
	case errors.Is(err, batch.ErrRetry):
		message += " specify the failed or interrupted batch on resume"
	case errors.Is(err, batch.ErrUnconfirmed):
		message += " output matches but publication is unconfirmed, preserve records"
	case errors.Is(err, batch.ErrChanged):
		message += " output, input or TM verification failed"
	case errors.Is(err, batch.ErrManifest):
		message += " inconsistent manifest, plan, destination or profile"
	case errors.Is(err, batch.ErrWork):
		message += " use a private, unlocked batch directory"
	case errors.Is(err, context.Canceled):
		message += " canceled"
	case errors.Is(err, errTerms):
		message += " check the local glossary"
	case errors.Is(err, localize.ErrInferenceProfile):
		message += " model or backend mismatch"
	case errors.Is(err, publication.ErrUnsupportedFilesystem):
		message += " unsupported filesystem"
	case errors.Is(err, os.ErrExist):
		message += " destination exists, use batch verify to check a completed run"
	case errors.As(err, &phase):
		message += " failed at " + phase.Phase
	default:
		message += " operation failed"
	}
	return reportFailure(stderr, ExitFailure, message)
}
