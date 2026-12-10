package observe_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

func f64(v float64) *float64 { return &v }

// [REQ-182] an objective is a document of the definition store: the kinds, the targets and the numbers are checked, and what is not a kind of the list is
// refused with where it is.
func TestObjectiveDocuments(t *testing.T) {
	ok := `{"id":"racks-fresh","target":{"kind":"feed","id":"f_racks"},"kind":"freshness","threshold":{"within":"36h"},"period":"7d","allowed_miss":0.1,"severity":"critical"}`
	o, ps := observe.ParseObjective([]byte(ok))
	if len(ps) != 0 || o.Within != 36*time.Hour || o.PeriodSpan != 7*24*time.Hour || o.MissAllowed != 0.1 || o.Severity != observe.SevCritical {
		t.Fatalf("a good objective: %+v %+v", o, ps)
	}
	o, ps = observe.ParseObjective([]byte(`{"id":"fill","target":{"kind":"attribute","id":"Rack.name"},"kind":"fill_rate","threshold":{"min":0.95}}`))
	if len(ps) != 0 || o.PeriodSpan != observe.DefaultPeriod || o.MissAllowed != observe.DefaultAllowedMiss || o.Severity != observe.SevWarning {
		t.Fatalf("the defaults: %+v %+v", o, ps)
	}
	for name, c := range map[string]struct{ body, pointer string }{
		"a field that is not one":           {`{"id":"x","target":{"kind":"feed","id":"f"},"kind":"freshness","threshold":{"within":"1h"},"note":"hi"}`, ""},
		"a kind the product does not judge": {`{"id":"x","target":{"kind":"feed","id":"f"},"kind":"latency","threshold":{"within":"1h"}}`, "/kind"},
		"a target the kind is not about":    {`{"id":"x","target":{"kind":"feed","id":"f"},"kind":"fill_rate","threshold":{"min":0.5}}`, "/target/kind"},
		"a freshness with no span":          {`{"id":"x","target":{"kind":"feed","id":"f"},"kind":"freshness","threshold":{}}`, "/threshold/within"},
		"a fill above one":                  {`{"id":"x","target":{"kind":"attribute","id":"T.a"},"kind":"fill_rate","threshold":{"min":1.5}}`, "/threshold/min"},
		"a validity with min":               {`{"id":"x","target":{"kind":"feed","id":"f"},"kind":"validity","threshold":{"min":0.1}}`, "/threshold/max"},
		"a volume with min over max":        {`{"id":"x","target":{"kind":"feed","id":"f"},"kind":"volume","threshold":{"min":9,"max":3}}`, "/threshold"},
		"a miss share of one":               {`{"id":"x","target":{"kind":"feed","id":"f"},"kind":"freshness","threshold":{"within":"1h"},"allowed_miss":1}`, "/allowed_miss"},
		"an id with a space":                {`{"id":"a b","target":{"kind":"feed","id":"f"},"kind":"freshness","threshold":{"within":"1h"}}`, "/id"},
		"a period of a minute":              {`{"id":"x","target":{"kind":"feed","id":"f"},"kind":"freshness","threshold":{"within":"1h"},"period":"1m"}`, "/period"},
	} {
		_, ps := observe.ParseObjective([]byte(c.body))
		if len(ps) == 0 || ps[0].Pointer != c.pointer {
			t.Errorf("%s: %+v", name, ps)
		}
	}
}

func objective(t *testing.T, body string) observe.Objective {
	t.Helper()
	o, ps := observe.ParseObjective([]byte(body))
	if len(ps) != 0 {
		t.Fatalf("%s: %+v", body, ps)
	}
	return o
}

