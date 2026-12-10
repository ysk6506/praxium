package ingestsvc_test

import (
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The open run of a stream (REQ-1300 to REQ-1302, ADR-0228). Every helper and type starts with wdw.

// wdwHooks collects what a service tells: the runs, the chunks taken into an open run, and the counts of the minutes.
type wdwHooks struct {
	mu      sync.Mutex
	changed []ingestsvc.RunChange
	chunks  []ingestsvc.RunChange
	stats   []ingestsvc.StreamStat
}

func (h *wdwHooks) wire(c *ingestsvc.Config) {
	c.Changed = func(rc ingestsvc.RunChange) { h.mu.Lock(); h.changed = append(h.changed, rc); h.mu.Unlock() }
	c.Chunk = func(rc ingestsvc.RunChange) { h.mu.Lock(); h.chunks = append(h.chunks, rc); h.mu.Unlock() }
	c.StreamStats = func(st ingestsvc.StreamStat) { h.mu.Lock(); h.stats = append(h.stats, st); h.mu.Unlock() }
}

func (h *wdwHooks) counts() (changed, chunks, stats int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.changed), len(h.chunks), len(h.stats)
}

func wdwRuns(e *svcEnv) int64 { return e.svcInt(`SELECT count(*) FROM sync_run WHERE kind = 'stream'`) }

func wdwWindow(e *svcEnv, column string) int64 {
	return e.svcInt(`SELECT COALESCE(sum(` + column + `), 0) FROM stream_run`)
}

// wdwStep pushes the events, lets the clock go on by a wait and applies what is gathered, as a tick of the server would, and waits for the chunk.
func wdwStep(t *testing.T, e *svcEnv, s *ingestsvc.Service, clock *kernel.ManualClock, events ...ingest.ChangeEvent) ingestsvc.RunChange {
	t.Helper()
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", events); err != nil {
		t.Fatal(err)
	}
	if _, err := clock.Advance(2 * time.Second); err != nil {
		t.Fatal(err)
	}
	no, started, err := s.FlushStream(e.ctx, "svc", "src_stm")
	if err != nil || !started {
		t.Fatalf("the flush: %v %v", started, err)
	}
	d := e.svcAwait(no)
	if d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the chunk: %+v %v", d.res, d.err)
	}
	return ingestsvc.RunChange{Run: no, Applied: d.res.Applied}
}

// wdwDue is what the tick of the server does: close the open runs that are due and tell the minutes that are over.
func wdwDue(t *testing.T, e *svcEnv, s *ingestsvc.Service) {
	t.Helper()
	if _, err := s.FlushDueStreams(e.ctx); err != nil {
		t.Fatal(err)
	}
}

