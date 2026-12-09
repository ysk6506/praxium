package ingestsvc_test

import (
	"context"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// svcDownReader is a reader of a source that is down: every read and every check fails the way a passing trouble does.
type svcDownReader struct{}

func (svcDownReader) ReadPages(context.Context, string, ingest.Dataset, ingest.PageOptions) iter.Seq2[ingest.Page, error] {
	return func(yield func(ingest.Page, error) bool) {
		yield(ingest.Page{}, svcClassed{class: ingest.EndTransient})
	}
}

func (svcDownReader) Check(context.Context, string, ingest.Dataset) ingest.CheckResult {
	return ingest.CheckResult{Kind: ingest.CheckTransient, Message: "the source is down"}
}

// [REQ-112]
// A source with windows is run inside them only: a start outside is refused before any run is opened, with its own code, and the same
// start inside one is run. A check of the connections leaves a source outside its windows alone.
func TestSvcASourceIsRunInsideItsWindowsOnly(t *testing.T) {
	e := svcOpen(t)
	src, m := svcSmallSource("night")
	src = strings.Replace(src, `"adapter":"file"`, `"adapter":"file","windows":[{"from":"10:00","to":"11:00"}]`, 1)
	e.src.svcAdd(svcPlan(t, e.reg, src, m), svcSmallRows("night"))
	clock := kernel.NewManualClock(svcT0) // 09:00
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Clock = clock })

	_, err := s.Start(e.ctx, "svc", "night", nil)
	if !svcCodeIs(err, ingestsvc.CodeOutsideWindow) {
		t.Fatalf("a start before the window: %v", err)
	}
	if runs, err := s.List(e.ctx, ingestsvc.Filter{Source: "night", Limit: 10}); err != nil || len(runs.Runs) != 0 {
		t.Errorf("a run was opened: %+v %v", runs, err)
	}
	s.CheckSources(e.ctx)
	if _, ok := s.Connection("night"); ok {
		t.Error("a source outside its windows was checked")
	}
	if _, err := clock.Advance(90 * time.Minute); err != nil { // 10:30
		t.Fatal(err)
	}
	no, err := s.Start(e.ctx, "svc", "night", []string{"first_apply"})
	if err != nil {
		t.Fatalf("a start inside the window: %v", err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Errorf("the run came out as %+v: %v", d.res, d.err)
	}
	s.CheckSources(e.ctx)
	if c, ok := s.Connection("night"); !ok || c.Kind != ingest.CheckOK {
		t.Errorf("the check inside the window: %+v %v", c, ok)
	}
}

// [REQ-112] [REQ-174]
// A source whose checks fail again and again is cut off, and a start of it is refused with its own code and when it is let through again;
// a source that is well is not touched; after the wait one check is let through, and when it works the source is run again.
func TestSvcASourceThatFailsTheChecksAgainAndAgainIsLeftAlone(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("down")
	good := e.svcDefineSmall("well")
	clock := kernel.NewManualClock(svcT0)
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Clock = clock })
	fine := e.src.readers["down"]
	e.src.mu.Lock()
	e.src.readers["down"] = svcDownReader{}
	e.src.mu.Unlock()

	for i := 0; i < ingest.BreakerThreshold; i++ {
		s.CheckSources(e.ctx)
	}
	conn, ok := s.Connection("down")
	if !ok || conn.Kind != ingest.CheckTransient || !conn.CheckedAt.Equal(svcT0) {
		t.Fatalf("how the check came out: %+v %v", conn, ok)
	}
	if c, ok := s.Connection("well"); !ok || c.Kind != ingest.CheckOK {
		t.Errorf("a source that is well: %+v %v", c, ok)
	}
	until, open := s.BreakerOpenUntil("down")
	if !open || !until.Equal(svcT0.Add(ingest.BreakerCooldown)) {
		t.Fatalf("the breaker: %v %v", until, open)
	}
	if _, err := s.Start(e.ctx, "svc", "down", nil); !svcCodeIs(err, ingestsvc.CodeBreakerOpen) || !strings.Contains(err.Error(), until.UTC().Format(time.RFC3339)) {
		t.Fatalf("a start of a source that is cut off: %v", err)
	}
	infos, err := s.Sources(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range infos {
		if (in.ID == "down") != !in.BreakerUntil.IsZero() || (in.ID == "down") != (in.Connection != nil && in.Connection.Kind == ingest.CheckTransient) {
			t.Errorf("the source %s says %v and %+v", in.ID, in.BreakerUntil, in.Connection)
		}
	}
	reads := good.svcReads()
	s.CheckSources(e.ctx) // while it is cut off nothing asks the source
	if c, _ := s.Connection("down"); !c.CheckedAt.Equal(svcT0) {
		t.Errorf("a source that is cut off was checked: %+v", c)
	}
	_ = reads

	e.src.mu.Lock()
	e.src.readers["down"] = fine
	e.src.mu.Unlock()
	if _, err := clock.Advance(ingest.BreakerCooldown); err != nil {
		t.Fatal(err)
	}
	s.CheckSources(e.ctx)
	if c, _ := s.Connection("down"); c.Kind != ingest.CheckOK {
		t.Errorf("the check after the wait: %+v", c)
	}
	no, err := s.Start(e.ctx, "svc", "down", []string{"first_apply"})
	if err != nil {
		t.Fatalf("a start after the source worked again: %v", err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Errorf("the run came out as %+v: %v", d.res, d.err)
	}
}

// [REQ-112]
// Runs that fail again and again cut the source off as the checks do.
func TestSvcRunsThatFailAgainAndAgainCutTheSourceOff(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("down")
	s, _ := e.svcService("srv-a", nil)
	e.src.mu.Lock()
	e.src.readers["down"] = svcDownReader{}
	e.src.mu.Unlock()
	for i := 0; i < ingest.BreakerThreshold; i++ {
		no, err := s.Start(e.ctx, "svc", "down", []string{"first_apply"})
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		if d := e.svcAwait(no); d.res.End.Stage != ingest.RunFailed {
			t.Fatalf("run %d came out as %+v: %v", i, d.res, d.err)
		}
	}
	if _, err := s.Start(e.ctx, "svc", "down", nil); !svcCodeIs(err, ingestsvc.CodeBreakerOpen) {
		t.Errorf("a start after five failed runs: %v", err)
	}
}
