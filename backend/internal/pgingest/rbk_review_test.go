package pgingest

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// A run applied after confirmation whose objects stand under a parent the run makes is confirmed once (ADR-0237). Every helper here starts with rbk.

// [REQ-1405]
func TestRbkARunThatMakesAParentAndItsChildrenIsAppliedOnTheFirstConfirmAndItsDigestIsTheOneThatWasShown(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, pgiSourceJSON, idnMapping))
	v := flwServerOf(s, t, "server-a", nil)
	texts := idnPlaces("1,HQ,B1,F1,R1,rack a,RK1", "2,HQ,B1,F1,R1,rack b,RK2", "3,HQ,B1,F2,R2,rack c,RK3")
	v.clock.Set(rdfT0)
	l, err := s.e.st.OpenRun(s.e.ctx, ingest.RunOpen{KG: s.kg.ID, Source: s.plan.Source.ID, Owner: v.owner, Term: time.Minute, DefinitionSet: v.plans.DefinitionSet(),
		ApplyMode: ingest.ApplyAfterConfirmation})
	if err != nil {
		t.Fatal(err)
	}
	res, err := flwFlowOf(v, texts).Run(s.e.ctx, l, nil)
	if err != nil || res.Left != ingest.LeftAwaiting {
		t.Fatalf("the run that waits for its review came out as %+v: %v", res, err)
	}
	shown := s.e.text(t, `SELECT counts #>> '{review,digest}' FROM sync_run WHERE run_no = $1`, l.No)
	// the difference computed again by the confirm is the one that was shown, whatever numbers the parents got from the sequences
	l2, err := s.e.st.ConfirmReview(s.e.ctx, l.No, v.owner, time.Minute, v.plans.DefinitionSet(), ingest.RunSet{})
	if err != nil {
		t.Fatal(err)
	}
	res, err = flwFlowOf(v, texts).Run(s.e.ctx, l2, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the confirmed run came out as %+v: %v (it was shown as %s, and now it is %s)", res, err, shown,
			s.e.text(t, `SELECT counts #>> '{review,digest}' FROM sync_run WHERE run_no = $1`, l.No))
	}
	if got := s.e.text(t, `SELECT counts #>> '{review,changed}' FROM sync_run WHERE run_no = $1`, l.No); got == "true" {
		t.Errorf("the confirm found another difference than the one shown")
	}
}
