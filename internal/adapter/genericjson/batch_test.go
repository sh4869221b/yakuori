package genericjson

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sh4869221b/yakuori/internal/config"
)

func envelope(t *testing.T, rows ...jsonUnit) []byte {
	t.Helper()
	raw, err := compactJSON(jsonDocument{
		Schema: schemaName, Version: version, SourceLanguage: "en", TargetLanguage: "ja", Scope: jsonScope{Game: "sample", Artifact: "table"}, Units: rows})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestBatchPlan(t *testing.T) {
	rows := make([]jsonUnit, 45)
	for i := range rows {
		rows[i] = jsonUnit{ID: fmt.Sprint(i), Source: "Open <a>", Context: map[string]string{"speaker": "guard"},
			Protection: []jsonSpan{{Start: 5, End: 8, Kind: "placeholder"}}}
	}
	rows[3] = jsonUnit{ID: "3", Source: ""}
	raw := envelope(t, rows...)
	plan, err := PlanBatches(t.Context(), raw, DefaultReserve)
	if err != nil {
		t.Fatal(err)
	}
	again, err := PlanBatches(t.Context(), raw, DefaultReserve)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(plan)
	b, _ := json.Marshal(again)
	if !bytes.Equal(a, b) || plan.OriginalSHA256 != digest(raw) || len(plan.Batches) < 2 || bytes.Contains(a, []byte("Open")) {
		t.Fatal("unstable or leaking plan")
	}
	at := 0
	for i, b := range plan.Batches {
		in := b.Input()
		if b.InputSHA256 != digest(in) || b.Number != i+1 || b.InputBytes != len(in) || b.EstimatedOutputBytes > 1495 || b.SourceBytes > 1036 {
			t.Fatalf("part %d", i)
		}
		doc, err := parse(in, config.DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		if doc.metadata.GameNamespace != "sample" || doc.metadata.ArtifactNamespace != "table" || len(doc.units) != len(b.Units) {
			t.Fatal("scope/count")
		}
		translated := doc.sourceDocument()
		for j, u := range b.Units {
			r := rows[at]
			if u.ID != r.ID || u.SourceSHA256 != digest([]byte(r.Source)) || r.Source != doc.units[j].source || doc.units[j].id != u.ID {
				t.Fatal("identity")
			}
			v := strings.Repeat("x", DefaultReserve-3) + "<a>"
			if r.Source == "" {
				v = ""
			}
			translated.Units[j].Translation = &v
			at++
		}
		out, _ := compactJSON(translated)
		if len(out) != b.EstimatedOutputBytes || b.CheckOutput(out) != nil {
			t.Fatalf("estimate %d != %d", b.EstimatedOutputBytes, len(out))
		}
		if b.CheckOutput(in) == nil || b.CheckOutput(bytes.Replace(out, []byte("guard"), []byte("other"), 1)) == nil {
			t.Fatal("invalid output accepted")
		}
		in[0] = '?'
		if b.Input()[0] != '{' {
			t.Fatal("input alias")
		}
	}
	if at != len(rows) {
		t.Fatal("lost unit")
	}
}

func TestBatchBoundaries(t *testing.T) {
	ctx := t.Context()
	unitA := jsonUnit{ID: "a", Source: strings.Repeat("a", 980)}
	raw := envelope(t, unitA)
	out := strings.Repeat("b", 1495-len(raw)-len(`,"translation":""`))
	p, err := PlanBatches(ctx, raw, len(out))
	if err != nil || p.Batches[0].EstimatedOutputBytes != 1495 {
		t.Fatalf("exact size: %v", err)
	}
	if q, err := PlanBatches(ctx, raw, len(out)+1); !errors.Is(err, ErrBatchSize) || q != nil {
		t.Fatal("oversized reservation")
	}
	unitA.Translation = &out
	if err := p.Batches[0].CheckOutput(envelope(t, unitA)); err != nil {
		t.Fatal(err)
	}
	out += "x"
	if err := p.Batches[0].CheckOutput(envelope(t, unitA)); !errors.Is(err, config.ErrLimitExceeded) {
		t.Fatal("actual output overflow")
	}
	if q, err := PlanBatches(ctx, envelope(t, unitA), 1); err == nil || q != nil {
		t.Fatal("input translation accepted")
	}
	unitA.Translation = nil
	for _, n := range []int{55, 56, 57} {
		raw := envelope(t, unitA, jsonUnit{ID: "b", Source: strings.Repeat("b", n)})
		p, err := PlanBatches(ctx, raw, 1)
		if err != nil || (len(p.Batches) == 1) != (n <= 56) {
			t.Fatalf("source bytes %d: %v", 980+n, err)
		}
	}
	for _, n := range []int{PlanBytes - 1, PlanBytes, PlanBytes + 1} {
		data := append(bytes.Clone(raw), bytes.Repeat([]byte(" "), n-len(raw))...)
		p, err := PlanBatches(ctx, data, 1)
		if (err == nil) != (n <= PlanBytes) || (p == nil) != (n > PlanBytes) {
			t.Fatalf("envelope %d: %v", n, err)
		}
	}
	for _, n := range []int{PlanUnits, PlanUnits + 1} {
		rows := make([]jsonUnit, n)
		for i := range rows {
			rows[i].ID = fmt.Sprint(i)
		}
		p, err := PlanBatches(ctx, envelope(t, rows...), 1)
		if (err == nil) != (n <= PlanUnits) || (p == nil) != (n > PlanUnits) {
			t.Fatalf("rows %d: %v", n, err)
		}
	}
}

func TestBatchFailureReturnsNoPlan(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if p, err := PlanBatches(ctx, nil, 1); !errors.Is(err, context.Canceled) || p != nil {
		t.Fatal("cancellation")
	}
	first := jsonUnit{ID: "first", Source: "text"}
	for _, last := range []jsonUnit{
		first,
		{ID: "long", Source: strings.Repeat("x", 981)},
		{ID: "extra", Source: strings.Repeat("\n", 820)},
		{ID: "bad", Source: "é", Protection: []jsonSpan{{Start: 0, End: 1, Kind: "placeholder"}}},
	} {
		if p, err := PlanBatches(t.Context(), envelope(t, first, last), 128); err == nil || p != nil {
			t.Fatalf("accepted bad input %s", last.ID)
		}
	}
}
