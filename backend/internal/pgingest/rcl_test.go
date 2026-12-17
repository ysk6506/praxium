package pgingest

import (
	"testing"
	"time"
)

// [REQ-714]
// A cancel is kept while a step of the computation holds the row of the run: the step updates the row of its run and goes on running statements in the same
// transaction (minutes, on a large KG), and the ask neither waits for that row nor fails with a lock timeout. It is kept and read at once, so that the runner sees
// it between its steps. Every helper starts with rcl.
func TestRclACancelIsKeptWhileAStepHoldsTheRowOfTheRun(t *testing.T) {
	e, kg := pgiOpenKG(t)
	rrqPut(t, e, kg, "src_a")
	l := rrqOpen(t, e, kg, "src_a", "srv-a")
	hold, err := e.admin.BeginTx(e.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback() }()
	if _, err := hold.ExecContext(e.ctx, `UPDATE sync_run SET updated_at = now() WHERE run_no = $1`, l.No); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if err := e.st.AskCancel(e.ctx, l.No); err != nil {
		t.Fatalf("a cancel while a step holds the row of the run: %v", err)
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("the cancel waited %s for the row the step holds", took)
	}
	if asked, err := e.st.CancelAsked(e.ctx, l.No); err != nil || !asked {
		t.Errorf("the cancel is not kept: %v %v", asked, err)
	}
}
