package main

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The workers of the observability (ADR-0219): the health is judged by a worker of its own and the quality by another, the signals of the runs the server did
// not drive are made from the record of runs, and the rows of a KG that is gone and the rows that are old are forgotten. The KGs and the runs are made up.

// workKG is the one KG of these tests, as the catalog of the server and of the service of the observability know it.
type workKG struct {
	graph.Store // the part of the port that the tests do not use
	list        []graph.KG
	snaps       atomic.Int32
	enters      chan struct{}
	// hold makes the reading of a snapshot wait until the context of the reader ends: a KG that is too big to measure in the time it has.
	hold bool
}

func (w *workKG) ListKGs(context.Context) ([]graph.KG, error) { return w.list, nil }

func (w *workKG) GetKG(_ context.Context, ref string) (graph.KG, error) {
	for _, kg := range w.list {
		if ref == kg.ID.String() || ref == kg.Name || ref == graph.MainAlias {
			return kg, nil
		}
	}
	return graph.KG{}, kernel.Errorf(kernel.CodeNotFound, "no KG %s", ref)
}

func (w *workKG) Head(_ context.Context, kg graph.KGID) (graph.Head, error) {
	return graph.Head{KG: kg, AppliedSeq: 5, ReadableThrough: 5}, nil
}

func (w *workKG) Lease(context.Context, graph.KGID) (graph.Lease, bool, error) {
	return graph.Lease{}, false, nil
}

func (w *workKG) Versions(context.Context, graph.KGID) ([]graph.Version, error) { return nil, nil }

