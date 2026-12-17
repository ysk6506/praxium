package pgingest

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The discard, the marks a restore leaves while a run cleans, and the identification of everything taken over (ADR-0130).

// grdCutAt is a hook that cancels the context at the n-th statement of the name given it is told (from 1), as a server that goes down.
func grdCutAt(what string, n int, cancel context.CancelFunc) identObserver {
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
func grdLeave(v *flwServer, t *testing.T, texts pgiTexts, at time.Time, set func(*Store, identObserver), what string, n int) ingest.RunLease {
	t.Helper()
	ctx, cancel := context.WithCancel(v.s.e.ctx)
	defer cancel()
	set(v.s.e.st, grdCutAt(what, n, cancel))
	defer set(v.s.e.st, nil)
	v.clock.Set(at)
	v.guard = nil
	l := flwOpen(v, t)
	if res, err := flwFlowOf(v, texts).Run(ctx, l, nil); err != nil || res.Left != ingest.LeftShutdown {
		t.Fatalf("the run cut at %s came out as %+v: %v", what, res, err)
	}
	return l
}

func grdIdentSeen(st *Store, o identObserver) { st.identSeen = o }
func grdStlSeen(st *Store, o identObserver)   { st.stlSeen = o }

// [REQ-996] [REQ-477] [REQ-417]
func TestGrdARunDiscardedInItsCleaningKeepsWhatItAppliedAndTheNextRunComputesEverythingWithoutUndoingIt(t *testing.T) {
	steps := dfiParitySteps()
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	grdGo(v, t, steps[0], grdAt(0), nil)
	// the second run is left in its cleaning (its apply and its volatile values are done), as one whose cleaning failed
	l := grdLeave(v, t, steps[1], grdAt(1), grdStlSeen, "take away the problems of what the run computed", 1)
	if flwStage(s, t, l.No) != ingest.RunSettling || flwHashText(flwHead(v, t)) != flwFrozen[1] {
		t.Fatalf("the run was left %s with the KG %s", flwStage(s, t, l.No), flwHashText(flwHead(v, t)))
	}
	applied := grdContent(s, t)
	w := flwServerOf(s, t, "server-b", nil)
	held := flwTakeOver(w, t, l.No)
	end, err := flwFlowOf(w, steps[1]).Discard(s.e.ctx, held)
	want := ingest.RunEnd{Stage: ingest.RunDiscarded, Code: string(ingest.CodeRunDiscarded), Full: true}
	if err != nil || end != want || flwStage(s, t, l.No) != ingest.RunDiscarded || stlEmpty(s, t) != 0 || grdMarks(s, t) != "true true" {
		t.Fatalf("the discard came out as %+v (%v), the run %s, %d staged rows, the marks %s", end, err, flwStage(s, t, l.No), stlEmpty(s, t), grdMarks(s, t))
	}
	if flwHashText(flwHead(v, t)) != flwFrozen[1] {
		t.Errorf("the discard took back what the run applied: %s", flwHashText(flwHead(v, t)))
	}
	if _, err := flwFlowOf(w, steps[1]).Discard(s.e.ctx, held); err == nil {
		t.Error("a run that is over was discarded again")
	}
	// the next run (the same capture, nothing waited for retires yet) computes everything from what is kept and leaves the KG the run applied
	// (its objects, the ends of its links and its identifiers), not the one before it
	l, res := grdGo(w, t, steps[2], grdAt(2), nil)
	if res.End.Stage != ingest.RunSucceeded || grdCounts(s, t, l.No, "identify,full") != "true" || grdContent(s, t) != applied || grdMarks(s, t) != "false false" {
		t.Errorf("the run after the discard came out as %s, computing everything %s, the marks %s, the KG\n%s\nand as the discarded run applied it\n%s", res.End.Stage,
			grdCounts(s, t, l.No, "identify,full"), grdMarks(s, t), grdContent(s, t), applied)
	}
	if grdContent(s, t) == "" || flwHashText(flwHead(w, t)) == flwFrozen[0] {
		t.Error("the KG after the discard is the one before the run that was discarded")
	}
	flwHead(w, t) // the KG is what its head says
}

// [REQ-996] [REQ-477]
func TestGrdARunDiscardedBeforeItsApplyLeavesWhatIsKeptAndTheMarksAsTheyWere(t *testing.T) {
	steps := dfiParitySteps()
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	grdGo(v, t, steps[0], grdAt(0), nil)
	before := grdPermanent(s, t)
	l := grdLeave(v, t, steps[1], grdAt(1), grdIdentSeen, "seed end", 1)
	end, err := flwFlowOf(v, steps[1]).Discard(s.e.ctx, flwTakeOver(v, t, l.No))
	if err != nil || end != (ingest.RunEnd{Stage: ingest.RunDiscarded, Code: string(ingest.CodeRunDiscarded)}) || stlEmpty(s, t) != 0 {
		t.Fatalf("the discard of a run that computes came out as %+v: %v", end, err)
	}
	if after := grdPermanent(s, t); after != before || flwHashText(flwHead(v, t)) != flwFrozen[0] {
		t.Errorf("the discard before the apply changed what is kept or the KG:\n%s\n%s", before, after)
	}
}

// [REQ-995] [REQ-996]
func TestGrdTheMarksAreKeptOnceForARunAndARunNotHeldOrMarksDamagedAreRefused(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	l := flwOpen(v, t)
	tx, err := s.e.admin.BeginTx(s.e.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	first, err := fixMarks(s.e.ctx, tx, pgschema.SpaceOf(s.ref.KGNo), l)
	if err != nil || !first.First || !first.FullCompute || len(first.Marked) != 1 || first.Generation != 1 {
		t.Fatalf("the marks of a new source: %+v %v", first, err)
	}
	// the marks are kept once: a source marked later is not seen by the run
	if _, err := tx.Exec(`UPDATE source_state SET full_receive = false, full_compute = false WHERE src_no = $1`, s.ref.SrcNo); err != nil {
		t.Fatal(err)
	}
	if again, err := fixMarks(s.e.ctx, tx, pgschema.SpaceOf(s.ref.KGNo), l); err != nil || !again.FullCompute || !again.FullReceive {
		t.Errorf("the marks were read again: %+v %v", again, err)
	}
	stale := l
	stale.Attempt++
	if _, err := fixMarks(s.e.ctx, tx, pgschema.SpaceOf(s.ref.KGNo), stale); !pgiCodeIs(err, ingest.CodeRunLeaseLost) {
		t.Errorf("the marks of a run another attempt holds: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"marks": 5}`, `{"marks": {"full_compute": "yes"}}`} {
		s.e.exec(t, `UPDATE sync_run SET counts = $2::jsonb WHERE run_no = $1`, l.No, bad)
		if _, err := s.e.st.RunState(s.e.ctx, l.No); !pgiCodeIs(err, kernel.CodeInternal) {
			t.Errorf("the state of the marks %s: %v", bad, err)
		}
		if _, err := marksOf([]byte(bad[10 : len(bad)-1])); !pgiCodeIs(err, kernel.CodeInternal) {
			t.Errorf("the marks %s were read", bad)
		}
	}
	if m, err := marksOf(nil); err != nil || m.FullCompute {
		t.Errorf("the marks of a run that did not receive: %+v %v", m, err)
	}
	// a run that marks its source is ended with its staged tables emptied, never by EndRun
	if err := s.e.st.EndRun(s.e.ctx, l, ingest.RunEnd{Stage: ingest.RunDiscarded, Full: true}); !pgiCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a discard that marks its source through EndRun: %v", err)
	}
	if err := s.e.st.EndRunEmptied(s.e.ctx, l, ingest.RunEnd{Stage: ingest.RunSucceeded, Full: true}); !pgiCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a success that marks its source: %v", err)
	}
}

// [REQ-995]
func TestGrdTheCleaningLeavesTheMarksAloneWhenTheGenerationOfTheKGWentUpAfterTheRunReadThem(t *testing.T) {
	steps := dfiParitySteps()
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	grdGo(v, t, steps[0], grdAt(0), nil)
	s.e.exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, s.ref.SrcNo)
	raised := false
	s.e.st.stlSeen = func(*sql.Tx, string, string, []any) {
		if !raised {
			raised = true
			// as a restore raises it, after the confirmation of the graph
			s.e.exec(t, fmt.Sprintf(`UPDATE "s_%d".head SET generation = generation + 1 WHERE id = 1`, s.ref.KGNo))
		}
	}
	l, res := grdGo(v, t, steps[1], grdAt(1), nil)
	s.e.st.stlSeen = nil
	if res.End.Stage != ingest.RunSucceeded || grdCounts(s, t, l.No, "identify,full") != "true" || grdMarks(s, t) != "false true" {
		t.Errorf("a run whose KG was restored while it cleaned came out as %s, the marks %s", res.End.Stage, grdMarks(s, t))
	}
}

