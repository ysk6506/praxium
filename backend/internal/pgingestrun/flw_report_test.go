package pgingestrun

import (
	"context"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"strings"
	"testing"
	"time"
)

// [REQ-991]
func TestFlwTheReportOfARunCountsItsStepsAndItsProblemsByKindAndHoldsNoValueOfTheSource(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.RcpVolatileMapping(t)))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	texts := pgingestrig.PgiAll()
	// a power state that is not one, and a row whose identity cells are empty
	texts["ds_servers"] = "asset_id,serial,manufacturer,rack_tag,power_state\nSV1,sn1,Zorvane,RK1,maybe\nSV2,sn2,Zorvane,RK2,off\nSV9,,,RK2,on\n"
	res := pgingestrig.FlwWhole(v, t, texts, pgingestrig.RdfT0)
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
func TestFlwTheWritesOfTheRunnerAreTheRunsAndTheJobsOfItsRecordAreTheOnesTheRunnerKnows(t *testing.T) {
	if ingest.RunJobRawDiff != int(pgschema.CalcJobRawDiff) || ingest.RunJobIdentify != int(pgschema.CalcJobIdentify) || ingest.RunJobExpand != int(pgschema.CalcJobExpand) ||
		ingest.RunJobRecompute != int(pgschema.CalcJobRecompute) || ingest.RunJobIsolate != int(pgschema.CalcJobIsolate) || ingest.RunJobDiff != int(pgschema.CalcJobDiff) {
		t.Fatal("the jobs of the computing the runner knows are not the ones the record keeps")
	}
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	ctx := s.E.Ctx
	if _, err := s.E.St.RunTotals(ctx, 999); !pgingestrig.PgiCodeIs(err, kernel.CodeNotFound) {
		t.Errorf("the counts of a run that is not there: %v", err)
	}
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	l := pgingestrig.FlwOpen(v, t)
	stale := l
	stale.Attempt++
	if _, err := s.E.St.FixRunTime(ctx, stale, pgingestrig.RdfT0); !pgingestrig.PgiCodeIs(err, ingest.CodeRunLeaseLost) {
		t.Errorf("the time of a run another server holds: %v", err)
	}
	if err := s.E.St.EndRunEmptied(ctx, stale, ingest.RunEnd{Stage: ingest.RunCanceled}); !pgingestrig.PgiCodeIs(err, ingest.CodeRunLeaseLost) {
		t.Errorf("the end of a run another server holds: %v", err)
	}
	if err := s.E.St.EndRunEmptied(ctx, l, ingest.RunEnd{Stage: ingest.RunFailed}); !pgingestrig.PgiCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a failure with no class: %v", err)
	}
	at, err := s.E.St.FixRunTime(ctx, l, pgingestrig.RdfT0)
	if err != nil || !at.Equal(pgingestrig.RdfT0) {
		t.Fatalf("the time of the run: %s %v", at, err)
	}
	if again, err := s.E.St.FixRunTime(ctx, l, pgingestrig.RdfT0.Add(time.Hour)); err != nil || !again.Equal(pgingestrig.RdfT0) {
		t.Errorf("the time of the run was written twice: %s %v", again, err)
	}
	if st, err := s.E.St.RunState(ctx, l.No); err != nil || !st.At.Equal(pgingestrig.RdfT0) || st.SrcNo != s.Ref.SrcNo || st.KG != s.Kg.ID || st.DefinitionSet != v.Plans.DefinitionSet() {
		t.Errorf("the state of the run: %+v %v", st, err)
	}
	if _, err := s.E.St.TallyProblems(ctx, l); !pgingestrig.PgiCodeIs(err, ingest.CodeRunStage) {
		t.Errorf("the problems of a run that is receiving: %v", err)
	}
	// a run that is received and then canceled before its computing: the receiving partition is emptied, the tables of the computation are
	// not the run's and are left
	if _, err := s.E.St.Receive(ctx, l, ingest.Intake{Reader: dfiParitySteps()[0], Plan: s.Plan}); err != nil {
		t.Fatal(err)
	}
	if err := s.E.St.EndRunEmptied(ctx, l, ingest.RunEnd{Stage: ingest.RunCanceled}); err != nil || stlEmpty(s, t) != 0 {
		t.Fatalf("the end of a run that received: %v", err)
	}
	if err := s.E.St.EndRunEmptied(ctx, l, ingest.RunEnd{Stage: ingest.RunCanceled}); !pgingestrig.PgiCodeIs(err, ingest.CodeRunStage) {
		t.Errorf("a run that is over is ended again: %v", err)
	}
	totals, err := s.E.St.RunTotals(ctx, l.No)
	if err != nil || len(totals.Receive) != 3 || totals.Receive[0].Records == 0 || totals.Diff.Rows != 0 || !totals.At.Equal(pgingestrig.RdfT0) {
		t.Errorf("the counts of a run that only received: %+v %v", totals, err)
	}
	for _, bad := range []string{`{"run":{"at":"yesterday"}}`, `{"run":5}`} {
		s.E.Exec(t, `UPDATE sync_run SET counts = $2::jsonb WHERE run_no = $1`, l.No, bad)
		if _, err := s.E.St.RunTotals(ctx, l.No); !pgingestrig.PgiCodeIs(err, kernel.CodeInternal) {
			t.Errorf("the counts %s: %v", bad, err)
		}
		if _, err := s.E.St.RunState(ctx, l.No); !pgingestrig.PgiCodeIs(err, kernel.CodeInternal) {
			t.Errorf("the state of the counts %s: %v", bad, err)
		}
	}
	s.E.Exec(t, `UPDATE sync_run SET counts = '{"diff":{"finished":true,"chain":"not hex"}}' WHERE run_no = $1`, l.No)
	if _, err := s.E.St.RunTotals(ctx, l.No); !pgingestrig.PgiCodeIs(err, kernel.CodeInternal) {
		t.Errorf("a fingerprint that is not one: %v", err)
	}
	s.E.Exec(t, `UPDATE sync_run SET definition_set_hash = '\x00'::bytea WHERE run_no = $1`, l.No)
	if _, err := s.E.St.RunState(ctx, l.No); !pgingestrig.PgiCodeIs(err, kernel.CodeInternal) {
		t.Errorf("a definition set that is not one: %v", err)
	}
}

