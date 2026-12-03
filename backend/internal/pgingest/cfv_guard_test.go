package pgingest

import (
	"encoding/json"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// cfvGuardText is reasons of the safeguards as JSON.
func cfvGuardText(t *testing.T, reasons []ingest.GuardReason) string {
	t.Helper()
	b, err := json.Marshal(reasons)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The reasons the safeguards found are kept for every run they judged (ADR-0154): a run they let go on keeps them, each with stop false,
// where a run they stopped keeps its own; the runner gives them with the result, and a reader of the run reads them.
//
// [REQ-994]
func TestCfvTheReasonsOfTheSafeguardsAreKeptForARunTheyLetGoOnAsForARunTheyStopped(t *testing.T) {
	texts := dfiParitySteps()[0]
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	// the service stops the first apply: the reason stopped it
	stopped, res := grdGo(v, t, texts, grdAt(0), grdSafeguard(s, t, ingest.ServicePolicy))
	if res.End.Stage != ingest.RunCanceled || cfvGuardText(t, res.Guard) != `[{"code":"first_apply","stop":true}]` {
		t.Fatalf("the stopped run: %+v", res)
	}
	// the same run accepted, and the command line, let it go: the reason is kept with stop false
	accepted, res := grdGo(v, t, texts, grdAt(1), grdSafeguard(s, t, ingest.ServicePolicy, ingest.GuardFirstApply))
	if res.End.Stage != ingest.RunSucceeded || cfvGuardText(t, res.Guard) != `[{"code":"first_apply","stop":false}]` {
		t.Fatalf("the accepted run: %+v", res)
	}
	if got := grdCounts(s, t, accepted.No, "guard"); got != `[{"code": "first_apply", "stop": false}]` {
		t.Errorf("the record of the accepted run keeps %s", got)
	}
	for no, want := range map[int64]string{stopped.No: `[{"code":"first_apply","stop":true}]`, accepted.No: `[{"code":"first_apply","stop":false}]`} {
		rec, err := s.e.st.ReadRun(s.e.ctx, no)
		if err != nil || cfvGuardText(t, rec.Totals.Guard) != want {
			t.Errorf("a reader of the run %d reads %+v: %v", no, rec.Totals.Guard, err)
		}
	}
	// a run with no reason keeps none, and one with no guard too
	_, res = grdGo(v, t, texts, grdAt(2), grdSafeguard(s, t, ingest.ServicePolicy))
	if res.End.Stage != ingest.RunSucceeded || len(res.Guard) != 0 {
		t.Errorf("a run the safeguards found no reason for: %+v", res)
	}
	none, res := grdGo(v, t, texts, grdAt(3), nil)
	if res.End.Stage != ingest.RunSucceeded || len(res.Guard) != 0 || grdCounts(s, t, none.No, "guard") != "" {
		t.Errorf("a run with no guard: %+v", res)
	}
	// the write is the lease's: another attempt, a run that is not computing and a text that is no JSON are refused
	l := flwOpen(v, t)
	if err := s.e.st.KeepGuard(s.e.ctx, l, `[]`); kernel.CodeOf(err) != ingest.CodeRunStage {
		t.Errorf("a run that is receiving: %v", err)
	}
	other := l
	other.Attempt++
	if err := s.e.st.KeepGuard(s.e.ctx, other, `[]`); kernel.CodeOf(err) != ingest.CodeRunLeaseLost {
		t.Errorf("another attempt: %v", err)
	}
	if err := s.e.st.KeepGuard(s.e.ctx, l, `[{`); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a text that is no JSON: %v", err)
	}
}
