package pgingestrig

import (
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"time"
)

// IdnLimits are the size of the pages the receiving cuts and the limits of the identification that a pipeline is given (0 is the default of each).
type IdnLimits struct {
	PageRows, Size, Turns, Rounds, Settle int
}

// IdnPipelineWith is IdnPipeline with the limits given.
func IdnPipelineWith(s *RdfSetup, t TB, texts PgiTexts, at time.Time, lim IdnLimits) (ingest.RunLease, ingest.IdentifyCounts) {
	t.Helper()
	l := s.E.Open(t, s.Kg, s.Plan.Source.ID, "server-a")
	if _, err := s.E.St.Receive(s.E.Ctx, l, ingest.Intake{Reader: texts, Plan: s.Plan, Options: ingest.PageOptions{MaxRows: lim.PageRows}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, l, s.RdfStart(at, lim.Size)); err != nil {
		t.Fatal(err)
	}
	keys := ingest.NewPlanKeys(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan})
	start := IdnStart(s, lim.Size, 1)
	start.Turns, start.Rounds, start.SettleMax = lim.Turns, lim.Rounds, lim.Settle
	counts, err := ingest.RunIdentify(s.E.Ctx, s.E.St, l, start, keys)
	if err != nil {
		t.Fatal(err)
	}
	return l, counts
}
