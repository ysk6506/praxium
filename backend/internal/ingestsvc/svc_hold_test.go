package ingestsvc_test

import (
	"sync/atomic"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// [REQ-217]
// A source that an operator put on hold is refused at start before any run is opened, with its own code; a source that is not held runs; letting it go
// lets it run again.
func TestSvcASourceOnHoldStartsNoRun(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("leaked")
	e.svcDefineSmall("other")
	var held atomic.Bool
	held.Store(true)
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Hold = func(source string) bool { return source == "leaked" && held.Load() }
	})
	_, err := s.Start(e.ctx, "svc", "leaked", nil)
	if !svcCodeIs(err, ingestsvc.CodeSourceHeld) {
		t.Fatalf("a held source: %v", err)
	}
	if runs, err := s.List(e.ctx, ingestsvc.Filter{Source: "leaked", Limit: 10}); err != nil || len(runs.Runs) != 0 {
		t.Errorf("a run was opened: %+v %v", runs, err)
	}
	no, err := s.Start(e.ctx, "svc", "other", []string{"first_apply"})
	if err != nil {
		t.Fatalf("a source that is not held: %v", err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Errorf("the run came out as %+v: %v", d.res, d.err)
	}
	held.Store(false)
	no, err = s.Start(e.ctx, "svc", "leaked", []string{"first_apply"})
	if err != nil {
		t.Fatalf("a source let go: %v", err)
	}
	if d := e.svcAwait(no); d.err != nil {
		t.Errorf("the run after the release: %v", d.err)
	}
}
