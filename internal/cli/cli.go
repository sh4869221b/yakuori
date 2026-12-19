// Package cli owns stdout/stderr and process exit status at the application edge.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/sh4869221b/yakuori/internal/config"
	"github.com/sh4869221b/yakuori/internal/dictionary"
	"github.com/sh4869221b/yakuori/internal/glossary"
	"github.com/sh4869221b/yakuori/internal/inference"
	openaibackend "github.com/sh4869221b/yakuori/internal/inference/openai"
	"github.com/sh4869221b/yakuori/internal/localize"
	"github.com/sh4869221b/yakuori/internal/models"
	"github.com/sh4869221b/yakuori/internal/publication"
	"github.com/sh4869221b/yakuori/internal/tm"
)

const (
	ExitOK      = 0
	ExitFailure = 1
	ExitUsage   = 2
)

const usage = `Usage: yakuori <command>

Commands:
  help       Show this help
  doctor     Diagnose storage; --check-model loads the selected model
  models     Import, pull, select, or verify a local model
  context    Build, validate, or approve a local Context Pack
  batch      Plan, run, resume or verify Generic JSON batches
  translate  Translate a UTF-8 text file to stdout
  localize   Translate a UTF-8 text, Generic JSON v1, or binary W3 strings file

Options:
  -h, --help Show this help

Use <command> --help for options.
`

var errInvalidLocalizeArguments = errors.New("invalid localize arguments")
var errSameLocalizePath = errors.New("source and output are the same path")

// Run never exits the process. Only main calls os.Exit.
func Run(args []string, stdout, stderr io.Writer) int {
	return run(args, stdout, stderr, func() (config.Paths, error) { return config.Resolve(os.Getenv) })
}

func run(args []string, stdout, stderr io.Writer, resolve func() (config.Paths, error)) int {
	return runWithPipeline(context.Background(), args, stdout, stderr, resolve, nil)
}

type fileRunner func(context.Context, publication.Options) (localize.Result, error)

func runWithPipeline(ctx context.Context, args []string, stdout, stderr io.Writer, resolve func() (config.Paths, error), runner fileRunner) int {
	return runWithTranslationOpener(ctx, args, stdout, stderr, resolve, runner, nil)
}

// runWithTranslationOpener is the single pipeline body. A nil opener selects the resolved model registry.
func runWithTranslationOpener(ctx context.Context, args []string, stdout, stderr io.Writer, resolve func() (config.Paths, error), runner fileRunner, open selectedEngineOpener) int {
	return runWithTranslationExecutor(ctx, args, stdout, stderr, resolve, runner, open, translationCommand.execute)
}

func runWithTranslationExecutor(ctx context.Context, args []string, stdout, stderr io.Writer, resolve func() (config.Paths, error), runner fileRunner, open selectedEngineOpener, execute func(translationCommand, context.Context, io.Writer, config.Paths, selectedEngineOpener) (localize.Result, error)) int {
	if len(args) == 0 {
		return reportFailure(stderr, ExitUsage, "missing command; use --help")
	}
	if args[0] == "models" || args[0] == "doctor" {
		return runStorage(ctx, args, stdout, stderr, resolve)
	}
	if args[0] == "batch" {
		return runBatchCommand(ctx, args[1:], stdout, stderr, resolve, open)
	}
	if args[0] == "context" {
		return runContext(ctx, args[1:], stdout, stderr, resolve, open)
	}
	if args[0] == "localize" || args[0] == "translate" {
		command, help, err := parseTranslation(args[0], args[1:])
		if err != nil {
			if errors.Is(err, errSameLocalizePath) {
				return reportFailure(stderr, ExitUsage, "source and output are the same path; use --in-place")
			}
			return reportFailure(stderr, ExitUsage, "invalid "+args[0]+" arguments; use --help")
		}
		if help == "" {
			ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
			defer stop()
			if runner != nil && command.action == "localize" {
				result, err := runner(ctx, command.options)
				return reportPipeline(stderr, result, err)
			}
			paths, err := resolve()
			if err != nil {
				return reportPipeline(stderr, localize.Result{}, &localize.Error{Phase: "config", Err: err})
			}
			if open == nil {
				if command.backend == "openai" {
					open = func(ctx context.Context, _ string) (string, inference.Engine, error) {
						e, err := openaibackend.NewEngine(command.openaiModel, os.Getenv("OPENAI_API_KEY"))
						return command.openaiModel, e, err
					}
				} else {
					open = models.New(paths).OpenSelected
				}
			}
			var diagnostics termDiagnostics
			command.termReport = &diagnostics
			result, err := execute(command, ctx, stdout, paths, open)
			diagnostics.report(stderr)
			return reportPipeline(stderr, result, err)
		}
		return writeOutput(stdout, stderr, help, nil)
	}
	if len(args) != 1 {
		return reportFailure(stderr, ExitUsage, "unexpected arguments; use --help")
	}
	var result string
	switch args[0] {
	case "help", "-h", "--help":
		result = usage
	default:
		// Do not echo user-supplied text into ordinary diagnostics.
		if strings.HasPrefix(args[0], "-") {
			return reportFailure(stderr, ExitUsage, "unknown option; use --help")
		}
		return reportFailure(stderr, ExitUsage, "unknown command; use --help")
	}
	return writeOutput(stdout, stderr, result, nil)
}

