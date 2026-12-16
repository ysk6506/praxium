package pgingest

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-1420] [REQ-1421]
func TestCseAFailedRunKeepsTheCauseOfItsEndInItsCountsAndAReaderIsGivenIt(t *testing.T) {
	e, kg := pgiOpenKG(t)
	rrqPut(t, e, kg, "src_a")
	rrqPut(t, e, kg, "src_b")
	l, err := e.st.OpenRunAsked(e.ctx, ingest.RunOpen{KG: kg.ID, Source: "src_a", Owner: "srv-a", Term: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cause := ingest.CauseText(errorString("the rebuild failed: Authorization: Bearer abcdef123456"))
	end := ingest.RunEnd{Stage: ingest.RunFailed, Class: ingest.EndProduct, Code: "internal", Reason: "a fixed sentence", Cause: cause}
	if err := e.st.EndRun(e.ctx, l, end); err != nil {
		t.Fatal(err)
	}
	r, err := e.st.ReadRun(e.ctx, l.No)
	if err != nil || r.EndReason != "a fixed sentence" || !strings.Contains(r.EndCause, "the rebuild failed") || strings.Contains(r.EndCause, "abcdef123456") {
		t.Fatalf("the run reads %q and %q: %v", r.EndReason, r.EndCause, err)
	}
	// a run that did not fail has none, and the words that reach the record are cleaned once more whoever wrote them
	ok := e.open(t, kg, "src_b", "srv-a")
	if err := e.st.EndRun(e.ctx, ok, ingest.RunEnd{Stage: ingest.RunSucceeded}); err != nil {
		t.Fatal(err)
	}
	if r, err := e.st.ReadRun(e.ctx, ok.No); err != nil || r.EndCause != "" {
		t.Errorf("a run that succeeded has the cause %q: %v", r.EndCause, err)
	}
}

type errorString string

func (e errorString) Error() string { return string(e) }

// [REQ-1422]
func TestCseTheLinesThatCouldNotBeReadAreNamedInTheCountsOfTheRunWithTheirReason(t *testing.T) {
	e, kg := pgiOpenKG(t)
	plan := pgiPlan(t, pgiSourceJSON, pgiMappingJSON)
	ref := e.attach(t, kg, plan)
	lease := e.open(t, kg, plan.Source.ID, "server-a")
	texts := pgiAll()
	texts["ds_places"] = "row_id,site,building,floor,room,rack,tag\n1,HQ,B1,F1,R1,rack a,RK1\n,HQ,B1,F1,R1,rack b,RK2\n"
	pgiReceive(t, e, plan, ref, lease, texts, ingest.PageOptions{MaxRows: 10})
	counts := e.text(t, `SELECT counts #>> '{receive,datasets}' FROM sync_run WHERE run_no = $1`, lease.No)
	var lines []datasetCount
	if err := json.Unmarshal([]byte(counts), &lines); err != nil {
		t.Fatalf("%v %s", err, counts)
	}
	var places datasetCount
	for _, d := range lines {
		if d.Dataset == "ds_places" {
			places = d
		}
	}
	if places.Unreadable != 1 || len(places.Samples) != 1 {
		t.Fatalf("ds_places: %+v", places)
	}
	s := places.Samples[0]
	if s.Kind != ingest.ProblemUnreadable || s.Line != 3 || s.Column == "" || !strings.Contains(s.Text, s.Column) || s.Code != "missing_natural_key" {
		t.Errorf("the sample: %+v", s)
	}
	run, err := e.st.ReadRun(e.ctx, lease.No)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range run.Totals.Receive {
		found = found || (d.Dataset == "ds_places" && len(d.Samples) == 1)
	}
	if !found {
		t.Errorf("a reader of the run is not given the sample: %+v", run.Totals.Receive)
	}
}