func (w *workKG) Snapshot(ctx context.Context, rp graph.ReadPoint) (graph.Snapshot, error) {
	w.snaps.Add(1)
	if w.enters != nil {
		select {
		case w.enters <- struct{}{}:
		default:
		}
	}
	if w.hold {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return nil, kernel.Errorf(kernel.CodeNotFound, "no snapshot of %s", rp.KG)
}

type workDefs struct{ g *lineage.Graph }

func (d workDefs) Lineage(context.Context) (*lineage.Graph, error)         { return d.g, nil }
func (d workDefs) Sources(context.Context) ([]observe.SourceInfo, error)   { return nil, nil }
func (d workDefs) Objectives(context.Context) ([]observe.Objective, error) { return nil, nil }

func workGraph() *lineage.Graph {
	src := ingest.Source{ID: "src_a", Adapter: "file", Datasets: []ingest.Dataset{{ID: "ds_a", NaturalKey: []string{"k"}, Columns: []ingest.Column{{Name: "k"}}}}}
	return lineage.Build(lineage.Input{SetNo: 1, Sources: []lineage.SourceDoc{{ItemID: "item-a", Source: src}}})
}

var workStart = time.Date(2031, 5, 1, 9, 0, 0, 0, time.UTC)

// workDesk makes a desk over the KG with the stores that are given; the workers are not started.
func workDesk(t *testing.T, w *workKG, st observe.Store, clock *kernel.ManualClock) *observeDesk {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	svc := observe.New(observe.Config{Store: st, Defs: workDefs{workGraph()}, KGs: w, Reader: w, Registry: func() *model.Registry { return reg }, Clock: clock})
	return &observeDesk{svc: svc, kgs: w, log: slog.New(slog.DiscardHandler), base: context.Background(), clock: clock, pending: map[string]bool{}, wake: make(chan struct{}, 1),
		every: observeEvery, done: make(chan struct{}), qpending: map[string]bool{}, qlast: map[string]time.Time{}, qwake: make(chan struct{}, 1), qdone: make(chan struct{}),
		qworkers: 1, forget: map[string]bool{}, fwake: make(chan struct{}, 1), fdone: make(chan struct{}), keep: observe.DefaultRetention}
}

func oneKG(t *testing.T, id string) graph.KG {
	t.Helper()
	kid, err := kernel.ParseID[graph.KGKind](id)
	if err != nil {
		t.Fatal(err)
	}
	return graph.KG{ID: kid, Name: "main"}
}

// [REQ-1281] the health of a KG is judged while the quality of the same KG is still being measured, and a measure that goes over its time is stopped when the
// worker is, without holding the health back.
func TestTheHealthIsJudgedWhileTheQualityIsBeingMeasured(t *testing.T) {
	kg := oneKG(t, "kg-test-1")
	w := &workKG{list: []graph.KG{kg}, hold: true, enters: make(chan struct{}, 1)}
	st := observe.NewMem()
	o := workDesk(t, w, st, kernel.NewManualClock(workStart))
	stop := make(chan struct{})
	go o.workQuality(stop)
	o.askQuality(kg.ID.String())
	select {
	case <-w.enters:
	case <-time.After(5 * time.Second):
		t.Fatal("the measure of the quality did not begin")
	}
	judged := make(chan struct{})
	go func() { o.judgeHealth(stop, kg.ID.String()); close(judged) }()
	select {
	case <-judged:
	case <-time.After(5 * time.Second):
		t.Fatal("the health waited for the measure of the quality")
	}
	if rows, err := st.Health(context.Background(), kg.ID.String()); err != nil || len(rows) == 0 {
		t.Fatalf("the health was not kept while the quality was measured: %v %v", rows, err)
	}
	close(stop)
	select {
	case <-o.qdone:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker of the quality did not stop with the measure that was going on")
	}
}

// [REQ-1280] a KG that was measured is not measured again before the gap has passed, and is when it has; a KG that has no snapshot (not found) is no failure.
func TestAKgIsNotMeasuredAgainBeforeTheGap(t *testing.T) {
	kg := oneKG(t, "kg-test-1")
	w := &workKG{list: []graph.KG{kg}}
	clock := kernel.NewManualClock(workStart)
	o := workDesk(t, w, observe.NewMem(), clock)
	stop := make(chan struct{})
	defer close(stop)
	o.measure(stop, kg.ID.String())
	o.measure(stop, kg.ID.String())
	if n := w.snaps.Load(); n != 1 {
		t.Fatalf("a KG measured twice at once was read %d times", n)
	}
	clock.Advance(qualityGap + time.Second)
	o.measure(stop, kg.ID.String())
	if n := w.snaps.Load(); n != 2 {
		t.Fatalf("a KG measured after the gap was read %d times", n)
	}
}

// [REQ-1281] how many KGs are measured at once: one connection of the reads of the store is left to the readers, and there are never more than four.
func TestTheQualityIsMeasuredByTheConnectionsThatAreLeft(t *testing.T) {
	for read, want := range map[int]int{0: 1, 1: 1, 2: 1, 3: 2, 5: 4, 9: 4} {
		if got := qualityWorkers(read); got != want {
			t.Errorf("%d connections to read with: %d KGs at once, want %d", read, got, want)
		}
	}
}

// fakeRuns is the record of runs of a server: the runs it holds, newest first by number.
type fakeRuns struct {
	mu   sync.Mutex
	runs []ingest.RunRecord
}

func (f *fakeRuns) ListRuns(_ context.Context, fl ingest.RunFilter) ([]ingest.RunRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ingest.RunRecord
	for i := len(f.runs) - 1; i >= 0; i-- {
		r := f.runs[i]
		if fl.Before != 0 && r.No >= fl.Before {
			continue
		}
		ok := len(fl.Stages) == 0
		for _, s := range fl.Stages {
			ok = ok || s == r.Stage
		}
		if ok {
			out = append(out, r)
		}
		if len(out) == fl.PageLimit() {
			break
		}
	}
	return out, nil
}

func (f *fakeRuns) set(no int64, stage ingest.RunStage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.runs {
		if f.runs[i].No == no {
			f.runs[i].Stage = stage
			f.runs[i].EndedAt = workStart.Add(time.Duration(no) * time.Minute)
		}
	}
}

func aRun(no int64, stage ingest.RunStage, kg graph.KGID) ingest.RunRecord {
	r := ingest.RunRecord{No: no, KG: kg, Source: "src_a", Stage: stage, StartedAt: workStart.Add(time.Duration(no)*time.Minute - 30*time.Second), SetNo: 1}
	if stage.Over() {
		r.EndedAt = workStart.Add(time.Duration(no) * time.Minute)
	}
	return r
}

func signalRuns(t *testing.T, st observe.Store, kg string) map[int64]string {
	t.Helper()
	got, err := st.Signals(context.Background(), observe.SignalQuery{KG: kg, Metrics: []string{observe.MRunResult}})
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]string{}
	for _, s := range got {
		out[s.Run] += s.Detail + ";"
	}
	return out
}

