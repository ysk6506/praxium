package pgingest

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-1631]
// The places of the first problems of the rows of a trial are read from its own tables, by the dataset, the kind and the column and the place of the row, with no
// value of the source.
func TestTrsATrialGivesThePlacesOfTheProblemsOfItsRows(t *testing.T) {
	s, v := flwBefore(t)
	ts, ref := trsOpen(t, s, s.plan)
	texts := rclTextsA([]string{"RA,RK1"}, []string{"SV1,Zorvane,sn1,RK1,3,on", "SV1,Zorvane,sn1,RK1,4,on"}, []string{"u1"})
	res, _ := trsFlow(t, s, v, ts, s.plan, texts)
	if res.Left != ingest.LeftAwaiting {
		t.Fatalf("the trial came out as %+v", res)
	}
	samples, err := ts.TrialSamples(s.e.ctx, ref.SrcNo, 20)
	if err != nil || len(samples) == 0 {
		t.Fatalf("the places of the problems of a key that two rows have: %v %v", samples, err)
	}
	if first := samples[0]; first.Dataset != "ds_sv" || first.Kind != "duplicate_key" || first.Row < 1 {
		t.Errorf("the place of the problem: %+v", first)
	}
	if more, err := ts.TrialSamples(s.e.ctx, ref.SrcNo, 1); err != nil || len(more) != 1 {
		t.Errorf("a limit of one: %v %v", more, err)
	}
}
