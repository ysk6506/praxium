package main

import (
	"context"
	"log/slog"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The events of the runs (ADR-0184): what the service of the runs tells when a run comes to a state someone waits for becomes events of the
// log the routes of events read. A run that ended as succeeded first makes the event of the change of its KG (what the apply moved: the
// change numbers, the rows by type, the volatile values written), then its own event, so that a reader that has the event of the run can
// read the KG as the run left it. The events carry ids, codes and numbers and nothing a source gave (REQ-535).

// eventSink turns the runs of the service into events.
type eventSink struct {
	log *events.Log
	kgs graph.Store
	lg  *slog.Logger
	// reg is the model the server holds now, which the types of the changed objects are named by; nil tells no change of objects.
	reg func() *model.Registry
	// progress holds what the events of progress of a run need (eventnotes.go); the zero value tells every page.
	progress progressGate
}

// toldWait is how long the sink may take to read the KG it names.
const toldWait = 5 * time.Second

// changed is ingestsvc.Config.Changed.
func (e *eventSink) changed(c ingestsvc.RunChange) {
	kind, state := runEventKind(c)
	if kind == "" {
		return
	}
	kg := c.KG.String()
	e.progress.forget(c.Run)
	if c.End.Stage == ingest.RunSucceeded && c.Chunks == 0 { // the chunks of an open run of a stream were told as they were taken in (ADR-0228)
		e.kgChanged(c, kg)
	}
	data := map[string]any{"run_id": kernel.RunRef(c.Run), "source_id": c.Source, "state": state, "kg": kg}
	if c.End.Stage == ingest.RunFailed && c.End.Class != "" {
		data["end_class"] = string(c.End.Class)
	}
	if (c.End.Stage == ingest.RunFailed || c.End.Stage == ingest.RunCanceled) && events.ValidCode(c.End.Code) {
		data["end_code"] = c.End.Code
	}
	e.append(kind, events.Resource{Type: "sync-runs", ID: kernel.RunRef(c.Run)}, kg, data)
}

// chunk is ingestsvc.Config.Chunk: a run of events was taken into the open run of its stream, and what it changed in the KG is told as a run of any other kind
// tells it, with no run number (the run is gone, ADR-0228).
func (e *eventSink) chunk(c ingestsvc.RunChange) {
	if c.End.Stage == ingest.RunSucceeded {
		e.kgChanged(c, c.KG.String())
	}
}

// runEventKind is the kind of event of a run that came to a state, and the state, or "" for a run that is no event.
func runEventKind(c ingestsvc.RunChange) (kind, state string) {
	switch {
	case c.End.Stage == ingest.RunSucceeded:
		return events.KindRunSucceeded, events.StateSucceeded
	case c.End.Stage == ingest.RunFailed:
		return events.KindRunFailed, events.StateFailed
	case c.End.Stage == ingest.RunCanceled:
		return events.KindRunCanceled, events.StateCanceled
	case c.End.Stage == "" && c.Left == ingest.LeftAwaiting:
		return events.KindRunAwaiting, events.StateAwaiting
	}
	return "", ""
}

// kgChanged makes the event of the change of the KG a run made, when it made one.
func (e *eventSink) kgChanged(c ingestsvc.RunChange, kg string) {
	counts := countsOf(c.Report)
	moved := c.Applied.ToSeq > c.Applied.FromSeq
	if len(counts) == 0 && !moved && c.Applied.VolatileWritten == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), toldWait)
	defer cancel()
	info, err := e.kgs.GetKG(ctx, kg)
	if err != nil {
		e.lg.Warn("praxium could not read a KG to tell of its change", slog.String("kg", kg), slog.String("error", err.Error()))
		return
	}
	data := map[string]any{"generation": info.Generation}
	if c.Run != 0 { // a chunk of an open run of a stream is no run of the record
		data["run_id"] = kernel.RunRef(c.Run)
	}
	if moved {
		data["from_seq"], data["to_seq"] = c.Applied.FromSeq, c.Applied.ToSeq
	}
	if c.Applied.VolatileWritten > 0 {
		data["volatile_written"] = c.Applied.VolatileWritten
	}
	if len(counts) > 0 {
		data["counts"] = counts
	}
	e.append(events.KindKGChanged, events.Resource{Type: "kgs", ID: kg}, kg, data)
	e.objectsChanged(ctx, c, kg, info)
}

// countsOf is the rows of the difference of a run by kind, type and change: the objects and the links, as the report names the types.
func countsOf(r ingest.RunReport) []events.Count {
	var out []events.Count
	for _, t := range r.Diff.Tally {
		if (t.Kind == ingest.DiffObject || t.Kind == ingest.DiffLink) && t.Rows > 0 {
			out = append(out, events.Count{Kind: t.Kind, Type: t.Type, Change: t.Change, Rows: t.Rows})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Type < out[j].Type
	})
	return out
}

func (e *eventSink) append(kind string, res events.Resource, kg string, data map[string]any) {
	if _, err := e.log.Append(kind, res, kg, data); err != nil {
		e.lg.Warn("praxium made no event", slog.String("kind", kind), slog.String("error", err.Error()))
	}
}