// [REQ-1282] a run that the server did not drive (the command line wrote its record) gets its signals from the record of runs: one that ended, one that waits
// for a confirmation, and one that ended after a run with a higher number that ended before it; a run the server told of is not made again, and one that is
// still at work is not made until it ends.
func TestTheSignalsOfRunsTheServerDidNotDriveAreMadeFromTheRecord(t *testing.T) {
	kg := oneKG(t, "kg-test-1")
	w := &workKG{list: []graph.KG{kg}}
	st := observe.NewMem()
	clock := kernel.NewManualClock(workStart.Add(time.Hour))
	o := workDesk(t, w, st, clock)
	book := &fakeRuns{runs: []ingest.RunRecord{aRun(3, ingest.RunSucceeded, kg.ID), aRun(4, ingest.RunApplying, kg.ID), aRun(5, ingest.RunFailed, kg.ID), aRun(6, ingest.RunAwaitingConfirmation, kg.ID)}}
	book.runs[2].EndClass, book.runs[2].EndCode = ingest.EndTransient, "source_unreachable"
	o.runs = book
	o.told(3, ingest.RunSucceeded) // the server drove run 3 and told the observability
	reg := func() *model.Registry { r, _ := model.LoadStandard(); return r }
	o.catchUp(context.Background(), reg)
	got := signalRuns(t, st, kg.ID.String())
	if _, ok := got[3]; ok {
		t.Errorf("a run the server told of was made again: %v", got)
	}
	if got[5] == "" || got[6] != "awaiting;" || got[4] != "" {
		t.Fatalf("the signals of the runs: %v", got)
	}
	if !o.pending[kg.ID.String()] {
		t.Errorf("the KG of the runs is to be judged")
	}
	// the run at work ends, with a lower number than the run that ended before it; the run that waits is confirmed and succeeds
	book.set(4, ingest.RunSucceeded)
	book.set(6, ingest.RunSucceeded)
	o.catchUp(context.Background(), reg)
	got = signalRuns(t, st, kg.ID.String())
	if got[4] != "succeeded;" || got[6] != "awaiting;succeeded;" {
		t.Fatalf("the runs that came to an end after: %v", got)
	}
	// nothing is left to make: a round after that makes no signal, and the floor is at the newest run
	before, _ := st.Signals(context.Background(), observe.SignalQuery{KG: kg.ID.String()})
	o.catchUp(context.Background(), reg)
	after, _ := st.Signals(context.Background(), observe.SignalQuery{KG: kg.ID.String()})
	if len(before) != len(after) || o.runFloor != 6 {
		t.Errorf("a round with nothing to make: %d and %d signals, floor %d", len(before), len(after), o.runFloor)
	}
}

// [REQ-1284] the rows of a KG that is gone are forgotten by the worker that forgets (at once when asked, and by the sweep when it was not), the rows of a KG that
// is there are kept, and the rows that are older than the retention are forgotten whatever KG they are of.
func TestTheRowsOfAKgThatIsGoneAreForgotten(t *testing.T) {
	ctx := context.Background()
	live, gone := oneKG(t, "kg-live-1"), oneKG(t, "kg-gone-1")
	w := &workKG{list: []graph.KG{live}}
	st := observe.NewMem()
	al := alert.NewMem()
	clock := kernel.NewManualClock(workStart)
	o := workDesk(t, w, st, clock)
	o.keepers = keepers{obs: st, alerts: al, cursor: al.Cursor}
	sig := func(kg string, at time.Time, run int64) observe.Signal {
		return observe.Signal{KG: kg, Kind: observe.ResPipeline, ID: "src_a", Detail: "succeeded", Metric: observe.MRunResult, Window: observe.WindowRun, At: at, Run: run, Value: 1, Num: 1, Den: 1}
	}
	old := workStart.Add(-100 * 24 * time.Hour)
	if err := st.AppendSignals(ctx, []observe.Signal{sig(live.ID.String(), workStart, 1), sig(live.ID.String(), old, 2), sig(gone.ID.String(), workStart, 3)}); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendJudgements(ctx, []observe.Judgement{{KG: gone.ID.String(), Objective: "ob", At: workStart, Outcome: observe.Met}}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	o.sweep(stop)
	if kept, _ := st.KGsKept(ctx); len(kept) != 1 || kept[0] != live.ID.String() {
		t.Fatalf("the sweep left the rows of: %v", kept)
	}
	left, _ := st.Signals(ctx, observe.SignalQuery{KG: live.ID.String()})
	if len(left) != 1 || left[0].Run != 1 {
		t.Fatalf("the rows of the KG that is there, with the old one forgotten by its age: %+v", left)
	}
	// a KG that is deleted while the server is up is forgotten when it is asked for
	if err := st.AppendSignals(ctx, []observe.Signal{sig(gone.ID.String(), workStart, 4)}); err != nil {
		t.Fatal(err)
	}
	go o.workKeep(stop)
	o.forgetSoon(gone.ID.String())
	deadline := time.Now().Add(5 * time.Second)
	for {
		if kept, _ := st.KGsKept(ctx); len(kept) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the rows of the KG that was deleted were not forgotten")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
