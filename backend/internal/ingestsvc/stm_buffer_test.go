package ingestsvc_test

import (
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The buffer of the stream is in the database (ADR-0227, ADR-0212). Every helper starts with stb.

func stbPower(id, event, state string, seen time.Time) ingest.ChangeEvent {
	r := stmRec(id, "")
	r["power"] = state
	return ingest.ChangeEvent{ID: event, Dataset: "ds_power", Record: r, Observed: seen}
}

func stbRows(e *svcEnv) int64 {
	return e.svcInt(`SELECT count(*) FROM stream_event WHERE applied_at IS NULL`)
}

// flush starts the run of the events and waits for its end.
func stbFlush(t *testing.T, e *svcEnv, s *ingestsvc.Service) svcDone {
	t.Helper()
	no, started, err := s.FlushStream(e.ctx, "svc", "src_stm")
	if err != nil || !started {
		t.Fatalf("the flush of the events: started %v, %v", started, err)
	}
	d := e.svcAwait(no)
	if d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run of the events: %+v %v", d.res, d.err)
	}
	return d
}

// [REQ-1290]
// An event is in the database before the push is answered: the server that took it goes down, another one is made over the same database and applies
// it. A push that names an event the buffer has already keeps it once, before and after it was applied, and a push to a source that did not open the
// push is refused.
func TestStmEventsAreKeptInTheDatabaseAndAreAppliedByAnotherServerAfterARestart(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	a, stopA := e.svcService("srv-a", nil)
	res, err := a.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "k1", stmRec("SV1", "")), stmEvent("ds_sv", "k2", stmRec("SV2", "")), stmEvent("ds_sv", "k1", stmRec("SV1", ""))})
	if err != nil || res.Accepted != 2 || res.Duplicate != 1 {
		t.Fatalf("a push with an event twice: %+v %v", res, err)
	}
	if n := stbRows(e); n != 2 {
		t.Fatalf("the events are in the database when the push is answered: %d", n)
	}
	stopA()
	b, _ := e.svcService("srv-b", nil)
	if n := b.Gathered("svc", "src_stm"); n != 2 {
		t.Fatalf("a server that is made after the first one went down has the events: %d", n)
	}
	if r, err := b.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "k2", stmRec("SV2", ""))}); err != nil || r.Duplicate != 1 || r.Accepted != 0 {
		t.Fatalf("an event of the first server sent again: %+v %v", r, err)
	}
	stbFlush(t, e, b)
	if e.svcHead(e.kg.ID).Rows != 2 {
		t.Fatalf("the events were applied: %+v", e.svcHead(e.kg.ID))
	}
	if _, err := b.FlushDueStreams(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.svcInt(`SELECT count(*) FROM stream_event WHERE applied_at IS NOT NULL AND record IS NULL`); n != 2 {
		t.Fatalf("an applied event keeps its id and not its record: %d", n)
	}
	if r, err := b.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "k1", stmRec("SV1", ""))}); err != nil || r.Duplicate != 1 {
		t.Fatalf("an applied event sent again inside the window is kept once: %+v %v", r, err)
	}
	if n := e.svcInt(`SELECT count(*) FROM stream_event`); n != 2 {
		t.Fatalf("no row more: %d", n)
	}

	// the push has to be opened by the definition
	e.src.mu.Lock()
	e.src.plans[0].Source.Push = nil
	e.src.mu.Unlock()
	if _, err := b.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "k9", stmRec("SV9", ""))}); kernel.CodeOf(err) != ingestsvc.CodePushClosed {
		t.Fatalf("a source that has not opened the push takes no event: %v", err)
	}
}

// [REQ-1290]
// A source may have only as many events gathered as the limit of the source, and all the sources as many as the limit of the buffer: a push that does not fit
// is refused whole with ingest_stream_full and the time to wait, and nothing of it is kept. A push of more events than the entrance takes is refused.
func TestStmTheBufferHasALimitForASourceAndForAll(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.StreamSourceBuffer, c.StreamBuffer = 3, 100 })
	push := func(ids ...string) error {
		var evs []ingest.ChangeEvent
		for _, id := range ids {
			evs = append(evs, stmEvent("ds_sv", id, stmRec("SV"+id, "")))
		}
		_, err := s.PushEvents(e.ctx, "svc", "src_stm", evs)
		return err
	}
	if err := push("1", "2"); err != nil {
		t.Fatal(err)
	}
	err := push("3", "4")
	var full *ingestsvc.StreamFullError
	if kernel.CodeOf(err) != ingestsvc.CodeStreamFull || !asFull(err, &full) || full.Which != "source" || full.RetryAfter <= 0 {
		t.Fatalf("a push that does not fit: %v", err)
	}
	if n := stbRows(e); n != 2 {
		t.Fatalf("nothing of a push that does not fit is kept: %d", n)
	}
	if err := push("3"); err != nil {
		t.Fatalf("what fits is taken: %v", err)
	}
	s2, _ := e.svcService("srv-b", func(c *ingestsvc.Config) { c.StreamSourceBuffer, c.StreamBuffer = 100, 3 })
	if _, err := s2.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "x", stmRec("SVx", ""))}); !asFull(err, &full) || full.Which != "total" {
		t.Fatalf("the limit of all the sources: %v", err)
	}
	many := make([]ingest.ChangeEvent, ingestsvc.MaxStreamPush+1)
	for i := range many {
		many[i] = stmEvent("ds_sv", "m"+string(rune('a'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676)), stmRec("SV", ""))
	}
	if _, err := s2.PushEvents(e.ctx, "svc", "src_stm", many); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Fatalf("a push of too many events: %v", err)
	}
}

