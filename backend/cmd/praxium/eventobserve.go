package main

import (
	"log/slog"

	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The events of the observability (ADR-0224): the health of a resource that came to another state, and the metrics that moved. Both carry ids and states and
// no value; who sees them is judged when they are read (internal/httpapi/handlers_events_more.go).

// observeEvents makes the events of what the observability judges.
type observeEvents struct {
	log   *events.Log
	lg    *slog.Logger
	watch *observe.Watch
}

// newObserveEvents makes them over the log of events. A nil log makes none.
func newObserveEvents(log *events.Log, lg *slog.Logger, o eventOptions) *observeEvents {
	if log == nil {
		return nil
	}
	e := &observeEvents{log: log, lg: lg}
	cfg := o.watchConfig()
	cfg.Emit = e.metrics
	e.watch = observe.NewWatch(cfg)
	return e
}

// transitions is observe.Config.OnTransition for the events: one event for each resource that came to another state.
func (e *observeEvents) transitions(list []observe.Transition) {
	if e == nil {
		return
	}
	for _, t := range list {
		data := map[string]any{"resource_kind": t.Kind, "resource_id": t.ID, "to": t.To}
		if t.From != "" {
			data["from"] = t.From
		}
		e.append(events.KindHealthChanged, t.KG, data)
	}
}

// signals is observe.Config.OnSignals for the events.
func (e *observeEvents) signals(list []observe.Signal) {
	if e != nil {
		e.watch.See(list)
	}
}

// metrics tells that series of the metrics of a KG moved.
func (e *observeEvents) metrics(kg string, series []observe.SeriesRef, truncated bool) {
	refs := make([]events.MetricRef, 0, len(series))
	for _, s := range series {
		refs = append(refs, events.MetricRef{Metric: s.Metric, ResourceKind: s.Kind, ResourceID: s.ID})
	}
	e.append(events.KindMetricsChanged, kg, map[string]any{"series": refs, "truncated": truncated})
}

func (e *observeEvents) append(kind, kg string, data map[string]any) {
	if _, err := e.log.Append(kind, events.Resource{Type: "kgs", ID: kg}, kg, data); err != nil {
		e.lg.Warn("praxium made no event", slog.String("kind", kind), slog.String("error", err.Error()))
	}
}
