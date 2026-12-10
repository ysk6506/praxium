package query

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// observedModel writes the model of a server as a source observed it at the time (its ref names the source "inv").
func (r *rig) observedModel(serial, value, at string, basis model.Basis, grade model.Grade) {
	r.t.Helper()
	up := r.fx.Server(serial, "")
	up.Attrs = map[int]graph.Attr{graph.AttrServerModel: {Value: value, Grade: grade, Basis: basis, SourceTime: at, SourceRef: "inv/servers/" + serial}}
	r.apply(graph.Batch{Objects: []graph.ObjectUpsert{up}})
}

type fakeObserver map[string]time.Time

func (f fakeObserver) ObservedThrough(context.Context, graph.KGID) (map[string]time.Time, error) {
	return f, nil
}

type failingObserver struct{}

func (failingObserver) ObservedThrough(context.Context, graph.KGID) (map[string]time.Time, error) {
	return nil, errors.New("no runs")
}

func (r *rig) expect(in ExpectInput) (Answer[ExpectData], error) {
	if in.KG == "" {
		in.Common = r.common()
	}
	return r.eng.Expect(r.ctx, in, AllowAll())
}

// [REQ-226]
func TestExpectGivesFourVerdictsFromObservedValuesOnly(t *testing.T) {
	r := newRig(t, false)
	r.world()
	id := r.serverID("SN-000102")
	r.observedModel("SN-000102", "M3", "2030-01-01T11:00:00Z", model.BasisObserved, model.GradeFact)
	cases := []struct {
		name    string
		want    any
		since   string
		verdict string
		reason  string
	}{
		{"same value after the time", "M3", "2030-01-01T10:30:00Z", VerdictConfirmed, ""},
		{"another value after the time", "M9", "2030-01-01T10:30:00Z", VerdictContradicted, ""},
		{"nothing observed since", "M3", "2030-01-01T11:30:00Z", VerdictNotYet, ReasonNotObservedSince},
		{"no reference time counts every observation", "M3", "", VerdictConfirmed, ""},
	}
	for _, c := range cases {
		a, err := r.expect(ExpectInput{ObjectID: id, Expected: map[string]any{"model": c.want}, Since: c.since})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := a.Data.Results[0]
		if got.Verdict != c.verdict || got.Reason != c.reason || a.Data.Verdict != c.verdict {
			t.Errorf("%s: %+v, overall %s; want %s (%s)", c.name, got, a.Data.Verdict, c.verdict, c.reason)
		}
	}
	// A value that is not an observed one cannot confirm anything, whatever it says: it is the intent, not the state.
	r.observedModel("SN-000102", "M3", "2030-01-01T11:00:00Z", model.BasisConfigured, model.GradeFact)
	a, err := r.expect(ExpectInput{ObjectID: id, Expected: map[string]any{"model": "M3"}})
	if err != nil || a.Data.Results[0].Verdict != VerdictUnverifiable || a.Data.Results[0].Reason != ReasonNotObserved {
		t.Errorf("a configured value: %+v, %v", a.Data, err)
	}
	if a.Data.Results[0].Observed != nil {
		t.Errorf("the answer shows %v as observed, but it was configured", a.Data.Results[0].Observed)
	}
}

