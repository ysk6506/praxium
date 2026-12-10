package kgread_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The health and the quality are read through the permission of the caller, judged in one place (ADR-0203): the scope is made from the read filter that the
// reads of the KG use, so a caller sees of the health what its grants let it read of the KG. The names are made up.

var obsNow = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

// withObserve gives the world an observability over a memory store with the health of the two sources, one of which fails.
func (w *world) withObserve(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	kgs, err := w.store.ListKGs(ctx)
	if err != nil || len(kgs) == 0 {
		t.Fatalf("%v %d", err, len(kgs))
	}
	kg := kgs[0]
	st := observe.NewMem()
	svc := observe.New(observe.Config{Store: st, Defs: observe.SampleDefinitions(), KGs: w.store, Registry: func() *model.Registry { return w.svc.Registry }, Clock: kernel.NewManualClock(obsNow)})
	row := func(kind, id, state, own string, causes ...observe.CauseRef) observe.Health {
		return observe.Health{KG: kg.ID.String(), Kind: kind, ID: id, State: state, Own: own, Causes: causes, Since: obsNow.Add(-time.Hour), Evaluated: obsNow}
	}
	bad := observe.CauseRef{Kind: observe.ResSource, ID: "src_servers", Check: "run_failed", State: observe.Failing}
	rows := []observe.Health{
		row(observe.ResSource, "src_racks", observe.Healthy, observe.Healthy),
		row(observe.ResSource, "src_servers", observe.Failing, observe.Failing, bad),
		row(observe.ResDataset, "src_racks/ds_racks", observe.Healthy, observe.Healthy),
		row(observe.ResDataset, "src_servers/ds_servers", observe.AffectedUpstream, observe.Healthy, bad),
		row(observe.ResFeed, "f_racks", observe.Healthy, observe.Healthy),
		row(observe.ResFeed, "f_servers", observe.AffectedUpstream, observe.Healthy, bad),
		row(observe.ResObjectType, "Rack", observe.Healthy, observe.Healthy),
		row(observe.ResObjectType, "PhysicalServer", observe.AffectedUpstream, observe.Healthy, bad),
	}
	if _, err := st.ReplaceHealth(ctx, kg.ID.String(), rows, obsNow); err != nil {
		t.Fatal(err)
	}
	w.svc.Observe = svc
}

func ids(rows []observe.Health) map[string]bool {
	out := map[string]bool{}
	for _, r := range rows {
		out[r.Kind+" "+r.ID] = true
	}
	return out
}

// [REQ-181] a caller whose grant covers every type sees all of the health, with the number of what is hidden (none).
func TestHealthOfTheWholeScope(t *testing.T) {
	w := newWorld(t)
	w.withObserve(t)
	v, p := w.svc.Health(context.Background(), w.req("main"))
	if p != nil || len(v.Rows) != 8 || v.AnyHid || v.Hidden == nil || *v.Hidden != 0 {
		t.Fatalf("%+v %+v", p, v)
	}
	if v.ByState[observe.AffectedUpstream] != 3 || v.ByState[observe.Failing] != 1 {
		t.Errorf("the counts by state: %+v", v.ByState)
	}
}

// [REQ-181] [REQ-161] a grant that names one type shows the health of what that type is made of and hides the rest, and the number of what is hidden is not
// told to a caller whose scope is not the whole.
func TestHealthIsCutByTheGrantsOfTheCaller(t *testing.T) {
	w := newWorld(t)
	w.withObserve(t)
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}, access.GradeOpen)}})
	v, p := w.svc.Health(context.Background(), w.req("main"))
	if p != nil {
		t.Fatal(p)
	}
	seen := ids(v.Rows)
	for _, want := range []string{"object_type Rack", "source src_racks", "feed f_racks", "dataset src_racks/ds_racks"} {
		if !seen[want] {
			t.Errorf("%s is hidden from a caller that reads Rack", want)
		}
	}
	for _, not := range []string{"object_type PhysicalServer", "source src_servers", "feed f_servers", "dataset src_servers/ds_servers"} {
		if seen[not] {
			t.Errorf("%s is shown to a caller that does not read it", not)
		}
	}
	if !v.AnyHid || v.Hidden != nil {
		t.Errorf("hidden: %v %v", v.AnyHid, v.Hidden)
	}
	// the one that is hidden is not found, as if it were not there
	if _, p := w.svc.HealthOf(context.Background(), w.req("main"), observe.ResObjectType, "PhysicalServer"); p == nil || p.Code != "not_found.resource" {
		t.Errorf("a hidden resource: %+v", p)
	}
	if d, p := w.svc.HealthOf(context.Background(), w.req("main"), observe.ResSource, "src_racks"); p != nil || d.Row.State != observe.Healthy || d.ByKind[observe.ResObjectType] != 1 {
		t.Errorf("a visible resource: %+v %+v", p, d)
	}
}

