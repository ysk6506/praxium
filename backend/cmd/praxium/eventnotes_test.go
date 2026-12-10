package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The events of what a run is doing, of the versions a KG seals, of the health that changed and of the metrics that moved (ADR-0224, REQ-1313, REQ-1314,
// REQ-1316, REQ-1317). Every name here starts with evn.

func evnNote(r *eobRig, n ingestsvc.RunNote) []events.Event {
	r.t.Helper()
	before := len(readAll(r.t, r.log))
	n.Run, n.KG, n.Source = 7, r.kg.ID, "src_inventory"
	r.sink.note(n)
	return readAll(r.t, r.log)[before:]
}

// [REQ-1313]
// A run is told when it starts, at each stage and while it receives; the progress of one run is told at most once in the period and the first one after a
// stage goes at once, and the total is left out when the source has no earlier run.
func TestEvnARunIsToldAtItsStartItsStagesAndItsProgress(t *testing.T) {
	r := eobNew(t)
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	r.sink.progress = progressGate{every: 2 * time.Second, now: func() time.Time { return now }}
	got := evnNote(r, ingestsvc.RunNote{Started: true, Trigger: ingest.TriggerManual})
	if len(got) != 1 || got[0].Kind != events.KindRunStarted || got[0].Data["trigger"] != ingest.TriggerManual || got[0].Data["source_id"] != "src_inventory" {
		t.Fatalf("start: %+v", got)
	}
	got = evnNote(r, ingestsvc.RunNote{Stage: ingest.RunReceiving})
	if len(got) != 1 || got[0].Kind != events.KindRunStage || got[0].Data["to"] != string(ingest.RunReceiving) {
		t.Fatalf("stage: %+v", got)
	}
	if _, has := got[0].Data["from"]; has {
		t.Errorf("a first stage has no from: %v", got[0].Data)
	}
	told := 0
	for i := 1; i <= 5; i++ {
		now = now.Add(300 * time.Millisecond)
		told += len(evnNote(r, ingestsvc.RunNote{Progress: true, Stage: ingest.RunReceiving, Rows: int64(i * 100)}))
	}
	if told != 1 {
		t.Errorf("five progress notes in 1.5s told %d events, want 1", told)
	}
	now = now.Add(3 * time.Second)
	got = evnNote(r, ingestsvc.RunNote{Progress: true, Stage: ingest.RunReceiving, Rows: 900, Expected: 1000})
	if len(got) != 1 || got[0].Data["done"] != int64(900) || got[0].Data["total"] != int64(1000) || got[0].Data["unit"] != "rows" {
		t.Fatalf("progress after the period: %+v", got)
	}
	if first := evnNote(r, ingestsvc.RunNote{Progress: true, Stage: ingest.RunReceiving, Rows: 1000}); len(first) != 0 {
		t.Errorf("progress inside the period was told: %+v", first)
	}
	got = evnNote(r, ingestsvc.RunNote{From: ingest.RunReceiving, Stage: ingest.RunApplying})
	if len(got) != 1 || got[0].Data["from"] != string(ingest.RunReceiving) || got[0].Data["to"] != string(ingest.RunApplying) {
		t.Fatalf("stage: %+v", got)
	}
	got = evnNote(r, ingestsvc.RunNote{Progress: true, Stage: ingest.RunReceiving, Rows: 5})
	if len(got) != 1 {
		t.Errorf("the first progress after a stage was held: %+v", got)
	} else if _, has := got[0].Data["total"]; has {
		t.Errorf("a total without an earlier run: %v", got[0].Data)
	}
}

// [REQ-1314]
// A version the applier seals is told once, with its number, why it was sealed and the generation of the KG.
func TestEvnASealedVersionIsTold(t *testing.T) {
	r := eobNew(t)
	clock := kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(9))
	a, err := graph.NewApplier(r.store, r.fx.Reg, graph.NewTestKeyProvider("evn"), clock, ids, graph.Options{Semantic: 1, Sealed: r.sink.sealed})
	if err != nil {
		t.Fatal(err)
	}
	_ = r.a.Release(r.ctx, r.lease)
	lease, err := a.Acquire(r.ctx, r.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apply(r.ctx, r.kg.ID, lease, r.fx.World(1, 1, 1)); err != nil {
		t.Fatal(err)
	}
	before := len(readAll(t, r.log))
	res, err := a.Seal(r.ctx, r.kg.ID, lease, graph.SealMerge)
	if err != nil {
		t.Fatal(err)
	}
	got := readAll(t, r.log)[before:]
	if len(got) != 1 || got[0].Kind != events.KindVersionSealed || got[0].Data["seal_kind"] != "merge" || fmt.Sprint(got[0].Data["version_no"]) != fmt.Sprint(res.Version.No) {
		t.Fatalf("the sealed version: %+v, sealed %+v", got, res)
	}
}

// [REQ-1316]
// A resource that came to another state is told with its state before and after, and a first judgement has no state before.
func TestEvnAHealthTransitionIsTold(t *testing.T) {
	log, err := events.NewLog(events.Config{Clock: kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)), Bytes: kernel.NewSeededBytes(2)})
	if err != nil {
		t.Fatal(err)
	}
	e := newObserveEvents(log, slog.New(slog.NewJSONHandler(io.Discard, nil)), eventOptions{})
	e.transitions([]observe.Transition{
		{KG: "kg_main", Kind: observe.ResSource, ID: "src_a", From: observe.Healthy, To: observe.Failing},
		{KG: "kg_main", Kind: observe.ResObjectType, ID: "Rack", To: observe.Degraded},
	})
	got := readAll(t, log)
	if len(got) != 2 || got[0].Kind != events.KindHealthChanged || got[0].KG != "kg_main" || got[0].Data["from"] != observe.Healthy || got[0].Data["to"] != observe.Failing {
		t.Fatalf("health: %+v", got)
	}
	if _, has := got[1].Data["from"]; has {
		t.Errorf("a first judgement has no from: %v", got[1].Data)
	}
	var none *observeEvents
	none.transitions([]observe.Transition{{KG: "kg_main", Kind: observe.ResSource, ID: "src_a", To: observe.Failing}}) // a server with no events makes none and does not stop
}

