package ingestsvc_test

import (
	"log/slog"
	"strings"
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

// sgnService is a service with the window of the signals given. Its clock is the one of svcService, which moves only when a case moves it, and it looks at the
// marks only when the case asks (AnswerSignals).
func (e *svcEnv) sgnService(window time.Duration, notes *sgnNotes, set func(*ingestsvc.Config)) *ingestsvc.Service {
	e.t.Helper()
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.ScheduleKG = "svc"
		c.SignalWindow = window
		c.Signaled = notes.add
		if set != nil {
			set(c)
		}
	})
	return s
}

// sgnOn puts the service on the clock of the case.
func sgnOn(clock *kernel.ManualClock) func(*ingestsvc.Config) {
	return func(c *ingestsvc.Config) { c.Clock = clock }
}

// sgnSince sets the clock of the case to d after the start of the run. The record of runs says when a run began by the clock of the database, so whether the
// window has passed since a run is what the case says, and not a matter of how long the run or the machine took.
func (e *svcEnv) sgnSince(s *ingestsvc.Service, clock *kernel.ManualClock, no int64, d time.Duration) {
	e.t.Helper()
	run, err := s.Get(e.ctx, no)
	if err != nil || run.StartedAt.IsZero() {
		e.t.Fatalf("when the run %d began: %v, %v", no, run.StartedAt, err)
	}
	clock.Set(run.StartedAt.Add(d))
}

// sgnEnd waits until the service is done with the run, confirming it when a safeguard holds it for review. It waits for what the service says of the run
// (Config.Done) and not for a number of looks at the record, which a run of a loaded machine may outlast.
func (e *svcEnv) sgnEnd(s *ingestsvc.Service, no int64) {
	e.t.Helper()
	if done := e.svcAwait(no); done.res.Left == ingest.LeftAwaiting {
		if err := s.Confirm(e.ctx, no); err != nil {
			e.t.Fatal(err)
		}
		e.svcAwait(no)
	}
	run, err := s.Get(e.ctx, no)
	if err != nil || !ingest.RunStage(run.Stage).Over() {
		e.t.Fatalf("the run did not end: %+v, %v", run, err)
	}
}