// [REQ-181] a caller whose grants cover no type sees no health at all, and the question health says that something is hidden.
func TestHealthOfACallerThatReadsNothing(t *testing.T) {
	w := newWorld(t)
	w.withObserve(t)
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "NoSuchType"}}}, access.GradeOpen)}})
	res, p := w.svc.AskHealth(context.Background(), w.req("main"), body(`{}`))
	if p != nil {
		t.Fatal(p)
	}
	data := res.Data.(map[string]any)
	if items := data["items"].([]map[string]any); len(items) != 0 {
		t.Errorf("items: %d", len(items))
	}
	if res.Meta["some_hidden"] != true {
		t.Errorf("meta: %+v", res.Meta)
	}
}

// [REQ-187] the question health: one resource with what is downstream, or the resources of some states, cut by the limit.
func TestTheQuestionHealth(t *testing.T) {
	w := newWorld(t)
	w.withObserve(t)
	ctx := context.Background()
	res, p := w.svc.AskHealth(ctx, w.req("main"), body(`{"states":["failing","affected_upstream"],"limit":2}`))
	if p != nil {
		t.Fatal(p)
	}
	data := res.Data.(map[string]any)
	sum := data["summary"].(map[string]any)
	if sum["matching"] != 4 || sum["total"] != 8 || len(data["items"].([]map[string]any)) != 2 || res.Meta["truncated"] != true {
		t.Errorf("%+v %+v", data, res.Meta)
	}
	one, p := w.svc.AskHealth(ctx, w.req("main"), body(`{"resource_kind":"source","resource_id":"src_servers","include":["downstream"]}`))
	if p != nil {
		t.Fatal(p)
	}
	r := one.Data.(map[string]any)["resource"].(map[string]any)
	if r["health_state"] != observe.Failing || r["downstream"] == nil {
		t.Errorf("%+v", r)
	}
	for body_, field := range map[string]string{`{"resource_kind":"source"}`: "/resource_id", `{"states":["sad"]}`: "/states/0", `{"limit":9000}`: "/limit", `{"include":["all"]}`: "/include/0", `{"x":1}`: "/x"} {
		_, p := w.svc.AskHealth(ctx, w.req("main"), body(body_))
		if p == nil || p.Code != "invalid_input.field" || len(p.Fields) != 1 || p.Fields[0].Pointer != field {
			t.Errorf("%s: %+v", body_, p)
		}
	}
	_, p = w.svc.AskHealth(ctx, w.req("no-such-kg"), body(`{}`))
	if p == nil || p.Code != "not_found.resource" {
		t.Errorf("an unknown KG: %+v", p)
	}
}