func reportPipeline(stderr io.Writer, result localize.Result, err error) int {
	if err == nil {
		return ExitOK
	}
	message := "pipeline failed"
	var failure *localize.Error
	if errors.As(err, &failure) {
		message = failure.Error()
		switch {
		case errors.Is(err, glossary.ErrConflict):
			message += ": conflicting terminology"
		case errors.Is(err, dictionary.ErrAmbiguousTranslation):
			message += ": ambiguous dictionary translations"
		case errors.Is(err, errTerms):
			message += ": check glossary, dictionary and pinned decisions"
		}
		if errors.Is(err, errUnconfirmed) {
			message += ": context pack contains unconfirmed records"
		}
		if errors.Is(err, errUnsupportedContext) {
			message += ": selected model does not support translation context"
		}
	}
	message += fmt.Sprintf("; TMCommitted=%t", result.TMCommitted)
	if result.Publication.State != "" {
		message += fmt.Sprintf("; publication=%s", result.Publication.State)
	}
	var recovery *publication.RecoveryError
	if errors.As(err, &recovery) {
		message += fmt.Sprintf("; recovery reason=%s state=%s record=%s output=%s backup=%s", recovery.Reason,
			recovery.Result.State, recovery.Result.RecordPath, recovery.Result.OutputPath, recovery.Result.BackupPath)
	}
	if result.BytesWritten > 0 {
		message += fmt.Sprintf("; stdout bytes=%d cannot be retracted", result.BytesWritten)
	}
	_, _ = fmt.Fprintf(stderr, "yakuori: %s\n", message)
	return ExitFailure
}

type translationCommand struct {
	action, format, sourceLanguage, targetLanguage, backend string
	openaiModel                                             string
	contextOptions                                          translationContext
	terms                                                   translationTerms
	termReport                                              *termDiagnostics
	reviewTemplate                                          bool
	reviewedPath                                            string
	scope                                                   tm.Scope
	options                                                 publication.Options
}

func isLocalBackend(backend string) bool {
	switch backend {
	case "cpu", "cuda", "webgpu", "rocm":
		return true
	default:
		return false
	}
}

