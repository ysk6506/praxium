package pgingestrun

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
	"time"
)

// grdCutAt is a hook that cancels the context at the n-th statement of the name given it is told (from 1), as a server that goes down.
func grdCutAt(what string, n int, cancel context.CancelFunc) pgingest.IdentObserver {
	seen := 0
	return func(_ *sql.Tx, w, _ string, _ []any) {
		if w == what {
			if seen++; seen == n {
				cancel()
			}
		}
	}
}

// grdLeave runs a run of the texts at the time until the context the hook cancels is canceled: the run is left where it is.
func grdLeave(v *pgingestrig.FlwServer, t *testing.T, texts pgingestrig.PgiTexts, at time.Time, set func(*pgingest.Store, pgingest.IdentObserver), what string, n int) ingest.RunLease {
	t.Helper()
	ctx, cancel := context.WithCancel(v.S.E.Ctx)
	defer cancel()
	set(v.S.E.St, grdCutAt(what, n, cancel))
	defer set(v.S.E.St, nil)
	v.Clock.Set(at)
	v.Guard = nil
	l := pgingestrig.FlwOpen(v, t)
	if res, err := pgingestrig.FlwFlowOf(v, texts).Run(ctx, l, nil); err != nil || res.Left != ingest.LeftShutdown {
		t.Fatalf("the run cut at %s came out as %+v: %v", what, res, err)
	}
	return l
}

func grdIdentSeen(st *pgingest.Store, o pgingest.IdentObserver) { st.IdentSeen = o }

func grdStlSeen(st *pgingest.Store, o pgingest.IdentObserver) { st.StlSeen = o }

// [REQ-996] [REQ-477] [REQ-417]
func TestGrdARunDiscardedInItsCleaningKeepsWhatItAppliedAndTheNextRunComputesEverythingWithoutUndoingIt(t *testing.T) {
	steps := dfiParitySteps()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	pgingestrig.GrdGo(v, t, steps[0], pgingestrig.GrdAt(0), nil)
	// the second run is left in its cleaning (its apply and its volatile values are done), as one whose cleaning failed
	l := grdLeave(v, t, steps[1], pgingestrig.GrdAt(1), grdStlSeen, "take away the problems of what the run computed", 1)
	if flwStage(s, t, l.No) != ingest.RunSettling || pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)) != flwFrozen[1] {
		t.Fatalf("the run was left %s with the KG %s", flwStage(s, t, l.No), pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)))
	}
	applied := pgingestrig.GrdContent(s, t)
	w := pgingestrig.FlwServerOf(s, t, "server-b", nil)
	held := flwTakeOver(w, t, l.No)
	end, err := pgingestrig.FlwFlowOf(w, steps[1]).Discard(s.E.Ctx, held)
	want := ingest.RunEnd{Stage: ingest.RunDiscarded, Code: string(ingest.CodeRunDiscarded), Full: true}
	if err != nil || end != want || flwStage(s, t, l.No) != ingest.RunDiscarded || stlEmpty(s, t) != 0 || grdMarks(s, t) != "true true" {
		t.Fatalf("the discard came out as %+v (%v), the run %s, %d staged rows, the marks %s", end, err, flwStage(s, t, l.No), stlEmpty(s, t), grdMarks(s, t))
	}
	if pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)) != flwFrozen[1] {
		t.Errorf("the discard took back what the run applied: %s", pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)))
	}
	if _, err := pgingestrig.FlwFlowOf(w, steps[1]).Discard(s.E.Ctx, held); err == nil {
		t.Error("a run that is over was discarded again")
	}
	// the next run (the same capture, nothing waited for retires yet) computes everything from what is kept and leaves the KG the run applied
	// (its objects, the ends of its links and its identifiers), not the one before it
	l, res := pgingestrig.GrdGo(w, t, steps[2], pgingestrig.GrdAt(2), nil)
	if res.End.Stage != ingest.RunSucceeded || pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "true" || pgingestrig.GrdContent(s, t) != applied || grdMarks(s, t) != "false false" {
		t.Errorf("the run after the discard came out as %s, computing everything %s, the marks %s, the KG\n%s\nand as the discarded run applied it\n%s", res.End.Stage,
			pgingestrig.GrdCounts(s, t, l.No, "identify,full"), grdMarks(s, t), pgingestrig.GrdContent(s, t), applied)
	}
	if pgingestrig.GrdContent(s, t) == "" || pgingestrig.FlwHashText(pgingestrig.FlwHead(w, t)) == flwFrozen[0] {
		t.Error("the KG after the discard is the one before the run that was discarded")
	}
	pgingestrig.FlwHead(w, t) // the KG is what its head says
}

