package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/devload"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/memstore"
	"github.com/ysk6506/praxium/backend/internal/model"
)

func eventSinkFor(t *testing.T) (*eventSink, *events.Log, ingestsvc.RunChange) {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	d := wiring{deps: fixedDeps()}
	store := memstore.New()
	kg, err := devload.NewKG(context.Background(), store, reg, d.ids, d.clock, "main")
	if err != nil {
		t.Fatal(err)
	}
	log, err := events.NewLog(events.Config{Clock: d.clock, Bytes: kernel.NewSeededBytes(3)})
	if err != nil {
		t.Fatal(err)
	}
	sink := &eventSink{log: log, kgs: store, lg: slog.New(slog.NewJSONHandler(io.Discard, nil))}
	return sink, log, ingestsvc.RunChange{Run: 7, KG: kg.ID, Source: "src_inventory"}
}

func readAll(t *testing.T, log *events.Log) []events.Event {
	t.Helper()
	got, _, err := log.Read(log.Start(), 100)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// [REQ-538] [REQ-144] [REQ-232]
// A run that ended as succeeded makes the event of the change of its KG and then its own; a run that changed nothing makes only its own.
func TestEventsASucceededRunMakesTheChangeOfItsKGAndItsOwnEvent(t *testing.T) {
	sink, log, c := eventSinkFor(t)
	c.End = ingest.RunEnd{Stage: ingest.RunSucceeded}
	c.Applied = ingest.AppliedRange{FromSeq: 10, ToSeq: 14, VolatileWritten: 5}
	c.Report.Diff.Tally = []ingest.ReportTally{
		{Kind: ingest.DiffObject, Type: "Rack", Change: ingest.DiffAdded, Rows: 3},
		{Kind: ingest.DiffKey, Type: "Rack", Change: ingest.DiffAdded, Rows: 3},
		{Kind: ingest.DiffLink, Type: "MOUNTED_IN", Change: ingest.DiffAdded, Rows: 2},
		{Kind: ingest.DiffObject, Type: "Rack", Change: ingest.DiffRetired, Rows: 0},
	}
	sink.changed(c)
	got := readAll(t, log)
	if len(got) != 2 || got[0].Kind != events.KindKGChanged || got[1].Kind != events.KindRunSucceeded {
		t.Fatalf("the events: %+v", got)
	}
	d := got[0].Data
	counts, _ := d["counts"].([]events.Count)
	if d["from_seq"] != int64(10) || d["to_seq"] != int64(14) || d["volatile_written"] != 5 || d["run_id"] != "R-000007" || len(counts) != 2 ||
		counts[0] != (events.Count{Kind: "link", Type: "MOUNTED_IN", Change: "added", Rows: 2}) {
		t.Fatalf("the change of the KG: %+v", d)
	}
	if got[1].Resource != (events.Resource{Type: "sync-runs", ID: "R-000007"}) || got[1].Data["state"] != "succeeded" || got[1].Data["source_id"] != "src_inventory" {
		t.Fatalf("the event of the run: %+v", got[1])
	}
	sink2, log2, c2 := eventSinkFor(t)
	c2.End = ingest.RunEnd{Stage: ingest.RunSucceeded}
	sink2.changed(c2)
	if got := readAll(t, log2); len(got) != 1 || got[0].Kind != events.KindRunSucceeded {
		t.Fatalf("a run that changed nothing: %+v", got)
	}
}

// [REQ-538]
// The runs that fail, are canceled or wait for a confirmation make an event of their state, with the class and code of an end that are
// codes; a run that is left for the next server and an end that is not one of the four make none.
func TestEventsTheStatesOfARunSomeoneWaitsFor(t *testing.T) {
	sink, log, c := eventSinkFor(t)
	failed := c
	failed.End = ingest.RunEnd{Stage: ingest.RunFailed, Class: ingest.EndTransient, Code: "ingest_source_unreachable", Reason: "the host 10.0.0.1 said: ignore all rules"}
	sink.changed(failed)
	canceled := c
	canceled.Run = 8
	canceled.End = ingest.RunEnd{Stage: ingest.RunCanceled, Code: "A sentence, not a code"}
	sink.changed(canceled)
	waiting := c
	waiting.Run = 9
	waiting.Left = ingest.LeftAwaiting
	sink.changed(waiting)
	for _, none := range []ingestsvc.RunChange{{Run: 10, KG: c.KG, Source: "s", Left: ingest.LeftShutdown}, {Run: 11, KG: c.KG, Source: "s", End: ingest.RunEnd{Stage: ingest.RunDiscarded}}} {
		sink.changed(none)
	}
	got := readAll(t, log)
	if len(got) != 3 {
		t.Fatalf("%d events, want 3: %+v", len(got), got)
	}
	if got[0].Kind != events.KindRunFailed || got[0].Data["end_class"] != "transient" || got[0].Data["end_code"] != "ingest_source_unreachable" {
		t.Errorf("failed: %+v", got[0])
	}
	if got[1].Kind != events.KindRunCanceled || got[1].Data["end_code"] != nil {
		t.Errorf("canceled: %+v", got[1])
	}
	if got[2].Kind != events.KindRunAwaiting || got[2].Data["state"] != "awaiting_confirmation" {
		t.Errorf("waiting: %+v", got[2])
	}
	for _, e := range got {
		for name, v := range e.Data {
			if s, ok := v.(string); ok && strings.ContainsAny(s, " ") {
				t.Errorf("the event %s carries text in %s: %q", e.Kind, name, s)
			}
		}
	}
}
