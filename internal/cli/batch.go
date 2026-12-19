package cli

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/sh4869221b/yakuori/internal/adapter/genericjson"
	"github.com/sh4869221b/yakuori/internal/config"
)

const batchUsage = `Usage: yakuori batch plan [--reserve-bytes N] SOURCE

Read one untranslated Generic JSON v1 envelope (up to 262144 bytes, 4096 units).
Print a private ordered manifest to stdout, without opening a model or TM.
Reserve 1..980 encoded translation bytes per nonempty unit (default 128).
Each input and actual output must still fit 1495 bytes.

Usage: yakuori batch run|resume|verify --work-dir DIR --backend BACKEND --output FILE [options] SOURCE

Use the source's languages and scope and the selected local model.
Choose cpu, cuda, webgpu or rocm. No remote backend or implicit retry.
Use a new private work directory for run. The final file must be new.
Repeat --reserve-bytes N and --glossary FILE with the same settings.
Use --progress on run or resume to print completed batch counts to stderr.
Resume verifies prior batches. Pass --retry-failed NUMBER on resume only
for the single failed, canceled or interrupted batch (numbered from 1).
Verify checks recorded progress and any published result without generation.
The output is one complete translated Generic JSON v1 document.
`

func runBatch(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if (len(args) == 1 && args[0] == "--help") || (len(args) == 2 && args[0] == "plan" && args[1] == "--help") {
		return writeOutput(stdout, stderr, batchUsage, nil)
	}
	flags := flag.NewFlagSet("batch plan", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	reserve := flags.Int("reserve-bytes", genericjson.DefaultReserve, "")
	limits := config.DefaultLimits()
	if len(args) == 0 || args[0] != "plan" || flags.Parse(args[1:]) != nil || flags.NArg() != 1 || *reserve < 1 || *reserve > limits.UnitTextBytes {
		return reportFailure(stderr, ExitUsage, "invalid batch arguments, use batch --help")
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	limits.ArtifactBytes = genericjson.PlanBytes
	raw, err := readTranslationInput(flags.Arg(0), limits)
	if err != nil {
		return reportFailure(stderr, ExitFailure, "cannot read bounded batch source")
	}
	plan, err := genericjson.PlanBatches(ctx, raw, *reserve)
	if err != nil {
		return reportFailure(stderr, ExitFailure, "cannot plan batches, check input and output reservation")
	}
	data, err := json.Marshal(plan)
	if err != nil || ctx.Err() != nil {
		return reportFailure(stderr, ExitFailure, "batch planning failed")
	}
	return writeOutput(stdout, stderr, string(data)+"\n", nil)
}