// [REQ-996] [REQ-477]
func TestGrdARunDiscardedBeforeItsApplyLeavesWhatIsKeptAndTheMarksAsTheyWere(t *testing.T) {
	steps := dfiParitySteps()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	pgingestrig.GrdGo(v, t, steps[0], pgingestrig.GrdAt(0), nil)
	before := grdPermanent(s, t)
	l := grdLeave(v, t, steps[1], pgingestrig.GrdAt(1), grdIdentSeen, "seed end", 1)
	end, err := pgingestrig.FlwFlowOf(v, steps[1]).Discard(s.E.Ctx, flwTakeOver(v, t, l.No))
	if err != nil || end != (ingest.RunEnd{Stage: ingest.RunDiscarded, Code: string(ingest.CodeRunDiscarded)}) || stlEmpty(s, t) != 0 {
		t.Fatalf("the discard of a run that computes came out as %+v: %v", end, err)
	}
	if after := grdPermanent(s, t); after != before || pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)) != flwFrozen[0] {
		t.Errorf("the discard before the apply changed what is kept or the KG:\n%s\n%s", before, after)
	}
}

// [REQ-995] [REQ-996]
func TestGrdTheMarksAreKeptOnceForARunAndARunNotHeldOrMarksDamagedAreRefused(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	l := pgingestrig.FlwOpen(v, t)
	tx, err := s.E.Admin.BeginTx(s.E.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	first, err := pgingest.FixMarks(s.E.Ctx, tx, s.Ref.KGNo, l)
	if err != nil || !first.First || !first.FullCompute || len(first.Marked) != 1 || first.Generation != 1 {
		t.Fatalf("the marks of a new source: %+v %v", first, err)
	}
	// the marks are kept once: a source marked later is not seen by the run
	if _, err := tx.Exec(`UPDATE source_state SET full_receive = false, full_compute = false WHERE src_no = $1`, s.Ref.SrcNo); err != nil {
		t.Fatal(err)
	}
	if again, err := pgingest.FixMarks(s.E.Ctx, tx, s.Ref.KGNo, l); err != nil || !again.FullCompute || !again.FullReceive {
		t.Errorf("the marks were read again: %+v %v", again, err)
	}
	stale := l
	stale.Attempt++
	if _, err := pgingest.FixMarks(s.E.Ctx, tx, s.Ref.KGNo, stale); !pgingestrig.PgiCodeIs(err, ingest.CodeRunLeaseLost) {
		t.Errorf("the marks of a run another attempt holds: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"marks": 5}`, `{"marks": {"full_compute": "yes"}}`} {
		s.E.Exec(t, `UPDATE sync_run SET counts = $2::jsonb WHERE run_no = $1`, l.No, bad)
		if _, err := s.E.St.RunState(s.E.Ctx, l.No); !pgingestrig.PgiCodeIs(err, kernel.CodeInternal) {
			t.Errorf("the state of the marks %s: %v", bad, err)
		}
		if _, err := pgingest.MarksOf([]byte(bad[10 : len(bad)-1])); !pgingestrig.PgiCodeIs(err, kernel.CodeInternal) {
			t.Errorf("the marks %s were read", bad)
		}
	}
	if m, err := pgingest.MarksOf(nil); err != nil || m.FullCompute {
		t.Errorf("the marks of a run that did not receive: %+v %v", m, err)
	}
	// a run that marks its source is ended with its staged tables emptied, never by EndRun
	if err := s.E.St.EndRun(s.E.Ctx, l, ingest.RunEnd{Stage: ingest.RunDiscarded, Full: true}); !pgingestrig.PgiCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a discard that marks its source through EndRun: %v", err)
	}
	if err := s.E.St.EndRunEmptied(s.E.Ctx, l, ingest.RunEnd{Stage: ingest.RunSucceeded, Full: true}); !pgingestrig.PgiCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a success that marks its source: %v", err)
	}
}