// [REQ-995]
func TestGrdTheIdentificationOfEverythingCutOffInItsSeedIsTakenOverToTheRunThatWasNotAndLeavesNothingToAComputationOfEverything(t *testing.T) {
	steps := dfiParitySteps()
	ref := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	w := flwServerOf(ref, t, "server-a", nil)
	w.sizes.IdentifyRows = 2
	grdGo(w, t, steps[0], grdAt(0), nil)
	ref.e.exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, ref.ref.SrcNo)
	_, want := grdGo(w, t, steps[1], grdAt(1), nil)
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	v.sizes.IdentifyRows = 2
	grdGo(v, t, steps[0], grdAt(0), nil)
	s.e.exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, s.ref.SrcNo)
	l := grdLeave(v, t, steps[1], grdAt(1), grdIdentSeen, "add every open record", 2)
	if got := grdCounts(s, t, l.No, "identify,phase"); got != "seed_all" {
		t.Fatalf("the run was cut at %s", got)
	}
	u := flwServerOf(s, t, "server-b", nil)
	u.sizes.IdentifyRows = 2
	u.clock.Set(grdAt(1).Add(5 * time.Hour))
	res, err := flwFlowOf(u, steps[1]).Run(s.e.ctx, flwTakeOver(u, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded || !flwHead(u, t).Equal(flwHead(w, t)) {
		t.Fatalf("the run taken over came out as %+v (%v) with %s, and the run that was not cut %s", res, err, flwHashText(flwHead(u, t)), flwHashText(flwHead(w, t)))
	}
	if got, exp := grdReport(t, res.Report), grdReport(t, want.Report); got != exp {
		t.Errorf("the report of the run taken over is\n%s\nand of the run that was not cut\n%s", got, exp)
	}
	// the records the comparison did not make records of the run (two of the eight changed)
	if got := grdCounts(s, t, l.No, "identify,counts,everything"); got != "6" || got != grdCounts(ref, t, l.No, "identify,counts,everything") {
		t.Errorf("the identification of everything added %s records, and %s when it was not cut", got, grdCounts(ref, t, l.No, "identify,counts,everything"))
	}
	// I2: a computation of everything of the state the run left has no row of difference
	s.e.exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, s.ref.SrcNo)
	l, res = grdGo(u, t, steps[2], grdAt(2), nil)
	if res.End.Stage != ingest.RunSucceeded || grdCounts(s, t, l.No, "identify,full") != "true" || res.Report.Diff.Rows != 0 {
		t.Errorf("the computation of everything after it came out as %s with %d rows of difference", res.End.Stage, res.Report.Diff.Rows)
	}
}
