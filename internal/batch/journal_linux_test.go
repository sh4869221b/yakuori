//go:build linux

package batch

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sh4869221b/yakuori/internal/adapter/genericjson"
)

func headerForTest(t *testing.T) header {
	t.Helper()
	raw := []byte(`{"schema":"yakuori.generic-json","version":1,"source_language":"en","target_language":"ja","scope":{"game_namespace":"game","artifact_namespace":"art"},"units":[{"id":"1","source":"private"}]}`)
	plan, err := genericjson.PlanBatches(context.Background(), raw, genericjson.DefaultReserve)
	if err != nil {
		t.Fatal(err)
	}
	return header{Schema: "yakuori.batch-run/v1", Plan: plan, Model: "model", Backend: "cpu", ModelSHA256: digest([]byte("m")), Profile: digest([]byte("p")), Destination: digest([]byte("destination"))}
}

func TestManifestDeterministicReplay(t *testing.T) {
	h := headerForTest(t)
	root := t.TempDir()
	path := filepath.Join(root, "job")
	j, err := openJournal(path, h, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = openJournal(path, h, false, true); !errors.Is(err, ErrWork) {
		t.Fatal("allowed concurrent operation")
	}
	var initial = bytes.Clone(j.raw)
	interrupted := event{State: running, Number: 1, Attempt: 1}
	if err = j.append(interrupted); err != nil {
		t.Fatal(err)
	}
	if err = j.close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJournal(path, h, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if j.current != interrupted || len(j.complete) != 0 {
		t.Fatal("lost interrupted attempt")
	}
	pin := digest([]byte("checked"))
	events := []event{
		{State: running, Number: 1, Attempt: 2},
		{State: failed, Number: 1, Attempt: 2, Committed: true},
		{State: running, Number: 1, Attempt: 3},
		{State: done, Number: 1, Attempt: 3, Output: pin, Committed: true},
		{State: ready, Output: pin},
		{State: published, Output: pin},
	}
	for _, e := range events {
		if err = j.append(e); err != nil {
			t.Fatal(err)
		}
	}
	raw := bytes.Clone(j.raw)
	if err = j.close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJournal(path, h, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(j.complete) != 1 || j.final.State != published || j.complete[0].Attempt != 3 || bytes.Contains(j.raw, []byte("private")) {
		t.Fatal("bad replay")
	}
	if err = j.close(); err != nil {
		t.Fatal(err)
	}
	copy, err := openJournal(filepath.Join(root, "copy"), h, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer copy.close()
	if !bytes.Equal(initial, copy.raw) {
		t.Fatal("same plan produced different bytes")
	}
	for _, e := range append([]event{interrupted}, events...) {
		if err := copy.append(e); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(raw, copy.raw) {
		t.Fatal("same transitions produced different bytes")
	}
	for _, bad := range [][]byte{
		raw[:len(raw)-1],
		append(bytes.Clone(raw), []byte("{}\n")...),
		bytes.Replace(raw, []byte("cpu"), []byte("gpu"), 1),
		bytes.Replace(raw, []byte("failed"), []byte("canceled"), 1),
		bytes.Replace(raw, []byte(pin), []byte(strings.Repeat("a", 64)), 1),
		bytes.Replace(raw, []byte(`"batch":1`), []byte(`"batch":1,"batch":1`), 1),
	} {
		if bytes.Equal(raw, bad) {
			t.Fatal("unchanged test input")
		}
		if err = os.WriteFile(filepath.Join(path, manifestName), bad, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = openJournal(path, h, false, true); !errors.Is(err, ErrManifest) {
			t.Fatal("damaged manifest accepted")
		}
	}
}

func TestProgressRejectsOutOfOrderEvents(t *testing.T) {
	pin := digest(nil)
	p := progress{total: 2}
	check := func(ok bool, e event) {
		t.Helper()
		if err := p.apply(e); (err == nil) != ok {
			t.Fatalf("accepted=%v for %+v", err == nil, e)
		}
	}
	check(false, event{State: running, Number: 2, Attempt: 1})
	check(false, event{State: done, Number: 1, Attempt: 1, Committed: true, Output: pin})
	check(true, event{State: running, Number: 1, Attempt: 1})
	check(false, event{State: done, Number: 1, Attempt: 1, Output: pin})
	check(false, event{State: done, Number: 1, Attempt: 1, Committed: true, Output: "short"})
	check(true, event{State: canceled, Number: 1, Attempt: 1})
	check(false, event{State: running, Number: 1, Attempt: 1})
	check(true, event{State: running, Number: 1, Attempt: 2})
	check(true, event{State: done, Number: 1, Attempt: 2, Committed: true, Output: pin})
	check(false, event{State: ready, Output: pin})
	check(true, event{State: running, Number: 2, Attempt: 1})
	check(true, event{State: done, Number: 2, Attempt: 1, Committed: true, Output: pin})
	check(false, event{State: published, Output: pin})
	check(true, event{State: ready, Output: pin})
	check(false, event{State: published, Output: digest([]byte("changed"))})
	check(true, event{State: published, Output: pin})
	check(false, event{State: published, Output: pin})
}

func TestManifestPrivateWorkspace(t *testing.T) {
	root := t.TempDir()
	h := headerForTest(t)
	real := filepath.Join(root, "real")
	j, err := openJournal(real, h, true, false)
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Clone(j.raw)
	if err = j.close(); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err = os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err = openJournal(link, h, false, true); err == nil {
		t.Fatal("workspace symlink accepted")
	}
	if _, err = openJournal(filepath.Join(link, "new"), h, true, false); err == nil {
		t.Fatal("symlink parent accepted")
	}
	if _, err = openJournal(real, h, true, false); err == nil {
		t.Fatal("overwrote workspace")
	}
	file := filepath.Join(real, manifestName)
	if err = os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = openJournal(real, h, false, true); err == nil {
		t.Fatal("broad permissions accepted")
	}
	if err = os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Link(file, filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	if _, err = openJournal(real, h, false, false); err == nil {
		t.Fatal("hard linked manifest accepted")
	}
	if raw, err := os.ReadFile(file); err != nil || !bytes.Equal(raw, data) {
		t.Fatal("manifest was modified")
	}
}
