package pgingestrun

import (
	"context"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
)

// pinRevision is a source pin that gives the revision it is told.
type pinRevision struct {
	now   string
	asked []string
}

func (p *pinRevision) SourceRevision(_ context.Context, source string) (string, error) {
	p.asked = append(p.asked, source)
	return p.now, nil
}

// [REQ-481]
// A run is pinned to the revision of its source and keeps it, apart from the definition set it applies by; it ends well when the source is the same when
// the collecting is over.
func TestPinARunKeepsTheRevisionOfTheSourceItCollectedBy(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.DvfDerivedSource, pgingestrig.DvfDerivedMapping))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	pin := &pinRevision{now: s.Plan.SourceRevision()}
	f := pgingestrig.FlwFlowOf(v, pgingestrig.PgiTexts{"ds_a": pgingestrig.DvfText([][2]string{{"a1", "x;y"}})})
	f.Pin = pin
	v.Clock.Set(pgingestrig.RdfT0)
	res, err := f.Run(s.E.Ctx, pgingestrig.FlwOpen(v, t), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("%+v %v", res, err)
	}
	if res.Report.SourceRevision == "" || res.Report.SourceRevision != s.Plan.SourceRevision() || len(pin.asked) != 1 || pin.asked[0] != "src_dvf" {
		t.Fatalf("the report has the pinned revision %q, the pin was asked %v", res.Report.SourceRevision, pin.asked)
	}
}

// [REQ-481]
// A run whose source was changed while it collected throws what it collected away and fails: nothing is computed, nothing is applied, and the staged tables
// are empty.
func TestPinARunWhoseSourceChangedWhileItCollectedDiscardsWhatItCollectedAndFails(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.DvfDerivedSource, pgingestrig.DvfDerivedMapping))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	f := pgingestrig.FlwFlowOf(v, pgingestrig.PgiTexts{"ds_a": pgingestrig.DvfText([][2]string{{"a1", "x;y"}, {"a2", "z"}})})
	f.Pin = &pinRevision{now: "another-revision"}
	v.Clock.Set(pgingestrig.RdfT0)
	res, err := f.Run(s.E.Ctx, pgingestrig.FlwOpen(v, t), nil)
	if err != nil || res.End.Stage != ingest.RunFailed || res.End.Code != string(ingest.CodeSourceChanged) {
		t.Fatalf("%+v %v", res.End, err)
	}
	if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".stage_record`, s.Ref.KGNo)); n != 0 {
		t.Fatalf("%d staged records are left", n)
	}
	if n := s.E.Count(t, `SELECT count(*) FROM sync_run WHERE stage = 'failed'`); n != 1 {
		t.Fatalf("%d failed runs", n)
	}
	if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".object`, s.Ref.KGNo)); n != 0 {
		t.Fatalf("%d objects were made of what was thrown away", n)
	}
	// the next run collects by the source as it is and goes through
	f.Pin = &pinRevision{now: s.Plan.SourceRevision()}
	v.Clock.Set(pgingestrig.RdfT0.Add(13 * 3600e9))
	res, err = f.Run(s.E.Ctx, pgingestrig.FlwOpen(v, t), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("%+v %v", res.End, err)
	}
}