// [REQ-989]
func TestFlwAComparisonThatBeginsAgainCountsAtTheTimeOfTheRunAndNotAtTheTimeOfTheServerThatTakesItOver(t *testing.T) {
	texts, at := dfiParitySteps()[0], pgingestrig.RdfT0
	ref := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	want := flwReportText(t, pgingestrig.FlwWhole(pgingestrig.FlwServerOf(ref, t, "server-a", nil), t, texts, at).Report)
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	ctx, cancel := context.WithCancel(s.E.Ctx)
	defer cancel()
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	s.E.St.IdentSeen = flwCutAt(2, cancel)
	l := pgingestrig.FlwOpen(v, t)
	if res, err := pgingestrig.FlwFlowOf(v, texts).Run(ctx, l, nil); err != nil || res.Left != ingest.LeftShutdown {
		t.Fatalf("the run came out as %+v: %v", res, err)
	}
	s.E.St.IdentSeen = nil
	// the tables of the computation are not the run's any more (as when it waited for a confirmation): it begins with the comparison
	s.E.Exec(t, fmt.Sprintf(`TRUNCATE "s_%d".%s`, s.Ref.KGNo, pgschema.TableCalcOwner))
	w := pgingestrig.FlwServerOf(s, t, "server-b", nil)
	w.Clock.Set(at.Add(30 * time.Hour))
	res, err := pgingestrig.FlwFlowOf(w, texts).Run(s.E.Ctx, flwTakeOver(w, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run taken over came out as %+v: %v", res, err)
	}
	if got := flwReportText(t, res.Report); got != want {
		t.Errorf("the report of the run that began its comparison again is\n%s\nand of a run that did not\n%s", got, want)
	}
	runAt := s.E.Text(t, `SELECT counts #>> '{run,at}' FROM sync_run WHERE run_no = $1`, l.No)
	if rawAt := s.E.Text(t, `SELECT counts #>> '{raw_diff,at}' FROM sync_run WHERE run_no = $1`, l.No); runAt != "2031-01-01T00:00:00Z" || rawAt != runAt {
		t.Errorf("the run has the time %s and its comparison counted at %s", runAt, rawAt)
	}
}
