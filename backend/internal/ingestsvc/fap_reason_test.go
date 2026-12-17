package ingestsvc_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// [REQ-1844] A run that the first-run hold turns into an after-confirmation run keeps the reason in the run, and the reason is read back from the ledger; the runs
// of a source that no set reaches have none.
func TestFapTheHeldFirstRunKeepsItsReason(t *testing.T) {
	e := svcOpen(t)
	e.svcDefine()
	e.svcDefineSmall("other")
	rec := &fapRecord{pending: map[string]string{"src_inv": "R3"}}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.FirstApply = rec })
	no, err := s.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.Left != ingest.LeftAwaiting {
		t.Fatalf("the reached source waits: %+v %v", d.res, d.err)
	}
	run, err := s.Get(e.ctx, no)
	if err != nil || run.ApplyReason != ingest.ApplyReasonFirstRun || run.ApplyMode != ingest.ApplyAfterConfirmation {
		t.Fatalf("the run says why it waits: %+v %v", run, err)
	}
	other, err := s.Start(e.ctx, "svc", "other", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(other); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("a source that no set reaches is applied: %+v %v", d.res, d.err)
	}
	if run, err = s.Get(e.ctx, other); err != nil || run.ApplyReason != "" {
		t.Fatalf("a run that is applied has no reason: %+v %v", run, err)
	}
}
