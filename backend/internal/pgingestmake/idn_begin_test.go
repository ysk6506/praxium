package pgingestmake

import (
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
)

// [REQ-883]
func TestIdnTheIdentificationOfARunThatHasBegunOrWhoseComparisonIsNotDoneIsNotBegunAndWhatItMadeIsNotChanged(t *testing.T) {
	texts := pgingestrig.IdnServers("A,sn1,Zorvane,u1", "B,sn2,Zorvane,u2", "C,sn3,Zorvane,u3", "D,sn4,Zorvane,u4")
	whole := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	pgingestrig.IdnPipeline(whole, t, texts, pgingestrig.RdfT0, 1)
	want, wantKeys := idnState(whole, t), whole.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_key`, whole.Ref.KGNo))

	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	l := idnReceived(s, t, texts, 1)
	keys := ingest.NewPlanKeys(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan})
	if err := s.E.St.BeginIdentify(s.E.Ctx, l, pgingestrig.IdnStart(s, 1, 1)); err != nil {
		t.Fatal(err)
	}
	// a second begin is refused whether the run has done a unit or not, and the run goes on to the end it has without it
	if err := s.E.St.BeginIdentify(s.E.Ctx, l, pgingestrig.IdnStart(s, 1, 1)); kernel.CodeOf(err) != ingest.CodeRunStage {
		t.Errorf("a second begin at the start: %v", err)
	}
	for i := 0; i < 4; i++ {
		if err := s.E.St.IdentifyStep(s.E.Ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.E.St.BeginIdentify(s.E.Ctx, l, pgingestrig.IdnStart(s, 1, 1)); kernel.CodeOf(err) != ingest.CodeRunStage {
		t.Errorf("a second begin in the middle: %v", err)
	}
	if _, err := ingest.RunIdentify(s.E.Ctx, s.E.St, l, pgingestrig.IdnStart(s, 1, 1), keys); err != nil {
		t.Fatal(err)
	}
	if err := s.E.St.BeginIdentify(s.E.Ctx, l, pgingestrig.IdnStart(s, 1, 1)); kernel.CodeOf(err) != ingest.CodeRunStage {
		t.Errorf("a second begin at the end: %v", err)
	}
	if got, n := idnState(s, t), s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_key`, s.Ref.KGNo)); got != want || n != wantKeys {
		t.Errorf("the run made %d keys and\n%s\nthe whole one %d and\n%s", n, got, wantKeys, want)
	}

	// the comparison of a run that is not done is not begun on: only the first bucket of it is
	late := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	l2 := late.E.Open(t, late.Kg, late.Plan.Source.ID, "server-a")
	if _, err := late.E.St.Receive(late.E.Ctx, l2, ingest.Intake{Reader: texts, Plan: late.Plan, Options: ingest.PageOptions{MaxRows: 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := late.E.St.BeginRawDiff(late.E.Ctx, l2, late.RdfStart(pgingestrig.RdfT0, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := late.E.St.DiffRawBucket(late.E.Ctx, l2, 0); err != nil {
		t.Fatal(err)
	}
	if err := late.E.St.BeginIdentify(late.E.Ctx, l2, pgingestrig.IdnStart(late, 1, 1)); kernel.CodeOf(err) != ingest.CodeRunStage {
		t.Errorf("a begin while the comparison is at its first bucket: %v", err)
	}
}

// [REQ-883]
func TestIdnWhatTheTestsWatchOfTheStatementsOfAUnitIsOfTheStoreTheyAskItOfAndNotOfAnother(t *testing.T) {
	watched, other := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping)), pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	var seen, seenOther int
	watched.E.St.IdentSeen = func(_ *sql.Tx, _, _ string, _ []any) { seen++ }
	other.E.St.IdentSeen = func(_ *sql.Tx, _, _ string, _ []any) { seenOther++ }
	pgingestrig.IdnPipeline(watched, t, pgingestrig.IdnServers("A,sn1,Zorvane,u1"), pgingestrig.RdfT0, 0)
	if seen == 0 || seenOther != 0 {
		t.Errorf("%d statements are seen by the store that ran, %d by the one that did not", seen, seenOther)
	}
	pgingestrig.IdnPipeline(other, t, pgingestrig.IdnServers("A,sn1,Zorvane,u1"), pgingestrig.RdfT0, 0)
	if seenOther == 0 {
		t.Error("the other store sees none of its own")
	}
}
