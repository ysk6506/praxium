package ingestsvc_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// [REQ-180]
// A run that ends is told with the time it started and ended and the steps it took, as its record keeps them: the signals of the observability are made
// of these and of the report, and nothing is measured again.
func TestSvcARunIsToldWithTheTimeItTook(t *testing.T) {
	e := svcOpen(t)
	e.svcDefine()
	told := &svcChanges{}
	a, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Changed = told.tell })
	no, err := a.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	got := told.of(no)
	if len(got) != 1 {
		t.Fatalf("the run was told %d times", len(got))
	}
	r := got[0]
	if r.Started.IsZero() || r.Ended.IsZero() || r.Ended.Before(r.Started) {
		t.Errorf("the time of the run: %v to %v", r.Started, r.Ended)
	}
	if len(r.Times) == 0 {
		t.Errorf("the steps of the run took no time: %+v", r.Times)
	}
}