// [REQ-995]
func TestGrdTheCleaningLeavesTheMarksAloneWhenTheGenerationOfTheKGWentUpAfterTheRunReadThem(t *testing.T) {
	steps := dfiParitySteps()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	pgingestrig.GrdGo(v, t, steps[0], pgingestrig.GrdAt(0), nil)
	s.E.Exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, s.Ref.SrcNo)
	raised := false
	s.E.St.StlSeen = func(*sql.Tx, string, string, []any) {
		if !raised {
			raised = true
			// as a restore raises it, after the confirmation of the graph
			s.E.Exec(t, fmt.Sprintf(`UPDATE "s_%d".head SET generation = generation + 1 WHERE id = 1`, s.Ref.KGNo))
		}
	}
	l, res := pgingestrig.GrdGo(v, t, steps[1], pgingestrig.GrdAt(1), nil)
	s.E.St.StlSeen = nil
	if res.End.Stage != ingest.RunSucceeded || pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "true" || grdMarks(s, t) != "false true" {
		t.Errorf("a run whose KG was restored while it cleaned came out as %s, the marks %s", res.End.Stage, grdMarks(s, t))
	}
}

// [REQ-995]
func TestGrdTheIdentificationOfEverythingCutOffInItsSeedIsTakenOverToTheRunThatWasNotAndLeavesNothingToAComputationOfEverything(t *testing.T) {
	steps := dfiParitySteps()
	ref := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	w := pgingestrig.FlwServerOf(ref, t, "server-a", nil)
	w.Sizes.IdentifyRows = 2
	pgingestrig.GrdGo(w, t, steps[0], pgingestrig.GrdAt(0), nil)
	ref.E.Exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, ref.Ref.SrcNo)
	_, want := pgingestrig.GrdGo(w, t, steps[1], pgingestrig.GrdAt(1), nil)
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	v.Sizes.IdentifyRows = 2
	pgingestrig.GrdGo(v, t, steps[0], pgingestrig.GrdAt(0), nil)
	s.E.Exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, s.Ref.SrcNo)
	l := grdLeave(v, t, steps[1], pgingestrig.GrdAt(1), grdIdentSeen, "add every open record", 2)
	if got := pgingestrig.GrdCounts(s, t, l.No, "identify,phase"); got != "seed_all" {
		t.Fatalf("the run was cut at %s", got)
	}
	u := pgingestrig.FlwServerOf(s, t, "server-b", nil)
	u.Sizes.IdentifyRows = 2
	u.Clock.Set(pgingestrig.GrdAt(1).Add(5 * time.Hour))
	res, err := pgingestrig.FlwFlowOf(u, steps[1]).Run(s.E.Ctx, flwTakeOver(u, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded || !pgingestrig.FlwHead(u, t).Equal(pgingestrig.FlwHead(w, t)) {
		t.Fatalf("the run taken over came out as %+v (%v) with %s, and the run that was not cut %s", res, err, pgingestrig.FlwHashText(pgingestrig.FlwHead(u, t)), pgingestrig.FlwHashText(pgingestrig.FlwHead(w, t)))
	}
	if got, exp := grdReport(t, res.Report), grdReport(t, want.Report); got != exp {
		t.Errorf("the report of the run taken over is\n%s\nand of the run that was not cut\n%s", got, exp)
	}
	// the records the comparison did not make records of the run (two of the eight changed)
	if got := pgingestrig.GrdCounts(s, t, l.No, "identify,counts,everything"); got != "6" || got != pgingestrig.GrdCounts(ref, t, l.No, "identify,counts,everything") {
		t.Errorf("the identification of everything added %s records, and %s when it was not cut", got, pgingestrig.GrdCounts(ref, t, l.No, "identify,counts,everything"))
	}
	// I2: a computation of everything of the state the run left has no row of difference
	s.E.Exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, s.Ref.SrcNo)
	l, res = pgingestrig.GrdGo(u, t, steps[2], pgingestrig.GrdAt(2), nil)
	if res.End.Stage != ingest.RunSucceeded || pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "true" || res.Report.Diff.Rows != 0 {
		t.Errorf("the computation of everything after it came out as %s with %d rows of difference", res.End.Stage, res.Report.Diff.Rows)
	}
}