// [REQ-1919]
// A signal starts a run of its source that says what started it (the trigger and the webhook and the message), at once when nothing holds the source; signals that come while
// that run is going on are one, and when the run is over one more run reads the source again, and no more: the signals do not pile up runs.
func TestSgnSignalsDuringARunMakeOneMoreRun(t *testing.T) {
	e := svcOpen(t)
	rd := e.sgnSource("hooked")
	notes := &sgnNotes{}
	clock := kernel.NewManualClock(svcT0)
	s := e.sgnService(time.Minute, notes, sgnOn(clock))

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

	e.sgnSince(s, clock, first, time.Minute) // the window since the start of the first run has passed: from here on only that run can keep the mark waiting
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
	const window = 10 * time.Second
	clock := kernel.NewManualClock(svcT0)
	s := e.sgnService(window, &sgnNotes{}, sgnOn(clock))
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
	e.sgnSince(s, clock, first[0], window-time.Nanosecond)
	if soon, err := s.AnswerSignals(e.ctx); err != nil || len(soon) != 0 {
		t.Fatalf("the run is over but the window has not passed: %v, %v", soon, err)
	}
	if info, _ := s.Source(e.ctx, "often"); info.Signal == nil || !info.Signal.Pending || info.Signal.Refused != nil {
		t.Fatalf("the signal waits and nothing refuses it: %+v", info.Signal)
	}
	e.sgnSince(s, clock, first[0], window)
	more, err := s.AnswerSignals(e.ctx)
	if err != nil || len(more) != 1 {
		t.Fatalf("the run of the second signal did not start once the window had passed: %v, %v", more, err)
	}
	e.sgnEnd(s, more[0])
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

// sgnLog is a log the lines of a service are kept in.
type sgnLog struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (l *sgnLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *sgnLog) count(text string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Count(l.buf.String(), text)
}

// [REQ-1919]
// A source that something holds (an operator put it on hold) starts no run for a signal, which waits and is seen waiting the whole time, whether the source never ran or
// ran before; the cause that refused the run is on the source and is told once to the audit and the log while it does not change; the hold is not asked again at every look but
// after a wait that grows; and when the source is let go the run starts and the cause is gone.
func TestSgnASignalOfAHeldSourceWaitsAndTakesEffectWhenItIsLetGo(t *testing.T) {
	for _, ran := range []bool{false, true} {
		name := map[bool]string{false: "a source that never ran", true: "a source that ran"}[ran]
		t.Run(name, func(t *testing.T) {
			e := svcOpen(t)
			e.sgnSource("held")
			notes, logs := &sgnNotes{}, &sgnLog{}
			var held atomic.Bool
			var asked atomic.Int64
			clock := kernel.NewManualClock(svcT0)
			s := e.sgnService(50*time.Millisecond, notes, func(c *ingestsvc.Config) {
				c.Clock = clock
				c.Log = slog.New(slog.NewTextHandler(logs, nil))
				c.Hold = func(string) bool { asked.Add(1); return held.Load() }
			})
			if ran {
				no, err := s.Start(e.ctx, "svc", "held", []string{"first_apply"})
				if err != nil {
					t.Fatal(err)
				}
				e.sgnEnd(s, no)
				e.sgnSince(s, clock, no, time.Second) // the window of the run has passed: what keeps the mark waiting is the hold
			}
			held.Store(true)
			if err := s.Signal(e.ctx, "held", "nudge", "msg_1"); err != nil {
				t.Fatal(err)
			}
			base := asked.Load()
			for i := 0; i < 5; i++ {
				if started, err := s.AnswerSignals(e.ctx); err != nil || len(started) != 0 {
					t.Fatalf("a held source starts no run: %v, %v", started, err)
				}
				info, err := s.Source(e.ctx, "held")
				if err != nil || info.Signal == nil || !info.Signal.Pending || info.Signal.Ref != "nudge/msg_1" || info.Signal.Refused == nil ||
					info.Signal.Refused.Code != string(ingestsvc.CodeSourceHeld) || info.Signal.Refused.Reason == "" {
					t.Fatalf("the signal waits all the time and the source says why (look %d): %+v, %v", i, info.Signal, err)
				}
			}
			if n := asked.Load() - base; n != 1 {
				t.Errorf("the hold was asked %d times in five looks: the next try waits", n)
			}
			if logs.count("did not start the run a signal asks for") != 1 || logs.count("holds the first run") != 0 {
				t.Errorf("the refusal is logged once and no start was made for it")
			}
			if got := notes.all(); len(got) != 1 || got[0].Refused == nil || got[0].Ref != "nudge/msg_1" {
				t.Fatalf("the refusal is told once: %+v", got)
			}

			held.Store(false)
			if _, err := clock.Advance(time.Minute); err != nil { // the wait that followed the refusal is over
				t.Fatal(err)
			}
			started, err := s.AnswerSignals(e.ctx)
			if err != nil || len(started) != 1 {
				t.Fatalf("the signal did not take effect when the source was let go: %v, %v", started, err)
			}
			e.sgnEnd(s, started[0])
			if info, _ := s.Source(e.ctx, "held"); info.Signal == nil || info.Signal.Pending || info.Signal.Refused != nil {
				t.Fatalf("nothing waits and nothing refuses: %+v", info.Signal)
			}
		})
	}
}

// [REQ-1919]
// While the run of a mark is being made (the mark is off the record for that moment) a reader still sees the signal waiting, and a start that is refused after all (here by a
// hold that came between the first look and the start) puts the mark back with its time.
func TestSgnASignalIsSeenWaitingWhileItsRunIsMade(t *testing.T) {
	e := svcOpen(t)
	e.sgnSource("racing")
	var calls atomic.Int64
	var during atomic.Value
	var s *ingestsvc.Service
	s = e.sgnService(50*time.Millisecond, &sgnNotes{}, func(c *ingestsvc.Config) {
		c.Hold = func(string) bool {
			if calls.Add(1) == 1 { // the first look is free
				return false
			}
			info, _ := s.Source(e.ctx, "racing")
			during.Store(info.Signal)
			return true // the start is refused
		}
	})
	if err := s.Signal(e.ctx, "racing", "nudge", "msg_1"); err != nil {
		t.Fatal(err)
	}
	if started, err := s.AnswerSignals(e.ctx); err != nil || len(started) != 0 {
		t.Fatalf("the start is refused: %v, %v", started, err)
	}
	if g, _ := during.Load().(*ingestsvc.SourceSignal); g == nil || !g.Pending || g.Ref != "nudge/msg_1" {
		t.Fatalf("a reader sees the signal waiting while its run is made: %+v", g)
	}
	info, err := s.Source(e.ctx, "racing")
	if err != nil || info.Signal == nil || !info.Signal.Pending || info.Signal.Ref != "nudge/msg_1" || info.Signal.Refused == nil {
		t.Fatalf("the mark is back and the cause is told: %+v, %v", info.Signal, err)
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

// [REQ-1919]
// Where the signal that waits came from and the cause that refused its run are in the record, not in the memory of a server: when the server is stopped and another starts, the
// source says the same, and the run the new server starts for the mark says where the signal came from.
func TestSgnTheOriginAndTheRefusalOfASignalSurviveAServerThatIsStarted(t *testing.T) {
	e := svcOpen(t)
	e.sgnSource("kept")
	var held atomic.Bool
	held.Store(true)
	hold := func(c *ingestsvc.Config) {
		c.Clock = kernel.SystemClock{}
		c.ScheduleKG = "svc"
		c.SignalWindow = 50 * time.Millisecond
		c.Hold = func(string) bool { return held.Load() }
	}
	first, stop := e.svcService("srv-a", hold)
	if err := first.Signal(e.ctx, "kept", "nudge", "msg_1"); err != nil {
		t.Fatal(err)
	}
	if err := first.Signal(e.ctx, "kept", "nudge", "msg_2"); err != nil {
		t.Fatal(err)
	}
	svcEventually(t, "the refusal was not kept", func() bool {
		if _, err := first.AnswerSignals(e.ctx); err != nil {
			t.Fatal(err)
		}
		info, err := first.Source(e.ctx, "kept")
		return err == nil && info.Signal != nil && info.Signal.Refused != nil
	})
	stop()
	if err := first.Close(10 * time.Second); err != nil {
		t.Fatal(err)
	}

	second, _ := e.svcService("srv-b", hold)
	info, err := second.Source(e.ctx, "kept")
	if err != nil || info.Signal == nil || !info.Signal.Pending || info.Signal.Ref != "nudge/msg_1" || info.Signal.Refused == nil ||
		info.Signal.Refused.Code != string(ingestsvc.CodeSourceHeld) || info.Signal.Refused.Reason == "" || info.Signal.Refused.At.IsZero() {
		t.Fatalf("the new server says the same of the signal: %+v, %v", info.Signal, err)
	}
	held.Store(false)
	var no ingestsvc.RunID
	svcEventually(t, "the new server did not start the run of the mark", func() bool {
		started, err := second.AnswerSignals(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(started) == 1 {
			no = started[0]
		}
		return len(started) == 1
	})
	run, err := second.Get(e.ctx, no)
	if err != nil || run.Trigger != ingest.TriggerWebhookSignal || run.TriggerRef != "nudge/msg_1" {
		t.Fatalf("the run says where the signal came from, though another server took it: %+v, %v", run, err)
	}
	e.sgnEnd(second, no)
	if info, _ := second.Source(e.ctx, "kept"); info.Signal == nil || info.Signal.Pending || info.Signal.Refused != nil {
		t.Fatalf("nothing waits and no cause stays once the run started: %+v", info.Signal)
	}
}
