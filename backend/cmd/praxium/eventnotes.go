package main

import (
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The events of what a run is doing and of the versions a KG seals (ADR-0224). The end of a run is told by eventsink.go; here are its start, the stages it comes
// to, how far its receiving has got and the sealing of a version. Progress is told at most once in a while for a run, so that a run of a million rows does not
// fill the log of events of one server.

// progressGate lets one event of progress of a run through in each period.
type progressGate struct {
	every time.Duration
	now   func() time.Time
	mu    sync.Mutex
	last  map[int64]time.Time
}

// allow says whether an event of progress of the run may be told now, and counts it as told when it may.
func (g *progressGate) allow(run int64) bool {
	if g.every <= 0 || g.now == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	if at, ok := g.last[run]; ok && now.Sub(at) < g.every {
		return false
	}
	if g.last == nil {
		g.last = map[int64]time.Time{}
	}
	g.last[run] = now
	return true
}

// forget lets go of what is kept of a run that came to another stage or ended.
func (g *progressGate) forget(run int64) {
	g.mu.Lock()
	delete(g.last, run)
	g.mu.Unlock()
}

// note is ingestsvc.Config.Note: a run started, came to a stage, or took in rows.
func (e *eventSink) note(n ingestsvc.RunNote) {
	kg := n.KG.String()
	res := events.Resource{Type: "sync-runs", ID: kernel.RunRef(n.Run)}
	data := map[string]any{"run_id": kernel.RunRef(n.Run), "source_id": n.Source, "kg": kg}
	switch {
	case n.Started:
		data["trigger"] = n.Trigger
		e.append(events.KindRunStarted, res, kg, data)
	case n.Progress:
		if !e.progress.allow(n.Run) {
			return
		}
		data["stage"], data["unit"], data["done"] = string(n.Stage), "rows", n.Rows
		if n.Expected > 0 {
			data["total"] = n.Expected
		}
		e.append(events.KindRunProgress, res, kg, data)
	default:
		e.progress.forget(n.Run)
		data["to"] = string(n.Stage)
		if n.From != "" {
			data["from"] = string(n.From)
		}
		e.append(events.KindRunStage, res, kg, data)
	}
}

// sealed is ingestsvc.Config.Sealed: a KG sealed a version.
func (e *eventSink) sealed(v graph.Version) {
	kg := v.KG.String()
	e.append(events.KindVersionSealed, events.Resource{Type: "kgs", ID: kg}, kg, map[string]any{
		"version_id": v.ID.String(), "version_no": v.No, "seal_kind": string(v.Kind), "generation": v.Generation})
}