// [REQ-1300] [REQ-1301]
// Events that change only volatile values make no run: they are chunks of an open run that is let go when it is closed, the changes of the objects are told
// as each chunk is taken in, and the minute leaves the counts of what was received, applied, and how long it waited. The run that made the objects is a
// run of the record once, when its open run is closed.
func TestWdwVolatileOnlyEventsMakeNoRunAndLeaveCountsAndChanges(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	clock := kernel.NewManualClock(svcT0)
	h := &wdwHooks{}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Clock = clock; h.wire(c) })

	// the servers are made: more than volatile values, so it is told as a run when its open run is closed
	wdwStep(t, e, s, clock, stmEvent("ds_sv", "n1", stmRec("SV1", "")), stmEvent("ds_sv", "n2", stmRec("SV2", "")))
	if n := wdwRuns(e); n != 0 || wdwWindow(e, "chunks") != 1 || wdwWindow(e, "loud") != 1 {
		t.Fatalf("a chunk is no run: %d runs, the open run holds %d chunks of which %d loud", n, wdwWindow(e, "chunks"), wdwWindow(e, "loud"))
	}
	if ch, _, _ := h.counts(); ch != 0 {
		t.Fatalf("a chunk is not told as a run: %d", ch)
	}
	clock.Advance(11 * time.Minute)
	wdwDue(t, e, s)
	if wdwRuns(e) != 1 || e.svcInt(`SELECT count(*) FROM stream_run`) != 0 {
		t.Fatalf("the open run is closed into one run: %d runs", wdwRuns(e))
	}
	if ch, _, _ := h.counts(); ch != 1 || h.changed[0].Chunks != 1 || h.changed[0].End.Stage != ingest.RunSucceeded {
		t.Fatalf("the closed run is told once: %+v", h.changed)
	}

	// only values that have no history change: no run, however many chunks
	for i, state := range []string{"on", "off", "on", "off"} {
		step := wdwStep(t, e, s, clock, stbPower("SV1", "v"+state+string(rune('a'+i)), state, clock.Now()), stbPower("SV2", "w"+state+string(rune('a'+i)), state, clock.Now()))
		if step.Applied.ToSeq != step.Applied.FromSeq || step.Applied.VolatileWritten == 0 {
			t.Fatalf("a change of volatile values moved a version or wrote nothing: %+v", step.Applied)
		}
	}
	if wdwRuns(e) != 1 || wdwWindow(e, "chunks") != 4 || wdwWindow(e, "loud") != 0 || wdwWindow(e, "events") != 8 {
		t.Fatalf("four chunks of volatile values: %d runs, %d chunks, %d loud, %d events", wdwRuns(e), wdwWindow(e, "chunks"), wdwWindow(e, "loud"), wdwWindow(e, "events"))
	}
	if _, chunks, _ := h.counts(); chunks != 5 {
		t.Fatalf("the changes of the objects are told for each chunk: %d", chunks)
	}
	if lc, err := e.kgs.LightChanges(e.ctx, e.kg.ID, 0, 100); err != nil || len(lc) == 0 {
		t.Fatalf("the light changes are there: %d %v", len(lc), err)
	}
	if n := e.svcInt(`SELECT count(*) FROM stream_event WHERE run_no IS NOT NULL`); n != 0 {
		t.Fatalf("the events of the chunks that were taken in are not held by a run that is gone: %d", n)
	}
	if n := e.svcInt(`SELECT count(*) FROM stream_event WHERE applied_at IS NOT NULL AND record IS NULL`); n != 10 {
		t.Fatalf("the events are applied: %d", n)
	}
	clock.Advance(11 * time.Minute)
	wdwDue(t, e, s)
	if wdwRuns(e) != 1 || e.svcInt(`SELECT count(*) FROM stream_run`) != 0 {
		t.Fatalf("an open run of volatile values only makes no run: %d", wdwRuns(e))
	}
	if ch, _, _ := h.counts(); ch != 1 {
		t.Fatalf("and tells none: %d", ch)
	}
	recv, applied, chunks, lag := map[string]int{}, map[string]int{}, 0, time.Duration(0)
	h.mu.Lock()
	for _, st := range h.stats {
		for ds, n := range st.Received {
			recv[ds] += n
		}
		for ds, n := range st.Applied {
			applied[ds] += n
		}
		chunks += st.Chunks
		lag = max(lag, st.LagMax)
	}
	h.mu.Unlock()
	if recv["ds_power"] != 8 || recv["ds_sv"] != 2 || applied["ds_power"] != 8 || applied["ds_sv"] != 2 || chunks != 5 || lag != 2*time.Second {
		t.Fatalf("the counts of the minutes: received %v applied %v chunks %d lag %s", recv, applied, chunks, lag)
	}
}

