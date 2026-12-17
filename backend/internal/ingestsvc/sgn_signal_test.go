package ingestsvc_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The runs the signals of the receiving webhooks start (ADR-0256 decision 3). Every helper and type they add starts with sgn.

// sgnSource defines a small source that has a webhook of the kind signal and gives its reader.
func (e *svcEnv) sgnSource(id string) *svcReader {
	e.t.Helper()
	src, m := svcSmallSource(id)
	plan := svcPlan(e.t, e.reg, src, m)
	plan.Source.Webhooks = []ingest.Webhook{{ID: "nudge", Kind: ingest.WebhookSignal, Auth: ingest.WebhookAuth{Type: "header_token"}}}
	return e.src.svcAdd(plan, svcSmallRows(id))
}

// sgnNotes keeps what the service tells of its signals.
type sgnNotes struct {
	mu    sync.Mutex
	notes []ingestsvc.SignalNote
}

func (n *sgnNotes) add(note ingestsvc.SignalNote) {
	n.mu.Lock()
	n.notes = append(n.notes, note)
	n.mu.Unlock()
}

func (n *sgnNotes) all() []ingestsvc.SignalNote {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]ingestsvc.SignalNote(nil), n.notes...)
}

// sgnService is a service on the system's clock (the record of runs says when a run began by the clock of the database), with the window of the signals given.
func (e *svcEnv) sgnService(window time.Duration, notes *sgnNotes, set func(*ingestsvc.Config)) *ingestsvc.Service {
	e.t.Helper()
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Clock = kernel.SystemClock{}
		c.ScheduleKG = "svc"
		c.SignalWindow = window
		c.Signaled = notes.add
		if set != nil {
			set(c)
		}
	})
	return s
}

// sgnEnd waits until the run is over, confirming it when a safeguard holds it for review.
func (e *svcEnv) sgnEnd(s *ingestsvc.Service, no int64) {
	e.t.Helper()
	confirmed := false
	svcEventually(e.t, "the run did not end", func() bool {
		run, err := s.Get(e.ctx, no)
		if err != nil {
			e.t.Fatal(err)
		}
		if run.Stage == string(ingest.RunAwaitingConfirmation) && !confirmed {
			confirmed = true
			if err := s.Confirm(e.ctx, no); err != nil {
				e.t.Fatal(err)
			}
		}
		return ingest.RunStage(run.Stage).Over()
	})
}

// [REQ-1919]
// A signal starts a run of its source that says what started it (the trigger and the webhook and the message), at once when nothing holds the source; signals that come while
// that run is going on are one, and when the run is over one more run reads the source again, and no more: the signals do not pile up runs.
func TestSgnSignalsDuringARunMakeOneMoreRun(t *testing.T) {
	e := svcOpen(t)
	rd := e.sgnSource("hooked")
	notes := &sgnNotes{}
	s := e.sgnService(300*time.Millisecond, notes, nil)

	gate := rd.svcHold() // the reads of the source wait, so the first run is open while the signals come
	if err := s.Signal(e.ctx, "hooked", "nudge", "msg_1"); err != nil {
		t.Fatal(err)
	}
	started, err := s.AnswerSignals(e.ctx)
	if err != nil || len(started) != 1 {
		t.Fatalf("a signal starts a run: %v, %v", started, err)
	}
	first := started[0]
	run, err := s.Get(e.ctx, first)
	if err != nil || run.Trigger != ingest.TriggerWebhookSignal || run.TriggerRef != "nudge/msg_1" {
		t.Fatalf("the run says what started it: %+v, %v", run, err)
	}
	if info, err := s.Source(e.ctx, "hooked"); err != nil || info.Signal == nil || info.Signal.Pending {
		t.Fatalf("no signal waits after the run began: %+v, %v", info.Signal, err)
	}

	for _, msg := range []string{"msg_2", "msg_3", "msg_4"} {
		if err := s.Signal(e.ctx, "hooked", "nudge", msg); err != nil {
			t.Fatal(err)
		}
	}
	if more, err := s.AnswerSignals(e.ctx); err != nil || len(more) != 0 {
		t.Fatalf("a source with a run that is not over starts none: %v, %v", more, err)
	}
	info, err := s.Source(e.ctx, "hooked")
	if err != nil || info.Signal == nil || !info.Signal.Pending || info.Signal.Ref != "nudge/msg_2" || info.Signal.Refused != nil {
		t.Fatalf("the three signals are one that waits, from the first of them, and a run that goes on is no refusal: %+v, %v", info.Signal, err)
	}

	close(gate)
	e.sgnEnd(s, first)
	more, err := s.AnswerSignals(e.ctx) // the first run began longer ago than the window, so the run that follows starts as soon as the first is over
	if err != nil || len(more) != 1 {
		t.Fatalf("when the run is over one run follows: %v, %v", more, err)
	}
	if next, _ := s.Get(e.ctx, more[0]); next.TriggerRef != "nudge/msg_2" || next.Trigger != ingest.TriggerWebhookSignal {
		t.Fatalf("the second run: %+v", next)
	}
	e.sgnEnd(s, more[0])
	if again, err := s.AnswerSignals(e.ctx); err != nil || len(again) != 0 {
		t.Fatalf("no signal waits, so no run follows: %v, %v", again, err)
	}
	if page, err := s.List(e.ctx, ingestsvc.Filter{Source: "hooked", Limit: 10}); err != nil || len(page.Runs) != 2 {
		t.Fatalf("two runs for four signals: %d, %v", len(page.Runs), err)
	}
	if info, _ := s.Source(e.ctx, "hooked"); info.Signal == nil || info.Signal.Pending {
		t.Fatalf("nothing waits: %+v", info.Signal)
	}
	if got := sgnRuns(notes.all()); len(got) != 2 || got[0] != first || got[1] != more[0] {
		t.Fatalf("the two runs are told to the audit: %v", notes.all())
	}
}

