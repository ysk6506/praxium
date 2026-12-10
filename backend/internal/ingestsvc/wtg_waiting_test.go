package ingestsvc_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The waiting for a source that is not collected (REQ-478, ADR-0205, ADR-0218) as the service decides it: a source is collected when a run of it has been applied,
// and each wait has a reason. Every helper starts with wtg.

// The first source holds servers that are mounted in racks, and the racks are made by the second one: the link of the first goes to racks that only the second
// source makes, so what it finds of them waits for the second source until it is collected.
const (
	wtgSourceA = `{"id":"src_wta","name":"wta","adapter":"file","datasets":[
	 {"id":"ds_sv","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"mfr"},{"name":"serial"},{"name":"rack_tag"},{"name":"pos"}]}]}`
	wtgSourceB = `{"id":"src_wtb","name":"wtb","adapter":"file","datasets":[
	 {"id":"ds_rkb","parser":"csv","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"}]}]}`
	wtgMapping = `{"id":"m_wait","feeds":[
	 {"id":"f_sv","dataset":"src_wta.ds_sv","object_type":"PhysicalServer","creates_objects":true,"basis":"observed","attributes":[{"attribute":"name","column":"asset_id"}],
	  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]},
	 {"id":"f_rkref","dataset":"src_wta.ds_sv","object_type":"Rack","basis":"declared","attributes":[],
	  "identity":[{"components":[{"property":"asset_tag","column":"rack_tag"}],"priority":1}]},
	 {"id":"f_rkb","dataset":"src_wtb.ds_rkb","object_type":"Rack","creates_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"rack_id"}],
	  "identity":[{"components":[{"property":"asset_tag","column":"rack_id"}],"priority":1}]}],
	"links":[{"id":"l_mount","link_type":"MOUNTED_IN","from":{"feed":"f_sv","columns":["rack_tag"]},"to":{"feed":"f_rkref","columns":["rack_tag"]},"condition":"same_key","basis":"declared"}]}`
	wtgRowsA = "asset_id,mfr,serial,rack_tag,pos\nSV7,Zorvane,sn7,RK1,3\nSV8,Zorvane,sn8,RK2,4\n"
	wtgRowsB = "rack_id,tag\nRK1,x\nRK2,y\n"
)

// wtgDefine defines the two sources and the mapping that reads both, as a run reads them; the second source is disabled in its definition when disabled.
func (e *svcEnv) wtgDefine(disabled bool) (a, b *svcReader) {
	e.t.Helper()
	srcB := wtgSourceB
	if disabled {
		srcB = strings.Replace(srcB, `"adapter":"file"`, `"adapter":"file","disabled":true`, 1)
	}
	var set ingest.DefinitionSet
	for _, text := range []string{wtgSourceA, srcB} {
		src, err := ingest.ParseSource(strings.NewReader(text))
		if err != nil {
			e.t.Fatal(err)
		}
		set.Sources = append(set.Sources, src)
	}
	m, err := ingest.ParseMapping(strings.NewReader(wtgMapping))
	if err != nil {
		e.t.Fatal(err)
	}
	set.Mappings = append(set.Mappings, m)
	plans, err := ingest.CompileSet(e.reg, set)
	if err != nil {
		e.t.Fatal(err)
	}
	merged, err := ingest.MergePlansBySource(e.reg, plans)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, p := range merged {
		switch p.Source.ID {
		case "src_wta":
			a = e.src.svcAdd(p, map[string]string{"ds_sv": wtgRowsA})
		case "src_wtb":
			b = e.src.svcAdd(p, map[string]string{"ds_rkb": wtgRowsB})
		}
	}
	return a, b
}

// wtgRun starts the source, which no safeguard of a first run holds, and gives how its run came out.
func (e *svcEnv) wtgRun(s *ingestsvc.Service, source string) svcDone {
	e.t.Helper()
	no, err := s.Start(e.ctx, "svc", source, []string{"first_apply"})
	if err != nil {
		e.t.Fatalf("the start of %s: %v", source, err)
	}
	return e.svcAwait(no)
}

// wtgWaits is the rows of a report by the source they wait for, as one text.
func wtgWaits(r ingest.RunReport) string {
	var out []string
	for _, w := range r.WaitingFor {
		out = append(out, fmt.Sprintf("%s %s %d", w.Source, w.Reason, w.Count))
	}
	return strings.Join(out, ";")
}