// [REQ-187] an answer read from the KG carries the hint of the health of what it read, and none when the server judges none.
func TestTheHintRidesOnTheMetaOfAnAnswer(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	ans, p := w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"PhysicalServer","limit":2,"shape":"items"}`))
	if p != nil {
		t.Fatal(p)
	}
	if _, has := ans.Meta["health_hint"]; has {
		t.Fatalf("a server that judges no health gives no hint: %v", ans.Meta["health_hint"])
	}
	w.withObserve(t)
	ans, p = w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"PhysicalServer","limit":2,"shape":"items"}`))
	if p != nil {
		t.Fatal(p)
	}
	hint, _ := ans.Meta["health_hint"].(map[string]any)
	if hint["has_unhealthy_inputs"] != true || hint["worst_state"] != observe.AffectedUpstream || hint["total"] != 1 {
		t.Fatalf("the hint: %+v", ans.Meta["health_hint"])
	}
	healthy, _ := w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"Rack","limit":2,"shape":"items"}`))
	if h, _ := healthy.Meta["health_hint"].(map[string]any); h["has_unhealthy_inputs"] != false || h["worst_state"] != observe.Healthy {
		t.Errorf("a healthy type: %+v", healthy.Meta["health_hint"])
	}
}

// [REQ-150] the question quality gives the series kept at each version, cut by the scope, and compares the newest two points.
func TestTheQuestionQuality(t *testing.T) {
	w := newWorld(t)
	w.withObserve(t)
	ctx := context.Background()
	kgs, _ := w.store.ListKGs(ctx)
	kg := kgs[0].ID.String()
	sig := func(typ, attr string, seq int64, num, den int64) observe.Signal {
		return observe.Signal{KG: kg, Kind: observe.ResAttribute, ID: typ + "." + attr, Metric: observe.MAttributeFill, Window: observe.WindowVersion,
			At: obsNow.Add(time.Duration(seq) * time.Minute), Value: float64(num) / float64(den), Num: num, Den: den, Seq: seq}
	}
	if err := w.svc.Observe.Store().AppendSignals(ctx, []observe.Signal{sig("Rack", "name", 1, 8, 10), sig("Rack", "name", 2, 9, 10), sig("PhysicalServer", "name", 2, 1, 10)}); err != nil {
		t.Fatal(err)
	}
	res, p := w.svc.AskQuality(ctx, w.req("main"), body(`{"metrics":["attribute_fill"],"compare":true}`))
	if p != nil {
		t.Fatal(p)
	}
	series := res.Data.(map[string]any)["series"].([]map[string]any)
	if len(series) != 2 || res.Meta["some_hidden"] != false {
		t.Fatalf("%+v %+v", series, res.Meta)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}, access.GradeOpen)}})
	res, p = w.svc.AskQuality(ctx, w.req("main"), body(`{"metrics":["attribute_fill"],"compare":true}`))
	if p != nil {
		t.Fatal(p)
	}
	series = res.Data.(map[string]any)["series"].([]map[string]any)
	if len(series) != 1 || series[0]["resource_id"] != "Rack.name" || res.Meta["some_hidden"] != true {
		t.Fatalf("a caller that reads Rack: %+v %+v", series, res.Meta)
	}
	cmp, _ := series[0]["compare"].(map[string]any)
	if d, _ := cmp["delta"].(float64); d < 0.0999 || d > 0.1001 {
		t.Errorf("the comparison of the two versions: %+v", cmp)
	}
	for b, field := range map[string]string{`{"metrics":["run_result"]}`: "", `{"since":"yesterday"}`: "/since", `{"limit":501}`: "/limit"} {
		if _, p := w.svc.AskQuality(ctx, w.req("main"), body(b)); p == nil {
			t.Errorf("%s (%s) is refused", b, field)
		}
	}
}

// a server that judges no health answers server.unavailable on every read of it
func TestWithoutObservabilityTheReadsAreUnavailable(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, p := w.svc.Health(ctx, w.req("main")); p == nil || p.Code != "server.unavailable" {
		t.Errorf("health: %+v", p)
	}
	if _, p := w.svc.AskQuality(ctx, w.req("main"), body(`{}`)); p == nil || p.Code != "server.unavailable" {
		t.Errorf("quality: %+v", p)
	}
	if _, _, p := w.svc.Signals(ctx, w.req("main"), observe.SeriesQuery{}); p == nil || p.Code != "server.unavailable" {
		t.Errorf("signals: %+v", p)
	}
	if _, p := w.svc.Objectives(ctx, w.req("main")); p == nil || p.Code != "server.unavailable" {
		t.Errorf("objectives: %+v", p)
	}
}

// [REQ-187] [REQ-181] the scope of a caller whose grants cut the rows of Rack by a condition (ADR-0204) is made in the one place: it sees Rack, not the other
// types, and reads no number over the rows of Rack; the hint on its answer names the dataset that has no data and not what is wrong with its records.
func TestTheHintAndTheScopeOfACallerWhoseRowsAreCut(t *testing.T) {
	w := newWorld(t)
	w.svc.Registry = scopedRegistry(t, w)
	w.withObserve(t)
	ctx := context.Background()
	st := w.svc.Observe.Store()
	kgs, _ := w.store.ListKGs(ctx)
	kg := kgs[0].ID.String()
	rows, err := st.Health(ctx, kg)
	if err != nil {
		t.Fatal(err)
	}
	noData := observe.CauseRef{Kind: observe.ResDataset, ID: "src_racks/ds_racks", Check: observe.CheckNoData, State: observe.Degraded}
	for i, r := range rows {
		if r.Kind == observe.ResObjectType && r.ID == "Rack" {
			rows[i].State, rows[i].Causes = observe.AffectedUpstream, []observe.CauseRef{noData}
		}
	}
	if _, err := st.ReplaceHealth(ctx, kg, rows, obsNow); err != nil {
		t.Fatal(err)
	}
	hintOf := func() map[string]any {
		ans, p := w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"Rack","limit":2,"shape":"items"}`))
		if p != nil {
			t.Fatal(p)
		}
		raw, err := json.Marshal(ans.Meta["health_hint"])
		if err != nil {
			t.Fatal(err)
		}
		var h map[string]any
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatal(err)
		}
		return h
	}
	firstItem := func(h map[string]any) map[string]any {
		items, _ := h["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("the items of the hint: %+v", h)
		}
		return items[0].(map[string]any)
	}
	whole := hintOf()
	if it := firstItem(whole); it["cause"].(map[string]any)["check"] != observe.CheckNoData {
		t.Fatalf("a caller that reads every row is told why: %+v", whole)
	}
	cond := access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}, Conditions: map[string][]string{"domain_scope_label": {"alpha"}}}
	w.withGrants(book{grants: []access.Grant{viewerGrant(cond, access.GradeOpen)}})
	sc, p := w.svc.ObserveScope(ctx, w.req("main"))
	if p != nil {
		t.Fatal(p)
	}
	if !sc.RowCut() || !sc.SeesType("Rack") || sc.SeesType("PhysicalServer") || sc.Counts(observe.ResObjectType, "Rack", nil) || sc.Whole() {
		t.Errorf("the scope: cut %v, sees Rack %v, sees PhysicalServer %v", sc.RowCut(), sc.SeesType("Rack"), sc.SeesType("PhysicalServer"))
	}
	cut := hintOf()
	if it := firstItem(cut); it["health_state"] != observe.AffectedUpstream || it["cause"].(map[string]any)["check"] != "" {
		t.Errorf("the hint of a caller whose rows are cut: %+v", cut)
	}
}
