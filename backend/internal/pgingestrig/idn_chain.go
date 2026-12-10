package pgingestrig

import (
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"time"
)

// idnPipelineWith is idnPipeline with the size of the pages the receiving cuts and the limits of the identification given (0 is the
// default of each).
func IdnPipelineWith(s *RdfSetup, t TB, texts PgiTexts, at time.Time, pageRows, size, turns, rounds, settle int) (ingest.RunLease, ingest.IdentifyCounts) {
	t.Helper()
	l := s.E.Open(t, s.Kg, s.Plan.Source.ID, "server-a")
	if _, err := s.E.St.Receive(s.E.Ctx, l, ingest.Intake{Reader: texts, Plan: s.Plan, Options: ingest.PageOptions{MaxRows: pageRows}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, l, s.RdfStart(at, size)); err != nil {
		t.Fatal(err)
	}
	keys := ingest.NewPlanKeys(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan})
	start := IdnStart(s, size, 1)
	start.Turns, start.Rounds, start.SettleMax = turns, rounds, settle
	counts, err := ingest.RunIdentify(s.E.Ctx, s.E.St, l, start, keys)
	if err != nil {
		t.Fatal(err)
	}
	return l, counts
}
