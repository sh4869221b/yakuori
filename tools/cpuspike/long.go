package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sh4869221b/yakuori/internal/inference/native/model"
	"github.com/sh4869221b/yakuori/internal/inference/native/tokenizer"
)

// longProbe is an opt-in synthetic capacity experiment, never a translation gate.
func longProbe(path string, target int, mode string, requestTimeout time.Duration) (err error) {
	if target < 32 || target > 32766 || (mode != "stop" && mode != "deadline") {
		return fmt.Errorf("target must be 32..32766; mode stop or deadline")
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "CGO_ENABLED" && setting.Value != "0" {
				return fmt.Errorf("probe must be built with CGO_ENABLED=0")
			}
		}
	}
	if runtime.GOOS != "linux" {
		return fmt.Errorf("Linux-only experiment")
	}
	if err := verifyModel(path); err != nil {
		return err
	}
	start := time.Now()
	w, err := model.Load(context.Background(), path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, w.Close()) }()
	c := w.Config
	if c.MaxPositions != 32768 || c.ModelType != "qwen2" {
		return fmt.Errorf("unexpected fixture model/context: %s/%d", c.ModelType, c.MaxPositions)
	}
	load := time.Since(start)
	tok, err := tokenizer.LoadGGUF(path)
	if err != nil {
		return err
	}
	// Repeated ordinary text is a synthetic workload, not a quality benchmark.
	// Count the complete rendered text. Never truncate token IDs or cut the template.
	_, baseSpans := renderChatML(" hello\nReply with only Hello.")
	base, err := tok.EncodeSegments(baseSpans, false)
	if err != nil {
		return err
	}
	if target < len(base) {
		return fmt.Errorf("target below template size")
	}
	rendered, spans := renderChatML(strings.Repeat(" hello", target-len(base)+1) + "\nReply with only Hello.")
	ids, err := tok.EncodeSegments(spans, false)
	if err != nil {
		return err
	}
	again, err := tok.EncodeSegments(spans, false)
	if err != nil {
		return err
	}
	if len(ids) != target || !slices.Equal(ids, again) || !withinContext(len(ids), 2, c.MaxPositions) {
		return fmt.Errorf("exact token/admission mismatch: got %d want %d", len(ids), target)
	}
	stop, ok := tok.TokenID("<|im_end|>")
	if !ok {
		return fmt.Errorf("missing stop")
	}
	hello, ok := tok.TokenID("Hello")
	if !ok {
		return fmt.Errorf("missing Hello")
	}
	forward := forcedLogits{Forwarder: model.NewCPU(w), token: hello, stop: stop, stopAfter: 1, promptLen: len(ids)}
	limit := requestTimeout
	if mode == "deadline" {
		limit = 100 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	genStart := time.Now()
	o := observe(forward, tok, ctx, ids, 2, []int{stop}, "long_"+mode, nil)
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return err
	}
	encoded, _ := json.Marshal(ids)
	record := map[string]any{
		"go": runtime.Version(), "platform": runtime.GOOS + "/" + runtime.GOARCH,
		"gomaxprocs": runtime.GOMAXPROCS(0), "model_sha256": modelDigest,
		"model_shape": map[string]int{
			"layers": len(w.Layers), "hidden": c.Hidden, "heads": c.Heads, "kv_heads": c.KVHeads,
			"head_dim_derived": c.HeadDim, "intermediate": c.Intermediate, "max_positions": c.MaxPositions,
		},
		"compute_quant": fixtureQuant, "template": fixtureTemplate,
		"prompt_tokens": len(ids), "prompt_token_ids_sha256": fmt.Sprintf("%x", sha256.Sum256(encoded)),
		"rendered_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(rendered))), "load_ms": load.Milliseconds(),
		"peak_rss_kib": usage.Maxrss, "request_deadline_ms": limit.Milliseconds(), "observation": o,
		"deadline_overrun_ms": max(int64(0), time.Since(genStart).Milliseconds()-limit.Milliseconds()),
		"cpu_fast_attention":  "off", "fused_attention": "off",
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(record); err != nil {
		return err
	}
	if mode == "stop" && (o.Finish != "Stop" || len(o.Tokens) != 1 || o.Text != "Hello") {
		return fmt.Errorf("long stop failed: %+v", o)
	}
	if mode == "deadline" && (o.Finish != "Timeout" || len(o.Tokens) != 0 || o.Error == "") {
		return fmt.Errorf("long deadline failed: %+v", o)
	}
	return nil
}

func longMain(args []string) int {
	if len(args) < 3 {
		fmt.Fprintln(os.Stderr, "long mode: model target-tokens stop|deadline [--request-timeout=5m]")
		return 2
	}
	flags := flag.NewFlagSet("long", flag.ContinueOnError)
	requestTimeout := flags.Duration("request-timeout", 5*time.Minute, "normal request timeout")
	if err := flags.Parse(args[3:]); err != nil {
		return 2
	}
	if *requestTimeout <= 0 || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "request timeout must be positive; unexpected positional arguments are not allowed")
		return 2
	}
	n, err := strconv.Atoi(args[1])
	if err == nil {
		err = longProbe(args[0], n, args[2], *requestTimeout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