// [REQ-1300]
// Events that make objects or change values that have history are chunks of one open run: the chunks are many and the run is one, told once with the reports of
// the chunks added up, with a run number that was never a chunk's.
func TestWdwMixedEventsAreChunksOfOneOpenRunToldOnceWhenItIsClosed(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	clock := kernel.NewManualClock(svcT0)
	h := &wdwHooks{}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Clock = clock; h.wire(c) })
	ids := []string{"SV1", "SV2", "SV3", "SV4", "SV5"}
	for i, id := range ids {
		wdwStep(t, e, s, clock, stmEvent("ds_sv", "m"+id, stmRec(id, "")), stbPower(id, "p"+id, "on", clock.Now()))
		if n := wdwWindow(e, "chunks"); int(n) != i+1 {
			t.Fatalf("one open run holds the chunks: %d after %d", n, i+1)
		}
	}
	if wdwRuns(e) != 0 {
		t.Fatalf("no run of the record while the run is open: %d", wdwRuns(e))
	}
	if ch, chunks, _ := h.counts(); ch != 0 || chunks != 5 {
		t.Fatalf("the chunks are told and the run is not: %d runs, %d chunks", ch, chunks)
	}
	wdwDue(t, e, s)
	if wdwRuns(e) != 0 {
		t.Fatalf("a run that is not due is not closed")
	}
	clock.Advance(10 * time.Minute)
	wdwDue(t, e, s)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.changed) != 1 || h.changed[0].Chunks != 5 || h.changed[0].Run == 0 || wdwRuns(e) != 1 {
		t.Fatalf("the closed run is told once: %+v, %d runs", h.changed, wdwRuns(e))
	}
	run, err := s.Get(e.ctx, h.changed[0].Run)
	if err != nil {
		t.Fatal(err)
	}
	records := map[string]int{}
	for _, d := range run.Report.Datasets {
		records[d.Dataset] = d.Records
	}
	if run.Stage != string(ingest.RunSucceeded) || run.Kind != ingest.RunKindStream || run.Trigger != ingest.TriggerStream || records["ds_sv"] != 5 || records["ds_power"] != 5 ||
		run.Report.Identify.NewObjects != 5 {
		t.Fatalf("the report of the closed run is the reports of its chunks added up: %+v", run)
	}
	if h.changed[0].Applied.ToSeq <= h.changed[0].Applied.FromSeq || h.changed[0].Started.IsZero() || !h.changed[0].Ended.After(h.changed[0].Started) {
		t.Fatalf("the run spans the versions of its chunks: %+v", h.changed[0])
	}
}

// [REQ-1300]
// An open run is closed by the number of its chunks too.
func TestWdwAnOpenRunIsClosedByTheNumberOfItsChunks(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	clock := kernel.NewManualClock(svcT0)
	h := &wdwHooks{}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Clock = clock; c.StreamRunChunks = 2; h.wire(c) })
	wdwStep(t, e, s, clock, stmEvent("ds_sv", "a1", stmRec("SV1", "")))
	wdwDue(t, e, s)
	if wdwRuns(e) != 0 {
		t.Fatal("one chunk of two is not enough")
	}
	wdwStep(t, e, s, clock, stmEvent("ds_sv", "a2", stmRec("SV2", "")))
	wdwDue(t, e, s)
	if ch, _, _ := h.counts(); ch != 1 || wdwRuns(e) != 1 || h.changed[0].Chunks != 2 {
		t.Fatalf("two chunks close the run: %d runs told, %d in the record", ch, wdwRuns(e))
	}
}

