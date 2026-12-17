package pgingest

import (
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-1816] A warning told after the end of a run is kept with the run, in its counts, in the order it was told; the words are taken out of the shapes of a
// secret; one of the same code and dataset is replaced, not added again; and the other things the counts keep are left as they are.
func TestWroAWarningToldAfterTheEndIsKeptWithTheRunAndReadBack(t *testing.T) {
	e, kg := pgiOpenKG(t)
	rrqPut(t, e, kg, "src_a")
	l, err := e.st.OpenRunAsked(e.ctx, ingest.RunOpen{KG: kg.ID, Source: "src_a", Owner: "srv-a", Term: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.KeepTime(e.ctx, l, "receive", 7); err != nil {
		t.Fatal(err)
	}
	if err := e.st.EndRun(e.ctx, l, ingest.RunEnd{Stage: ingest.RunSucceeded}); err != nil {
		t.Fatal(err)
	}
	if r, err := e.st.ReadRun(e.ctx, l.No); err != nil || len(r.Totals.Warnings) != 0 {
		t.Fatalf("a run that was told nothing has %v: %v", r.Totals.Warnings, err)
	}
	first := ingest.RunWarning{Code: ingest.WarnGraphCopy, CauseCode: "falkordb_query_failed", Cause: "ERR Out of memory with password=hunter2hunter2"}
	if err := e.st.AddRunWarning(e.ctx, l.No, first); err != nil {
		t.Fatal(err)
	}
	other := ingest.RunWarning{Code: "unreadable_lines", Dataset: "ds_a", CauseCode: "invalid_json", Cause: "line 3"}
	if err := e.st.AddRunWarning(e.ctx, l.No, other); err != nil {
		t.Fatal(err)
	}
	// the copy is tried again and fails with other words: the warning of the same code is the new one, and is told last
	first.Cause = "ERR Out of memory, again"
	if err := e.st.AddRunWarning(e.ctx, l.No, first); err != nil {
		t.Fatal(err)
	}
	r, err := e.st.ReadRun(e.ctx, l.No)
	if err != nil {
		t.Fatal(err)
	}
	got := r.Totals.Warnings
	if len(got) != 2 || got[0] != other || got[1] != first {
		t.Fatalf("the warnings are %+v", got)
	}
	if r.Totals.Times["receive"] != 7 || r.Stage != ingest.RunSucceeded {
		t.Errorf("what the counts kept before is changed: %+v %s", r.Totals.Times, r.Stage)
	}
	// the words that reach the record are cleaned whoever wrote them
	secret := ingest.RunWarning{Code: "x_warning", Cause: "Authorization: Bearer abcdef123456 was refused"}
	if err := e.st.AddRunWarning(e.ctx, l.No, secret); err != nil {
		t.Fatal(err)
	}
	if text := e.text(t, `SELECT counts::text FROM sync_run WHERE run_no = $1`, l.No); strings.Contains(text, "abcdef123456") {
		t.Errorf("a secret is kept in the counts: %s", text)
	}
	// a run that is not there and a warning that has no code are refused
	if err := e.st.AddRunWarning(e.ctx, l.No+100, first); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Errorf("a run that is not there: %v", err)
	}
	if err := e.st.AddRunWarning(e.ctx, l.No, ingest.RunWarning{}); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a warning without a code: %v", err)
	}
}

// [REQ-1818] The words of why the last copy of a KG failed are kept in the state of the copy, taken out of the shapes of a secret, read back as they were kept, and
// gone when the next try goes through.
func TestWroTheCauseOfTheLastCopyIsKeptWithItsStateAndGoneWhenTheNextTryGoesThrough(t *testing.T) {
	e, kg := pgiOpenKG(t)
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	failed := graph.ExportState{Graph: "praxium_main", Code: "falkordb_query_failed", At: at, Cause: "ERR Out of memory with password=hunter2hunter2"}
	if err := e.st.KeepExport(e.ctx, kg.ID, "falkordb:a", failed); err != nil {
		t.Fatal(err)
	}
	got, ok, err := e.st.ExportState(e.ctx, kg.ID, "falkordb:a")
	if err != nil || !ok || got.OK || !strings.Contains(got.Cause, "Out of memory") || strings.Contains(got.Cause, "hunter2hunter2") {
		t.Fatalf("the failed state reads %+v %v %v", got, ok, err)
	}
	if err := e.st.KeepExport(e.ctx, kg.ID, "falkordb:a", graph.ExportState{OK: true, Graph: "praxium_main", At: at}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := e.st.ExportState(e.ctx, kg.ID, "falkordb:a"); !got.OK || got.Cause != "" {
		t.Errorf("a try that went through keeps no cause: %+v", got)
	}
}