// [REQ-1919]
// A signal that comes soon after the start of a run is not answered before the window has passed since that start: a source that is signalled again and again is read once in
// the window, not once for each signal.
func TestSgnASignalWithinTheWindowOfTheLastRunWaitsForTheWindow(t *testing.T) {
	e := svcOpen(t)
	e.sgnSource("often")
	s := e.sgnService(2*time.Second, &sgnNotes{}, nil)
	if err := s.Signal(e.ctx, "often", "nudge", "msg_1"); err != nil {
		t.Fatal(err)
	}
	first, err := s.AnswerSignals(e.ctx)
	if err != nil || len(first) != 1 {
		t.Fatalf("the first signal starts a run: %v, %v", first, err)
	}
	e.sgnEnd(s, first[0])
	if err := s.Signal(e.ctx, "often", "nudge", "msg_2"); err != nil {
		t.Fatal(err)
	}
	if soon, err := s.AnswerSignals(e.ctx); err != nil || len(soon) != 0 {
		t.Fatalf("the run is over but the window has not passed: %v, %v", soon, err)
	}
	if info, _ := s.Source(e.ctx, "often"); info.Signal == nil || !info.Signal.Pending || info.Signal.Refused != nil {
		t.Fatalf("the signal waits and nothing refuses it: %+v", info.Signal)
	}
	svcEventually(t, "the run of the second signal did not start", func() bool {
		more, err := s.AnswerSignals(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(more) == 1
	})
}

func sgnRuns(notes []ingestsvc.SignalNote) []int64 {
	var out []int64
	for _, n := range notes {
		if n.Run != 0 {
			out = append(out, n.Run)
		}
	}
	return out
}

// [REQ-1919]
// A source that something holds (an operator put it on hold) starts no run for a signal, which waits; the cause that refused the run is on the source and is told once to
// the audit while it does not change; and when the source is let go the run starts and the cause is gone.
func TestSgnASignalOfAHeldSourceWaitsAndTakesEffectWhenItIsLetGo(t *testing.T) {
	e := svcOpen(t)
	e.sgnSource("held")
	notes := &sgnNotes{}
	var held atomic.Bool
	held.Store(true)
	s := e.sgnService(50*time.Millisecond, notes, func(c *ingestsvc.Config) { c.Hold = func(string) bool { return held.Load() } })

	if err := s.Signal(e.ctx, "held", "nudge", "msg_1"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if started, err := s.AnswerSignals(e.ctx); err != nil || len(started) != 0 {
			t.Fatalf("a held source starts no run: %v, %v", started, err)
		}
	}
	info, err := s.Source(e.ctx, "held")
	if err != nil || info.Signal == nil || !info.Signal.Pending || info.Signal.Refused == nil || info.Signal.Refused.Code != string(ingestsvc.CodeSourceHeld) || info.Signal.Refused.Reason == "" {
		t.Fatalf("the signal waits and the source says why: %+v, %v", info.Signal, err)
	}
	if page, _ := s.List(e.ctx, ingestsvc.Filter{Source: "held", Limit: 10}); len(page.Runs) != 0 {
		t.Fatalf("no run was opened: %d", len(page.Runs))
	}
	if got := notes.all(); len(got) != 1 || got[0].Refused == nil || got[0].Ref != "nudge/msg_1" {
		t.Fatalf("the refusal is told once: %+v", got)
	}

	held.Store(false)
	started, err := s.AnswerSignals(e.ctx)
	if err != nil || len(started) != 1 {
		t.Fatalf("the signal takes effect when the source is let go: %v, %v", started, err)
	}
	e.sgnEnd(s, started[0])
	if info, _ := s.Source(e.ctx, "held"); info.Signal == nil || info.Signal.Pending || info.Signal.Refused != nil {
		t.Fatalf("nothing waits and nothing refuses: %+v", info.Signal)
	}
}

// [REQ-1919]
// The run of a signal is an ordinary start: a source that is disabled in its definition starts none and the source says so, and a source the definitions do not have is
// not found.
func TestSgnASignalOfADisabledSourceIsRefusedAndOfAnUnknownSourceNotFound(t *testing.T) {
	e := svcOpen(t)
	src, m := svcSmallSource("off")
	plan := svcPlan(t, e.reg, src, m)
	plan.Source.Disabled = true
	plan.Source.Webhooks = []ingest.Webhook{{ID: "nudge", Kind: ingest.WebhookSignal, Auth: ingest.WebhookAuth{Type: "header_token"}}}
	e.src.svcAdd(plan, svcSmallRows("off"))
	s := e.sgnService(50*time.Millisecond, &sgnNotes{}, nil)

	if err := s.Signal(e.ctx, "nowhere", "nudge", "m"); !svcCodeIs(err, kernel.CodeNotFound) {
		t.Fatalf("a source the definitions lack: %v", err)
	}
	if err := s.Signal(e.ctx, "off", "nudge", "m"); err != nil {
		t.Fatal(err)
	}
	if started, err := s.AnswerSignals(e.ctx); err != nil || len(started) != 0 {
		t.Fatalf("a disabled source starts no run: %v, %v", started, err)
	}
	info, err := s.Source(e.ctx, "off")
	if err != nil || info.Signal == nil || !info.Signal.Pending || info.Signal.Refused == nil || info.Signal.Refused.Code != string(ingestsvc.CodeSourceDisabled) {
		t.Fatalf("the source says why: %+v, %v", info.Signal, err)
	}
}
