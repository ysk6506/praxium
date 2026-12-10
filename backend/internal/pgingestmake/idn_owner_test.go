package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
)

// [REQ-886]
func TestIdnARunThatDoesNotOwnTheTablesOfTheComputationNeitherBeginsNorGoesOnWithTheIdentification(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	l := s.E.Open(t, s.Kg, s.Plan.Source.ID, "server-a")
	if _, err := s.E.St.Receive(s.E.Ctx, l, ingest.Intake{Reader: pgingestrig.PgiAll(), Plan: s.Plan, Options: ingest.PageOptions{MaxRows: 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, l, s.RdfStart(pgingestrig.RdfT0, 0)); err != nil {
		t.Fatal(err)
	}
	owner := fmt.Sprintf(`"s_%d".calc_owner`, s.Ref.KGNo)
	s.E.Exec(t, "UPDATE "+owner+" SET run_no = run_no + 1000")
	err := s.E.St.BeginIdentify(s.E.Ctx, l, pgingestrig.IdnStart(s, 0, 0))
	if kernel.CodeOf(err) != ingest.CodeRunStage {
		t.Fatalf("a run that does not own the tables began: %v", err)
	}
	s.E.Exec(t, "UPDATE "+owner+" SET run_no = run_no - 1000")
	if err := s.E.St.BeginIdentify(s.E.Ctx, l, pgingestrig.IdnStart(s, 0, 0)); err != nil {
		t.Fatal(err)
	}
	s.E.Exec(t, "UPDATE "+owner+" SET run_no = run_no + 1000")
	err = s.E.St.IdentifyStep(s.E.Ctx, l)
	if kernel.CodeOf(err) != ingest.CodeRunStage {
		t.Fatalf("a run that does not own the tables went on: %v", err)
	}
}