// [REQ-182] the objectives are judged each time the health is evaluated against the newest signals, the share that missed over the period is recorded, and an
// objective that misses more than it may makes its target degraded, with the objective as the check.
func TestObjectivesAreJudgedAndCounted(t *testing.T) {
	ctx := context.Background()
	clock := kernel.NewManualClock(epoch)
	d := runDefs()
	d.objs = []observe.Objective{
		objective(t, `{"id":"racks-fresh","target":{"kind":"feed","id":"f_racks"},"kind":"freshness","threshold":{"within":"2h"},"allowed_miss":0.25}`),
		objective(t, `{"id":"servers-valid","target":{"kind":"feed","id":"f_servers"},"kind":"validity","threshold":{"max":0.1}}`),
		objective(t, `{"id":"servers-volume","target":{"kind":"feed","id":"f_servers"},"kind":"volume","threshold":{"min":50}}`),
		objective(t, `{"id":"servers-fill","target":{"kind":"attribute","id":"PhysicalServer.name"},"kind":"fill_rate","threshold":{"min":0.9}}`),
	}
	svc, st := newService(t, d, clock)
	// nothing to judge by: every judgement is unknown and no target is spoilt by it
	res, _ := svc.Evaluate(ctx, "main")
	for _, s := range res.Statuses {
		if s.State != observe.Unknown || s.Unknown != 1 {
			t.Errorf("%s before any signal: %+v", s.Objective.ID, s)
		}
	}
	if err := svc.Record(ctx, succeeded(1, "src_inventory", epoch, report(10, 2))); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendSignals(ctx, []observe.Signal{{KG: "kg-test-1", Kind: observe.ResAttribute, ID: "PhysicalServer.name", Metric: observe.MAttributeFill, Window: observe.WindowVersion,
		At: epoch, Seq: 5, Value: 0.97, Num: 97, Den: 100}}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Hour)
	res, _ = svc.Evaluate(ctx, "main")
	by := map[string]observe.Status{}
	for _, s := range res.Statuses {
		by[s.Objective.ID] = s
	}
	if s := by["racks-fresh"]; s.Latest.Outcome != observe.Met || s.Latest.Observed != 3600 {
		t.Errorf("a freshness inside its span: %+v", s.Latest)
	}
	if s := by["servers-valid"]; s.Latest.Outcome != observe.Missed || s.Latest.Observed < 0.19 || s.Latest.Observed > 0.21 {
		t.Errorf("2 problems of 10 against 10%%: %+v", s.Latest)
	}
	if s := by["servers-volume"]; s.Latest.Outcome != observe.Missed || s.Latest.Observed != 10 {
		t.Errorf("10 records against 50: %+v", s.Latest)
	}
	if s := by["servers-fill"]; s.Latest.Outcome != observe.Met || s.Latest.Observed != 0.97 {
		t.Errorf("a fill of 0.97 against 0.9: %+v", s.Latest)
	}
	// the feed misses its validity, so with the default share it is over its allowance: the feed is degraded by the objective
	f := healthOf(t, res.Rows, observe.ResFeed, "f_servers")
	if f.State != observe.Degraded || f.Checks[0].Name != observe.CheckObjectivePrefix+"servers-valid" && f.Checks[1].Name != observe.CheckObjectivePrefix+"servers-valid" {
		t.Errorf("a feed that misses its objectives: %+v", f)
	}
	// time passes: the freshness is missed twice of three judgements, over the 25% it may miss
	clock.Advance(3 * time.Hour)
	res, _ = svc.Evaluate(ctx, "main")
	for _, s := range res.Statuses {
		if s.Objective.ID != "racks-fresh" {
			continue
		}
		if s.Met != 1 || s.Missed != 1 || s.Unknown != 1 || s.MissRatio != 0.5 || s.State != observe.Degraded || s.BudgetLeft != -0.25 || s.UnknownShare < 0.33 || s.UnknownShare > 0.34 {
			t.Errorf("the miss ratio of the period: %+v", s)
		}
	}
	// a judgement older than the period is not counted
	clock.Advance(40 * 24 * time.Hour)
	list, err := svc.Objectives(ctx, "main", observe.WholeScope())
	if err != nil || len(list) != 4 {
		t.Fatalf("%v %d", err, len(list))
	}
	for _, s := range list {
		if s.Met+s.Missed+s.Unknown != 0 || s.State != observe.Unknown {
			t.Errorf("%s counts a judgement older than its period: %+v", s.Objective.ID, s)
		}
	}
	if strings.Contains(strings.Join(observe.MetricNames(), ","), "objective") {
		t.Error("an objective is not a metric")
	}
}
