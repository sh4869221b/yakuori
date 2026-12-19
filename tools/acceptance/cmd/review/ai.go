//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/sh4869221b/yakuori/tools/acceptance"
)

func readAIInput(path string) ([]byte, error) {
	const limit = 16 << 20
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.New("cannot open AI review input")
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("expected regular AI review input")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(raw) > limit {
		return nil, errors.New("bad or oversized AI review input")
	}
	return raw, nil
}

func runAI(command string, m acceptance.Manifest, c acceptance.Criteria, root, runFile, sheet string) error {
	raw, err := readAIInput(runFile)
	if err != nil {
		return err
	}
	expected, err := acceptance.GenerateAIReview(m, c, raw, root, filepath.Dir(runFile))
	if err != nil {
		return err
	}
	if command == "generate-ai" {
		return writePrivate(sheet, expected)
	}
	data, err := readAIInput(sheet)
	if err != nil {
		return err
	}
	var got acceptance.AIReview
	if err = jsonv2.Unmarshal(data, &got, jsonv2.RejectUnknownMembers(true)); err != nil {
		return errors.New("invalid private AI review JSON")
	}
	// Reject omitted members and null strings, including in empty source rows.
	encoded, err := json.Marshal(got)
	left, right := jsontext.Value(data), jsontext.Value(encoded)
	if err != nil || left.Canonicalize() != nil || right.Canonicalize() != nil || !bytes.Equal(left, right) {
		return errors.New("incomplete private AI review JSON")
	}
	summary, err := acceptance.SummarizeAIReview(expected, got)
	if err != nil {
		return err
	}
	return printSummary(summary)
}