func parseTranslation(action string, args []string) (translationCommand, string, error) {
	command := translationCommand{action: action, format: "text"}
	var output string
	var replaceOutput, inPlace bool
	var outputSpecified, replaceSpecified, inPlaceSpecified bool
	var help strings.Builder
	flags := flag.NewFlagSet(action, flag.ContinueOnError)
	flags.SetOutput(&help)
	flags.StringVar(&command.sourceLanguage, "source-language", "", "required source language")
	flags.StringVar(&command.targetLanguage, "target-language", "", "required target language")
	flags.StringVar(&command.scope.GameNamespace, "game", "", "required game namespace")
	flags.StringVar(&command.scope.ArtifactNamespace, "artifact", "", "required artifact namespace")
	command.contextOptions.flags(flags)
	command.terms.flags(flags)
	flags.StringVar(&command.backend, "backend", "cpu", "cpu, cuda, webgpu, rocm or openai")
	flags.StringVar(&command.openaiModel, "openai-model", "", "pinned OpenAI model snapshot (required for openai)")
	if action == "localize" {
		flags.BoolVar(&command.reviewTemplate, "review-template", false, "write a private review template instead of translating (new output only)")
		flags.Func("reviewed", "validate and import a complete external review (new output only)", func(s string) error {
			if s == "" || s == "-" || command.reviewedPath != "" {
				return errInvalidLocalizeArguments
			}
			command.reviewedPath = s
			return nil
		})
		flags.StringVar(&command.format, "format", "", "required format: text, generic-json, or w3strings (binary Witcher 3 table)")
		flags.StringVar(&output, "output", "", "write the result to OUT")
		flags.BoolVar(&replaceOutput, "replace-output", false, "replace OUT atomically when it exists")
		flags.BoolVar(&inPlace, "in-place", false, "replace SOURCE while retaining an original backup")
	}
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "Usage: yakuori %s [options] SOURCE\n", action)
		if action == "localize" {
			fmt.Fprintln(flags.Output(), "Flags precede SOURCE; stdin is unsupported.")
			fmt.Fprintln(flags.Output(), "--format text: SOURCE must be a regular UTF-8 text file.")
			fmt.Fprintln(flags.Output(), "--format generic-json: SOURCE must be Generic JSON v1 matching the declared languages and scope.")
			fmt.Fprintln(flags.Output(), "Yakuori verifies and publishes the translated JSON with translations matched by ID.")
			fmt.Fprintln(flags.Output(), "The external tool rebuilds and validates the game files. Failures in those steps leave committed TM entries in place.")
			fmt.Fprintln(flags.Output(), "--format w3strings: SOURCE must be a binary Witcher 3 w3strings table with --source-language en|ja and --target-language ja.")
		} else {
			fmt.Fprintln(flags.Output(), "Flags precede SOURCE. SOURCE must be a regular UTF-8 text file; stdin is unsupported.")
		}
		fmt.Fprintln(flags.Output(), "\nOptions:")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return command, help.String(), nil
		}
		return command, "", errInvalidLocalizeArguments
	}
	if flags.NArg() != 1 || flags.Arg(0) == "" || flags.Arg(0) == "-" ||
		command.sourceLanguage == "" || command.targetLanguage == "" ||
		command.scope.GameNamespace == "" || command.scope.ArtifactNamespace == "" ||
		!isLocalBackend(command.backend) && command.backend != "openai" || (command.backend == "openai") != (command.openaiModel != "") {
		return command, "", errInvalidLocalizeArguments
	}
	if !command.contextOptions.valid(command.backend) || !command.terms.valid(command.backend) {
		return command, "", errInvalidLocalizeArguments
	}
	if action == "localize" && command.format != "text" && command.format != "generic-json" && command.format != "w3strings" {
		return command, "", errInvalidLocalizeArguments
	}
	if command.format == "w3strings" && (command.sourceLanguage != "en" && command.sourceLanguage != "ja" || command.targetLanguage != "ja") {
		return command, "", errInvalidLocalizeArguments
	}
	command.options.Source = flags.Arg(0)
	if action == "translate" {
		return command, "", nil
	}
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "output":
			outputSpecified = true
		case "replace-output":
			replaceSpecified = true
		case "in-place":
			inPlaceSpecified = true
		}
	})
	if command.reviewTemplate || command.reviewedPath != "" {
		if command.reviewTemplate && command.reviewedPath != "" || !isLocalBackend(command.backend) || inPlaceSpecified || replaceSpecified {
			return command, "", errInvalidLocalizeArguments
		}
	}
	if inPlaceSpecified && (outputSpecified || replaceSpecified) {
		return command, "", errInvalidLocalizeArguments
	}
	if replaceSpecified && !outputSpecified {
		return command, "", errInvalidLocalizeArguments
	}
	if inPlace {
		source := flags.Arg(0)
		command.options = publication.Options{Source: source, Output: source, Mode: publication.InPlace}
		return command, "", nil
	}
	if !outputSpecified || output == "" {
		return command, "", errInvalidLocalizeArguments
	}
	source := flags.Arg(0)
	sourceAbs, err := filepath.Abs(source)
	if err != nil {
		return command, "", errInvalidLocalizeArguments
	}
	outputAbs, err := filepath.Abs(output)
	if err != nil {
		return command, "", errInvalidLocalizeArguments
	}
	if sourceAbs == outputAbs {
		return command, "", errSameLocalizePath
	}
	mode := publication.Create
	if replaceOutput {
		mode = publication.Replace
	}
	command.options = publication.Options{Source: source, Output: output, Mode: mode}
	return command, "", nil
}