func asFull(err error, into **ingestsvc.StreamFullError) bool {
	for err != nil {
		if f, ok := err.(*ingestsvc.StreamFullError); ok {
			*into = f
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// [REQ-1291]
// A run of events that only changes volatile values makes no version: no chunk is applied (the range of its change numbers is empty), the ordering of the
// KG does not move, and the values are written in place by their own light change. The same values again write nothing and use no change number. Events that
// also make an object or change a value that has history are applied as any run: a version is made.
func TestStmOnlyVolatileValuesMakeNoVersion(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	s, _ := e.svcService("srv-a", nil)
	t0 := svcT0
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "c1", stmRec("SV1", "")), stmEvent("ds_sv", "c2", stmRec("SV2", ""))}); err != nil {
		t.Fatal(err)
	}
	first := stbFlush(t, e, s)
	if first.res.Applied.ToSeq <= first.res.Applied.FromSeq {
		t.Fatalf("a run that makes objects applies chunks: %+v", first.res.Applied)
	}
	base, err := e.kgs.Head(e.ctx, e.kg.ID)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stbPower("SV1", "p1", "on", t0), stbPower("SV2", "p2", "off", t0)}); err != nil {
		t.Fatal(err)
	}
	vol := stbFlush(t, e, s)
	head, _ := e.kgs.Head(e.ctx, e.kg.ID)
	if vol.res.Applied.ToSeq != vol.res.Applied.FromSeq || vol.res.Applied.VolatileWritten != 2 || vol.res.Applied.VolatileToSeq == 0 {
		t.Fatalf("a run of volatile values only: %+v", vol.res.Applied)
	}
	if head.IngestSeq != base.IngestSeq || !head.Hash.Equal(base.Hash) || head.AppliedSeq != base.AppliedSeq+1 {
		t.Fatalf("no version, no change of the hash of the KG, one light change number: %+v after %+v", head, base)
	}

	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stbPower("SV1", "p3", "on", t0.Add(time.Second))}); err != nil {
		t.Fatal(err)
	}
	same := stbFlush(t, e, s)
	if again, _ := e.kgs.Head(e.ctx, e.kg.ID); same.res.Applied.VolatileWritten != 0 || again.AppliedSeq != head.AppliedSeq {
		t.Fatalf("the same value again writes nothing and takes no change number: %+v %+v", same.res.Applied, again)
	}

	// of two events of one record the one seen later is the value, whichever came first
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stbPower("SV1", "p5", "unknown", t0.Add(20*time.Second)), stbPower("SV1", "p4", "off", t0.Add(10*time.Second))}); err != nil {
		t.Fatal(err)
	}
	chunks := wdwWindow(e, "chunks")
	stbFlush(t, e, s)
	// the run is a chunk of the open run (ADR-0228): both events are applied, by one chunk
	if n := e.svcInt(`SELECT count(*) FROM stream_event WHERE event_id IN ('p4', 'p5') AND applied_at IS NOT NULL`); n != 2 || wdwWindow(e, "chunks") != chunks+1 {
		t.Fatalf("both events were applied by one chunk: %d applied, %d chunks more", n, wdwWindow(e, "chunks")-chunks)
	}

	// a new object and a value that has history change in the same run: a version
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "c3", stmRec("SV3", "")), stbPower("SV1", "p6", "on", t0.Add(30*time.Second))}); err != nil {
		t.Fatal(err)
	}
	mixed := stbFlush(t, e, s)
	if after, _ := e.kgs.Head(e.ctx, e.kg.ID); mixed.res.Applied.ToSeq <= mixed.res.Applied.FromSeq || after.IngestSeq <= head.IngestSeq || mixed.res.Applied.VolatileWritten == 0 {
		t.Fatalf("events that make an object are applied as any run, with the volatile values: %+v %+v", mixed.res.Applied, after)
	}
}