// [REQ-226]
func TestExpectOverallAndRefusals(t *testing.T) {
	r := newRig(t, false)
	r.world()
	id := r.serverID("SN-000102")
	r.observedModel("SN-000102", "M3", "2030-01-01T11:00:00Z", model.BasisObserved, model.GradeFact)
	a, err := r.expect(ExpectInput{ObjectID: id, Expected: map[string]any{"model": "M3", "hostname": "srv.example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	// No hostname was written for this server: it cannot be verified, and that outweighs the one that is confirmed.
	if a.Data.Verdict != VerdictUnverifiable || a.Data.Counts[VerdictConfirmed] != 1 || a.Data.Counts[VerdictUnverifiable] != 1 {
		t.Errorf("overall %+v", a.Data)
	}
	a, err = r.expect(ExpectInput{ObjectID: id, Expected: map[string]any{"model": "M9", "hostname": "srv.example.test"}})
	if err != nil || a.Data.Verdict != VerdictContradicted {
		t.Errorf("a contradiction is the verdict of the whole: %+v, %v", a.Data, err)
	}
	for name, in := range map[string]ExpectInput{
		"nothing expected":   {ObjectID: id},
		"no such attribute":  {ObjectID: id, Expected: map[string]any{"colour": "red"}},
		"a view of intent":   {Common: Common{KG: "main", View: ViewAsDesigned}, ObjectID: id, Expected: map[string]any{"model": "M3"}},
		"a time that is not": {ObjectID: id, Expected: map[string]any{"model": "M3"}, Since: "yesterday"},
		"neither id nor key": {Expected: map[string]any{"model": "M3"}},
	} {
		if _, err := r.expect(in); err == nil {
			t.Errorf("%s was answered", name)
		}
	}
	// A value the reader may not see is not compared: it would tell the reader what it is by the verdict.
	sens := newRig(t, true)
	sens.world()
	sid := sens.serverID("SN-000102")
	sens.observedModel("SN-000102", "M3", "2030-01-01T11:00:00Z", model.BasisObserved, model.GradeFact)
	a, err = sens.eng.Expect(sens.ctx, ExpectInput{Common: sens.common(), ObjectID: sid, Expected: map[string]any{"model": "M3"}}, liar{})
	if err != nil || a.Data.Results[0].Verdict != VerdictUnverifiable || a.Data.Results[0].Reason != ReasonMasked || a.Data.Results[0].Observed != nil {
		t.Errorf("a masked value: %+v, %v", a.Data, err)
	}
}

// [REQ-108] [REQ-146] [REQ-152]
func TestFreshnessIsPerAttributeAndLiftedByTheLastFullRead(t *testing.T) {
	// The model of a server is static in the standard model, which expects nothing; here its property says a week.
	r := newRigWith(t, func(t *testing.T, fx *graph.Fixture) *model.Registry {
		return variantRegistry(t, fx, func(p *model.Property) {
			if p.AttrNo == graph.AttrServerModel {
				p.FreshWithin = "7d"
			}
		})
	})
	r.world()
	id := r.serverID("SN-000102")
	// It was written 9 days before the clock.
	r.observedModel("SN-000102", "M3", "2029-12-23T12:00:00Z", model.BasisObserved, model.GradeFact)
	get := func(eng *Engine) (AttributeValue, Freshness) {
		a, err := eng.Get(r.ctx, GetInput{Common: r.common(), ObjectID: id}, AllowAll())
		if err != nil {
			t.Fatal(err)
		}
		m, _ := attrByName(a.Data.Attributes, "model")
		return m, a.Meta.Freshness
	}
	m, env := get(r.eng)
	if m.Freshness == nil || m.Freshness.State != FreshnessStale || m.Freshness.ExpectedSeconds == nil || *m.Freshness.ExpectedSeconds != 7*24*3600 {
		t.Fatalf("model freshness %+v", m.Freshness)
	}
	if env.State != FreshnessStale || env.StaleCount < 1 {
		t.Errorf("the answer is %+v: one of its values is stale", env)
	}
	// The source was read in full an hour ago and the value did not change: it was seen again then.
	lifted := r.eng.WithObserver(fakeObserver{"inv": epoch.Add(-time.Hour)})
	m, _ = get(lifted)
	if m.Freshness.State != FreshnessFresh || m.Freshness.ObservedAt != "2030-01-01T11:00:00Z" || m.SeenAt != "2029-12-23T12:00:00Z" {
		t.Errorf("lifted by the last full read: %+v seen %s", m.Freshness, m.SeenAt)
	}
	// A source the observer does not name, and an observer that fails, lift nothing.
	for _, o := range []Observer{fakeObserver{"other": epoch}, failingObserver{}} {
		if m, _ = get(r.eng.WithObserver(o)); m.Freshness.State != FreshnessStale {
			t.Errorf("an observer that knows nothing of the source lifted it: %+v", m.Freshness)
		}
	}
	// max_staleness works on the same time: the lifted value is within a day, the plain one is not.
	within := func(eng *Engine) bool {
		a, err := eng.Get(r.ctx, GetInput{Common: r.common(func(c *Common) { c.MaxStaleness = 24 * time.Hour }), ObjectID: id}, AllowAll())
		if err != nil {
			t.Fatal(err)
		}
		m, _ := attrByName(a.Data.Attributes, "model")
		return !m.Stale && m.Value == "M3"
	}
	if within(r.eng) || !within(lifted) {
		t.Errorf("max_staleness: plain within = %v, lifted within = %v", within(r.eng), within(lifted))
	}
	// A past read is not lifted: the full read may be later than the point it reads.
	a, err := lifted.Get(r.ctx, GetInput{Common: r.common(func(c *Common) { seq := r.headSeq(); c.ChangeSeq = &seq }), ObjectID: id}, AllowAll())
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := attrByName(a.Data.Attributes, "model"); m.Freshness.State != FreshnessStale {
		t.Errorf("a read of a past point was lifted: %+v", m.Freshness)
	}
}

// [REQ-108]
func TestAPropertyWithNoExpectedPeriodIsNeverStale(t *testing.T) {
	period := model.Property{ChangeClass: model.ChangeStatic}
	f := freshOf(period, epoch.Add(-1000*time.Hour), epoch)
	if f.State != FreshnessNoPeriod || f.ExpectedSeconds != nil || f.AgeSeconds == nil || *f.AgeSeconds != 1000*3600 {
		t.Errorf("a static property: %+v", f)
	}
	if f := freshOf(model.Property{ChangeClass: model.ChangeSlow}, time.Time{}, epoch); f.State != FreshnessUnknown || f.AgeSeconds != nil {
		t.Errorf("a period is expected and no time is known: %+v", f)
	}
}