// [REQ-1301]
// A server that goes down leaves the open run in the database, and the server that is made over it goes on with it: its chunks go into the same run, which is
// closed once.
func TestWdwAnotherServerGoesOnWithTheOpenRunAfterARestart(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	clockA := kernel.NewManualClock(svcT0)
	a, stopA := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Clock = clockA })
	wdwStep(t, e, a, clockA, stmEvent("ds_sv", "r1", stmRec("SV1", "")))
	wdwStep(t, e, a, clockA, stmEvent("ds_sv", "r2", stmRec("SV2", "")))
	stopA()
	if wdwWindow(e, "chunks") != 2 || wdwRuns(e) != 0 {
		t.Fatalf("the open run is in the database: %d chunks, %d runs", wdwWindow(e, "chunks"), wdwRuns(e))
	}
	clockB := kernel.NewManualClock(svcT0.Add(5 * time.Minute))
	h := &wdwHooks{}
	b, _ := e.svcService("srv-b", func(c *ingestsvc.Config) { c.Clock = clockB; h.wire(c) })
	wdwStep(t, e, b, clockB, stmEvent("ds_sv", "r3", stmRec("SV3", "")))
	if e.svcInt(`SELECT count(*) FROM stream_run`) != 1 || wdwWindow(e, "chunks") != 3 {
		t.Fatalf("the chunk goes into the open run that was there: %d chunks", wdwWindow(e, "chunks"))
	}
	clockB.Advance(6 * time.Minute) // ten minutes since the first chunk of srv-a
	wdwDue(t, e, b)
	if n, _, _ := h.counts(); n != 1 || h.changed[0].Chunks != 3 || wdwRuns(e) != 1 {
		t.Fatalf("the run of both servers is closed once: %+v", h.changed)
	}
	if rows := e.svcHead(e.kg.ID).Rows; rows != 3 {
		t.Fatalf("the KG has what the chunks made: %d", rows)
	}
}

// [REQ-1302]
// A run of events that is held for a person is a run of the record: it closes the open run of its source first so that the record reads in order, it waits as any
// run does while the events go on being gathered, and when it is confirmed it is told as a run and not taken into an open run.
func TestWdwAHeldRunClosesTheOpenRunAndIsToldAsARun(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	clock := kernel.NewManualClock(svcT0)
	h := &wdwHooks{}
	rec := &fapRecord{pending: map[string]string{}}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Clock = clock; c.FirstApply = rec; h.wire(c) })
	wdwStep(t, e, s, clock, stmEvent("ds_sv", "h1", stmRec("SV1", "")))
	if wdwWindow(e, "chunks") != 1 {
		t.Fatal("the first chunk is in an open run")
	}
	rec.mu.Lock()
	rec.pending["src_stm"] = "R3"
	rec.mu.Unlock()
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "h2", stmRec("SV2", ""))}); err != nil {
		t.Fatal(err)
	}
	held, started, err := s.FlushStream(e.ctx, "svc", "src_stm")
	if err != nil || !started {
		t.Fatalf("the flush: %v %v", started, err)
	}
	if d := e.svcAwait(held); d.err != nil || d.res.Left != ingest.LeftAwaiting {
		t.Fatalf("the run waits for a person: %+v %v", d.res, d.err)
	}
	h.mu.Lock()
	order := len(h.changed)
	var first, second ingestsvc.RunChange
	if order == 2 {
		first, second = h.changed[0], h.changed[1]
	}
	h.mu.Unlock()
	if order != 2 || first.Chunks != 1 || second.Run != held || second.Left != ingest.LeftAwaiting || e.svcInt(`SELECT count(*) FROM stream_run`) != 0 {
		t.Fatalf("the open run is told before the run that is held: %d told, open runs %d", order, e.svcInt(`SELECT count(*) FROM stream_run`))
	}
	if err := s.Confirm(e.ctx, held); err != nil {
		t.Fatal(err)
	}
	for d := e.svcAwait(held); d.res.End.Stage != ingest.RunSucceeded; d = e.svcAwait(held) {
		if d.err != nil || d.res.Left != ingest.LeftAwaiting {
			t.Fatalf("the confirmed run: %+v %v", d.res, d.err)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	last := h.changed[len(h.changed)-1]
	if last.Run != held || last.End.Stage != ingest.RunSucceeded || last.Chunks != 0 || e.svcInt(`SELECT count(*) FROM stream_run`) != 0 || wdwRuns(e) != 2 {
		t.Fatalf("a run that was held is a run of the record: %+v, open runs %d, runs %d", last, e.svcInt(`SELECT count(*) FROM stream_run`), wdwRuns(e))
	}
}