// [REQ-478]
// A source is collected when a run of it has been applied to the KG, not when a run of it was started: a first run of the second source that failed leaves
// what waits for it as waiting, no problem; the run of it that is applied ends the wait and the rows are then what they are.
func TestWtgASourceWhoseFirstRunFailedIsNotCollected(t *testing.T) {
	e := svcOpen(t)
	_, b := e.wtgDefine(false)
	s, _ := e.svcService("srv-a", nil)
	e.src.mu.Lock()
	e.src.readers["src_wtb"] = svcDownReader{}
	e.src.mu.Unlock()
	if d := e.wtgRun(s, "src_wtb"); d.err != nil || d.res.End.Stage != ingest.RunFailed {
		t.Fatalf("the first run of the second source should fail: %+v %v", d.res.End, d.err)
	}
	if rows := e.svcInt(`SELECT count(*) FROM source_state WHERE source_id = 'src_wtb'`); rows != 1 {
		t.Fatalf("the failed start put the source to the KG: %d rows", rows)
	}
	d := e.wtgRun(s, "src_wta")
	if d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the first source: %+v %v", d.res.End, d.err)
	}
	r := d.res.Report
	if len(r.Problems) != 0 || len(r.Waiting) == 0 || wtgWaits(r) != "src_wtb not_yet_ingested 4" {
		t.Fatalf("what waits for a source whose first run failed is %+v with problems %+v (%s)", r.Waiting, r.Problems, wtgWaits(r))
	}
	e.src.mu.Lock()
	e.src.readers["src_wtb"] = b
	e.src.mu.Unlock()
	if d := e.wtgRun(s, "src_wtb"); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the second source: %+v %v", d.res.End, d.err)
	}
	if rows := e.svcInt(`SELECT count(*) FROM source_state WHERE source_id = 'src_wtb' AND applied_definition_set IS NOT NULL`); rows != 1 {
		t.Fatalf("the source is not collected after its run was applied: %d", rows)
	}
	d = e.wtgRun(s, "src_wta")
	if d.err != nil || d.res.End.Stage != ingest.RunSucceeded || len(d.res.Report.Waiting) != 0 || len(d.res.Report.WaitingFor) != 0 {
		t.Errorf("once the second source is collected nothing waits: %+v %+v", d.res.End, d.res.Report.Waiting)
	}
}

// [REQ-478]
// The reason a source is not collected is told with what waits for it: not yet ingested, disabled in its definition, or on hold.
func TestWtgAWaitSaysWhyTheSourceIsNotCollected(t *testing.T) {
	for _, tc := range []struct {
		name     string
		disabled bool
		hold     bool
		want     string
	}{
		{"not yet ingested", false, false, "src_wtb not_yet_ingested 4"},
		{"disabled", true, false, "src_wtb source_disabled 4"},
		{"held", false, true, "src_wtb source_held 4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := svcOpen(t)
			e.wtgDefine(tc.disabled)
			s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) {
				if tc.hold {
					c.Hold = func(source string) bool { return source == "src_wtb" }
				}
			})
			d := e.wtgRun(s, "src_wta")
			if d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
				t.Fatalf("the first source: %+v %v", d.res.End, d.err)
			}
			if got := wtgWaits(d.res.Report); got != tc.want {
				t.Errorf("the wait says %q, not %q", got, tc.want)
			}
			if len(d.res.Report.Problems) != 0 {
				t.Errorf("what waits is a problem: %+v", d.res.Report.Problems)
			}
		})
	}
}

// [REQ-478]
// A run that has no source to wait for on its own: the source of a run is never waited for, so its own rows that find no object are problems.
func TestWtgTheSourceOfARunIsNeverWaitedFor(t *testing.T) {
	e := svcOpen(t)
	_, b := e.wtgDefine(false)
	s, _ := e.svcService("srv-a", nil)
	b.texts["ds_rkb"] = "rack_id,tag\nRK1,x\n"
	d := e.wtgRun(s, "src_wtb")
	if d.err != nil || d.res.End.Stage != ingest.RunSucceeded || len(d.res.Report.Waiting) != 0 {
		t.Errorf("the first run of the second source waits for itself: %+v %+v", d.res.End, d.res.Report.Waiting)
	}
}

// [REQ-220] [REQ-418]
// A push to a source whose first run waits for its review is refused with the run and why, and when to send again: the review ends at the latest after its
// limit. The sender is told it was not taken in, so what it sent is still its own.
func TestWtgAPushWhileTheFirstApplyWaitsIsToldWhyAndWhenToComeBack(t *testing.T) {
	e := svcOpen(t)
	e.svcDefine()
	rec := &fapRecord{pending: map[string]string{"src_inv": "R3"}}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.FirstApply = rec; c.ReviewLimit = 90 * time.Minute })
	no, err := s.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.Left != ingest.LeftAwaiting {
		t.Fatalf("the first run waits for its review: %+v %v", d.res, d.err)
	}
	_, err = s.Start(e.ctx, "svc", "src_inv", nil)
	existing, ok := ingestsvc.ExistingRun(err)
	if !ok || existing != no {
		t.Fatalf("the second start is not refused with the run that waits: %v", err)
	}
	var open *ingestsvc.OpenRunError
	if !asOpenRun(err, &open) || open.Reason != ingestsvc.ReasonAwaitingReview || open.RetryAfter != 90*time.Minute {
		t.Errorf("the refusal does not say that the run waits for a person and when it ends: %q %v", open.Reason, open.RetryAfter)
	}
	if err := s.Discard(e.ctx, no); err != nil {
		t.Fatal(err)
	}
	next, err := s.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatalf("after the review is over the source takes a start again: %v", err)
	}
	_ = next
}

// asOpenRun gives the refusal of a start that met a run that is not over.
func asOpenRun(err error, out **ingestsvc.OpenRunError) bool {
	return errors.As(err, out)
}
