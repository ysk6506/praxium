package ingestsvc_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-438]
// A source whose definition says "disabled" is not run: a start is refused before any run is opened, with its own code, and the source is
// run again once its definition no longer says so. Another source is not stopped by it.
func TestSvcADisabledSourceIsNotRun(t *testing.T) {
	e := svcOpen(t)
	src, m := svcSmallSource("stopped")
	src = strings.Replace(src, `"adapter":"file"`, `"adapter":"file","disabled":true`, 1)
	e.src.svcAdd(svcPlan(t, e.reg, src, m), svcSmallRows("stopped"))
	e.svcDefineSmall("going")
	s, _ := e.svcService("srv-a", nil)

	_, err := s.Start(e.ctx, "svc", "stopped", nil)
	if !svcCodeIs(err, ingestsvc.CodeSourceDisabled) || kernel.CodeOf(err) == ingest.CodeRunOpen {
		t.Fatalf("a start of a source that is stopped: %v", err)
	}
	if runs, err := s.List(e.ctx, ingestsvc.Filter{Source: "stopped", Limit: 10}); err != nil || len(runs.Runs) != 0 {
		t.Errorf("a run was opened: %+v %v", runs, err)
	}
	no, err := s.Start(e.ctx, "svc", "going", []string{"first_apply"})
	if err != nil {
		t.Fatalf("a source that is not stopped: %v", err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Errorf("the run came out as %+v: %v", d.res, d.err)
	}
	infos, err := s.Sources(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range infos {
		if in.ID == "stopped" != in.Disabled {
			t.Errorf("the source %s says disabled=%v", in.ID, in.Disabled)
		}
	}
}