// [REQ-1291]
// A run of events that was opened by a server that went down is taken over by another with the events it was given, and applies them; the events of a run
// that was discarded are dropped, and those of a run that succeeded are settled (the record goes, the id stays for the window and is forgotten after it).
func TestStmARunOfEventsIsTakenOverAndItsEventsAreSettledByHowItEnded(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	clock := kernel.NewManualClock(svcT0)
	s, _ := e.svcService("srv-b", func(c *ingestsvc.Config) { c.Clock = clock; c.StreamDedupe = time.Hour })
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "t1", stmRec("SV1", "")), stmEvent("ds_sv", "t2", stmRec("SV2", ""))}); err != nil {
		t.Fatal(err)
	}
	// srv-a opened the run and gave it the events, then went down
	if _, err := e.store.AttachSource(e.ctx, e.kg.ID, "src_stm", []string{"ds_sv", "ds_state", "ds_power"}); err != nil {
		t.Fatal(err)
	}
	nos, err := e.store.SourcesOf(e.ctx, e.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	plans := map[int64]*ingest.Plan{}
	e.src.mu.Lock()
	for _, p := range e.src.plans {
		if no, ok := nos[p.Source.ID]; ok {
			plans[no] = p
		}
	}
	e.src.mu.Unlock()
	bundle, err := ingest.NewPlanBundle(plans)
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.store.OpenRunAsked(e.ctx, ingest.RunOpen{KG: e.kg.ID, Source: "src_stm", Kind: ingest.RunKindStream, Trigger: ingest.TriggerStream, Owner: "srv-a",
		Term: time.Millisecond, DefinitionSet: bundle.DefinitionSet()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := e.store.NextStream(e.ctx, "svc", "src_stm", 10)
	if err != nil || len(stored) != 2 {
		t.Fatalf("the events: %v %v", stored, err)
	}
	if err := e.store.KeepStreamRun(e.ctx, l.No, []int64{stored[0].Seq, stored[1].Seq}); err != nil {
		t.Fatal(err)
	}
	if err := e.store.KeepStreamRun(e.ctx, l.No, []int64{stored[0].Seq}); err == nil {
		t.Fatal("events that a run has are not given to another")
	}
	time.Sleep(20 * time.Millisecond)
	if taken, err := s.TakeOver(e.ctx); err != nil || len(taken) != 1 {
		t.Fatalf("the run is taken over: %v %v", taken, err)
	}
	if d := e.svcAwait(l.No); d.err != nil || d.res.End.Stage != ingest.RunSucceeded || e.svcHead(e.kg.ID).Rows != 2 {
		t.Fatalf("the run applied the events it was given: %+v %v", d.res, d.err)
	}
	if _, err := s.FlushDueStreams(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.svcInt(`SELECT count(*) FROM stream_event WHERE applied_at IS NOT NULL`); n != 2 {
		t.Fatalf("settled as applied: %d", n)
	}
	clock.Advance(2 * time.Hour)
	if _, err := s.FlushDueStreams(e.ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.svcInt(`SELECT count(*) FROM stream_event`); n != 0 {
		t.Fatalf("the ids are forgotten after the window: %d", n)
	}
}

// [REQ-1291]
// A source that an operator put on hold has its events gathered and not applied, and they are applied when it is let go.
func TestStmASourceOnHoldGathersAndDoesNotApply(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	var mu sync.Mutex
	held := true
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Hold = func(string) bool { mu.Lock(); defer mu.Unlock(); return held }
	})
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "h1", stmRec("SV1", ""))}); err != nil {
		t.Fatalf("a source on hold takes events in: %v", err)
	}
	if _, started, err := s.FlushStream(e.ctx, "svc", "src_stm"); err != nil || started || s.Gathered("svc", "src_stm") != 1 {
		t.Fatalf("a source on hold applies nothing: %v %v", started, err)
	}
	mu.Lock()
	held = false
	mu.Unlock()
	stbFlush(t, e, s)
	if e.svcHead(e.kg.ID).Rows != 1 {
		t.Fatalf("let go, the events are applied")
	}
}

// [REQ-1292]
// A run of events tells how long its events waited between being taken in and the end of the run, which the signals of the server are made of.
func TestStmTheLagOfTheEventsIsToldWithTheRun(t *testing.T) {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	clock := kernel.NewManualClock(svcT0)
	got := make(chan ingestsvc.RunChange, 4)
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Clock = clock
		c.Chunk = func(rc ingestsvc.RunChange) { got <- rc } // a run of events is a chunk of an open run, which tells its lag (ADR-0228)
	})
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "l1", stmRec("SV1", ""))}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(3 * time.Second)
	if _, err := s.PushEvents(e.ctx, "svc", "src_stm", []ingest.ChangeEvent{stmEvent("ds_sv", "l2", stmRec("SV2", ""))}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(2 * time.Second)
	stbFlush(t, e, s)
	select {
	case rc := <-got:
		if rc.Stream == nil || rc.Stream.Events != 2 || rc.Stream.Max != 5*time.Second || rc.Stream.Mean != 3500*time.Millisecond {
			t.Fatalf("the lag of the run: %+v", rc.Stream)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the run told nothing")
	}
}