// [REQ-1317]
// The signals the observability keeps go through the watch to the log: a change over the threshold becomes one event metrics_changed naming the series and
// holding no value.
func TestEvnMetricsThatMovedAreToldWithoutValues(t *testing.T) {
	log, err := events.NewLog(events.Config{Clock: kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)), Bytes: kernel.NewSeededBytes(2)})
	if err != nil {
		t.Fatal(err)
	}
	e := &observeEvents{log: log, lg: slog.New(slog.NewJSONHandler(io.Discard, nil))}
	var timers []func()
	cfg := eventOptions{metricsThreshold: 0.2}.watchConfig()
	cfg.Emit = e.metrics
	cfg.After = func(_ time.Duration, f func()) func() { timers = append(timers, f); return func() {} }
	e.watch = observe.NewWatch(cfg)
	sig := func(v float64) []observe.Signal {
		return []observe.Signal{{KG: "kg_main", Kind: observe.ResAttribute, ID: "Rack.name", Metric: observe.MAttributeFill, Value: v}}
	}
	e.signals(sig(0.9))
	e.signals(sig(0.5))
	for _, f := range timers {
		f()
	}
	got := readAll(t, log)
	if len(got) != 1 || got[0].Kind != events.KindMetricsChanged || got[0].KG != "kg_main" {
		t.Fatalf("metrics: %+v", got)
	}
	series := got[0].Data["series"].([]events.MetricRef)
	if len(series) != 1 || series[0].Metric != observe.MAttributeFill || series[0].ResourceID != "Rack.name" {
		t.Errorf("series: %+v", series)
	}
	for name := range got[0].Data {
		if name != "series" && name != "truncated" {
			t.Errorf("the event holds %q", name)
		}
	}
}

// [REQ-1317]
// The flags of the events have defaults, bounds and are told by the capabilities as they are in force.
func TestEvnTheFlagsOfTheEventsAreCheckedAndTold(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	var o eventOptions
	addEventFlags(fs, &o)
	if err := fs.Parse([]string{"-event-progress-every=5s", "-metrics-change-threshold=0.5", "-metrics-change-every=30s"}); err != nil {
		t.Fatal(err)
	}
	if err := o.check(); err != nil {
		t.Fatal(err)
	}
	if s := o.settings(); s.ProgressEvery != 5*time.Second || s.MetricsThreshold != 0.5 || s.MetricsEvery != 30*time.Second {
		t.Errorf("settings %+v", s)
	}
	def := (eventOptions{}).settings()
	if def.ProgressEvery != 2*time.Second || def.MetricsThreshold != observe.DefaultMetricsThreshold || def.MetricsEvery != observe.DefaultMetricsEvery {
		t.Errorf("defaults %+v", def)
	}
	for name, bad := range map[string]eventOptions{
		"progress too short":  {progressEvery: time.Millisecond},
		"progress too long":   {progressEvery: time.Hour},
		"threshold too small": {metricsThreshold: 0.001},
		"threshold too big":   {metricsThreshold: 1000},
		"metrics too often":   {metricsEvery: time.Millisecond},
		"metrics too seldom":  {metricsEvery: 48 * time.Hour},
	} {
		if err := bad.check(); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
}
