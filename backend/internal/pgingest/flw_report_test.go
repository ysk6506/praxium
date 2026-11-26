package pgingest

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The report of a run on a real server (ADR-0129): counts and codes, and no value of the source; and the time of a run, which a comparison
// that begins again counts at.

// [REQ-991]
func TestFlwTheReportOfARunCountsItsStepsAndItsProblemsByKindAndHoldsNoValueOfTheSource(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, pgiSourceJSON, rcpVolatileMapping(t)))
	v := flwServerOf(s, t, "server-a", nil)
	texts := pgiAll()
	// a power state that is not one, and a row whose identity cells are empty
	texts["ds_servers"] = "asset_id,serial,manufacturer,rack_tag,power_state\nSV1,sn1,Zorvane,RK1,maybe\nSV2,sn2,Zorvane,RK2,off\nSV9,,,RK2,on\n"
	res := flwWhole(v, t, texts, rdfT0)
	text := flwReportText(t, res.Report)
	for _, value := range []string{"SV1", "SV9", "sn1", "Zorvane", "RK1", "maybe", "vm one", "u-1", "rack a", "HQ"} {
		if strings.Contains(text, value) {
			t.Errorf("the report holds %q, a value of the source: %s", value, text)
		}
	}
	problems := map[string]int{}
	for _, p := range res.Report.Problems {
		problems[p.Code] = p.Count
	}
	if problems[pgschema.ProblemInvalidValue] != 1 || problems[pgschema.ProblemMissingIdentity] == 0 {
		t.Errorf("the problems of the run are %v", res.Report.Problems)
	}
	if res.Report.At != "2031-01-01T00:00:00Z" || len(res.Report.Datasets) != 3 || res.Report.Coverage.Complete != 3 || res.Report.Diff.Rows == 0 ||
		len(res.Report.Diff.Fingerprint) != ingest.FingerprintDigits || res.Report.Identify.NewObjects == 0 {
		t.Errorf("the report: %s", text)
	}
}

// [REQ-989]
func TestFlwAComparisonThatBeginsAgainCountsAtTheTimeOfTheRunAndNotAtTheTimeOfTheServerThatTakesItOver(t *testing.T) {
	texts, at := dfiParitySteps()[0], rdfT0
	ref := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	want := flwReportText(t, flwWhole(flwServerOf(ref, t, "server-a", nil), t, texts, at).Report)
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	ctx, cancel := context.WithCancel(s.e.ctx)
	defer cancel()
	v := flwServerOf(s, t, "server-a", nil)
	s.e.st.identSeen = flwCutAt(2, cancel)
	l := flwOpen(v, t)
	if res, err := flwFlowOf(v, texts).Run(ctx, l, nil); err != nil || res.Left != ingest.LeftShutdown {
		t.Fatalf("the run came out as %+v: %v", res, err)
	}
	s.e.st.identSeen = nil
	// the tables of the computation are not the run's any more (as when it waited for a confirmation): it begins with the comparison
	s.e.exec(t, fmt.Sprintf(`TRUNCATE "s_%d".%s`, s.ref.KGNo, pgschema.TableCalcOwner))
	w := flwServerOf(s, t, "server-b", nil)
	w.clock.Set(at.Add(30 * time.Hour))
	res, err := flwFlowOf(w, texts).Run(s.e.ctx, flwTakeOver(w, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run taken over came out as %+v: %v", res, err)
	}
	if got := flwReportText(t, res.Report); got != want {
		t.Errorf("the report of the run that began its comparison again is\n%s\nand of a run that did not\n%s", got, want)
	}
	runAt := s.e.text(t, `SELECT counts #>> '{run,at}' FROM sync_run WHERE run_no = $1`, l.No)
	if rawAt := s.e.text(t, `SELECT counts #>> '{raw_diff,at}' FROM sync_run WHERE run_no = $1`, l.No); runAt != "2031-01-01T00:00:00Z" || rawAt != runAt {
		t.Errorf("the run has the time %s and its comparison counted at %s", runAt, rawAt)
	}
}
