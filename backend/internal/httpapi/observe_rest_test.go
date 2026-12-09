package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The routes of the health of the data (ADR-0203, REQ-180, REQ-181, REQ-182, REQ-187, REQ-150) over an observability in memory with made-up health and
// signals. What the rows are made of is tested in the observe unit; here the routes, the shapes against the contract and the hint on the answers.

type obsRestDefs struct {
	g    *lineage.Graph
	objs []observe.Objective
}

func (d obsRestDefs) Lineage(context.Context) (*lineage.Graph, error)       { return d.g, nil }
func (d obsRestDefs) Sources(context.Context) ([]observe.SourceInfo, error) { return nil, nil }
func (d obsRestDefs) Objectives(context.Context) ([]observe.Objective, error) {
	return d.objs, nil
}

func obsRestLineage() *lineage.Graph {
	cols := func(names ...string) []ingest.Column {
		out := make([]ingest.Column, 0, len(names))
		for _, n := range names {
			out = append(out, ingest.Column{Name: n})
		}
		return out
	}
	racks := ingest.Source{ID: "src_racks", Adapter: "file", Datasets: []ingest.Dataset{{ID: "ds_racks", NaturalKey: []string{"rack_id"}, Columns: cols("rack_id", "label")}}}
	servers := ingest.Source{ID: "src_servers", Adapter: "file", Datasets: []ingest.Dataset{{ID: "ds_servers", NaturalKey: []string{"asset_id"}, Columns: cols("asset_id", "hostname")}}}
	m1 := ingest.Mapping{ID: "src_racks", Feeds: []ingest.Feed{{ID: "f_racks", Dataset: "ds_racks", ObjectType: "Rack", Basis: "configured", CreatesObjects: true,
		Attributes: []ingest.AttrMap{{Attribute: "name", Column: "label"}}, Identity: []ingest.IdentityMap{{Components: []ingest.KeyComponent{{Property: "rack_id", Column: "rack_id"}}}}}}}
	m2 := ingest.Mapping{ID: "src_servers", Feeds: []ingest.Feed{{ID: "f_servers", Dataset: "ds_servers", ObjectType: "PhysicalServer", Basis: "configured", CreatesObjects: true,
		Attributes: []ingest.AttrMap{{Attribute: "name", Column: "hostname"}}, Identity: []ingest.IdentityMap{{Components: []ingest.KeyComponent{{Property: "asset_id", Column: "asset_id"}}}}}}}
	return lineage.Build(lineage.Input{SetNo: 1, SetHash: "h",
		Sources:  []lineage.SourceDoc{{ItemID: "i1", Source: racks}, {ItemID: "i2", Source: servers}},
		Mappings: []lineage.MappingDoc{{ItemID: "i3", Mapping: m1, SourceID: "src_racks"}, {ItemID: "i4", Mapping: m2, SourceID: "src_servers"}}})
}

// obsWorld is a server whose KG has the health of two sources, one of which fails, some points of the quality and one objective.
func obsWorld(t *testing.T) *kgWorld {
	t.Helper()
	min := 0.9
	obj, problems := observe.ObjectiveDoc{ID: "ob.racks-named", Target: observe.Target{Kind: observe.ResObjectType, ID: "Rack"}, Kind: observe.ObjFillRate,
		Threshold: observe.Threshold{Min: &min}}.Normalize()
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	return buildKGWorld(t, kgOptions{observe: func(store *graph.ScratchStore, kg graph.KG, reg *model.Registry, clock kernel.Clock) *observe.Service {
		st := observe.NewMem()
		svc := observe.New(observe.Config{Store: st, Defs: obsRestDefs{g: obsRestLineage(), objs: []observe.Objective{obj}}, KGs: store, Registry: func() *model.Registry { return reg }, Clock: clock})
		now := clock.Now()
		id := kg.ID.String()
		bad := observe.CauseRef{Kind: observe.ResSource, ID: "src_servers", Check: "run_failed", State: observe.Failing}
		row := func(kind, rid, state, own string, causes ...observe.CauseRef) observe.Health {
			return observe.Health{KG: id, Kind: kind, ID: rid, State: state, Own: own, Causes: causes, Since: now.Add(-time.Hour), Evaluated: now, Set: 1}
		}
		ctx := context.Background()
		if _, err := st.ReplaceHealth(ctx, id, []observe.Health{
			row(observe.ResSource, "src_racks", observe.Healthy, observe.Healthy),
			row(observe.ResSource, "src_servers", observe.Failing, observe.Failing, bad),
			row(observe.ResDataset, "src_servers/ds_servers", observe.AffectedUpstream, observe.Healthy, bad),
			row(observe.ResFeed, "f_servers", observe.AffectedUpstream, observe.Healthy, bad),
			row(observe.ResObjectType, "Rack", observe.Healthy, observe.Healthy),
			row(observe.ResObjectType, "PhysicalServer", observe.AffectedUpstream, observe.Healthy, bad),
		}, now); err != nil {
			t.Fatal(err)
		}
		fill := func(seq int64, num, den int64) observe.Signal {
			return observe.Signal{KG: id, Kind: observe.ResAttribute, ID: "Rack.name", Metric: observe.MAttributeFill, Window: observe.WindowVersion,
				At: now.Add(time.Duration(seq) * time.Minute), Value: float64(num) / float64(den), Num: num, Den: den, Seq: seq}
		}
		run := observe.Signal{KG: id, Kind: observe.ResDataset, ID: "src_servers/ds_servers", Metric: observe.MRecordsReceived, Window: observe.WindowRun, At: now, Value: 120, Run: 7, Set: 1}
		if err := st.AppendSignals(ctx, []observe.Signal{fill(1, 8, 10), fill(2, 9, 10), run}); err != nil {
			t.Fatal(err)
		}
		return svc
	}}, access.RoleViewer)
}

func okJSON(t *testing.T, r reply) map[string]any {
	t.Helper()
	if r.status != http.StatusOK {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	return r.json(t)
}

// [REQ-181] [REQ-148] the health of a KG is a list with the summary by state, and what the routes answer fits the contract.
func TestHealthOfAKGIsAListWithItsSummary(t *testing.T) {
	w := obsWorld(t)
	validator := contractValidator(t)
	r := w.get("/v1/kgs/main/health?filter[health_state][in]=failing,affected_upstream&sort=resource_kind,resource_id")
	if err := validator.ValidateResponse("GET", "/v1/kgs/{kg}/health", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatal(err)
	}
	body := okJSON(t, r)
	rows := body["data"].([]any)
	if len(rows) != 4 {
		t.Fatalf("rows: %s", r.body)
	}
	first := rows[0].(map[string]any)
	if first["resource_kind"] != "dataset" || first["health_state"] != "affected_upstream" || first["since"] == nil {
		t.Errorf("first: %+v", first)
	}
	if causes := first["cause_refs"].([]any); len(causes) != 1 || causes[0].(map[string]any)["resource_id"] != "src_servers" {
		t.Errorf("the root cause: %+v", first["cause_refs"])
	}
	meta := body["meta"].(map[string]any)
	sum := meta["summary"].(map[string]any)
	by := sum["by_state"].(map[string]any)
	if sum["total"] != float64(6) || by["failing"] != float64(1) || by["affected_upstream"] != float64(3) || meta["some_hidden"] != false {
		t.Errorf("meta: %+v", meta)
	}
	if bad := w.get("/v1/kgs/main/health?filter[colour][equals]=red"); bad.status != 400 {
		t.Errorf("an unknown filter: %d", bad.status)
	}
	if none := w.get("/v1/kgs/no-such-kg/health"); none.status != 404 {
		t.Errorf("an unknown KG: %d %s", none.status, none.body)
	}
}

// [REQ-181] one resource with its checks, its roots and what is downstream of it; one that is not there is not found.
func TestHealthOfOneResourceWithWhatIsDownstream(t *testing.T) {
	w := obsWorld(t)
	validator := contractValidator(t)
	r := w.get("/v1/kgs/main/health/source/src_servers")
	if err := validator.ValidateResponse("GET", "/v1/kgs/{kg}/health/{resource_kind}/{resource_id}", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatal(err)
	}
	d := okJSON(t, r)["data"].(map[string]any)
	down := d["downstream"].(map[string]any)
	if d["health_state"] != "failing" || down["count"] != float64(3) || down["by_kind"].(map[string]any)["object_type"] != float64(1) {
		t.Errorf("%+v", d)
	}
	if nf := w.get("/v1/kgs/main/health/source/src_nothing"); nf.status != 404 || nf.code(t) != "not_found.resource" {
		t.Errorf("no such resource: %d %s", nf.status, nf.body)
	}
}

// [REQ-187] [REQ-150] the predefined queries health and quality answer in the shape of the contract.
func TestTheQueriesHealthAndQuality(t *testing.T) {
	w := obsWorld(t)
	validator := contractValidator(t)
	for _, c := range []struct{ target, template, body string }{
		{"/v1/kgs/main/queries:health", "/v1/kgs/{kg}/queries:health", `{"states":["failing"]}`},
		{"/v1/kgs/main/queries:health", "/v1/kgs/{kg}/queries:health", `{"resource_kind":"feed","resource_id":"f_servers","include":["downstream"]}`},
		{"/v1/kgs/main/queries:quality", "/v1/kgs/{kg}/queries:quality", `{"metrics":["attribute_fill"],"compare":true}`},
		{"/v1/kgs/main/queries:quality", "/v1/kgs/{kg}/queries:quality", `{}`},
		{"/v1/metrics/query", "/v1/metrics/query", `{"kg":"main","metrics":["records_received"]}`},
		{"/v1/metrics/query", "/v1/metrics/query", `{}`},
	} {
		r := w.post(c.target, c.body)
		if err := validator.ValidateResponse("POST", c.template, r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
			t.Fatalf("%s %s: %v: %s", c.target, c.body, err, r.body)
		}
		if r.status != 200 {
			t.Fatalf("%s %s: %d %s", c.target, c.body, r.status, r.body)
		}
	}
	q := okJSON(t, w.post("/v1/kgs/main/queries:quality", `{"metrics":["attribute_fill"],"compare":true}`))["data"].(map[string]any)
	series := q["series"].([]any)[0].(map[string]any)
	cmp := series["compare"].(map[string]any)
	if series["resource_id"] != "Rack.name" || len(series["points"].([]any)) != 2 || cmp["delta"].(float64) < 0.0999 {
		t.Errorf("the comparison of the two versions: %+v", series)
	}
	pts := okJSON(t, w.post("/v1/metrics/query", `{"metrics":["records_received"]}`))["data"].([]any)
	if len(pts) != 1 || pts[0].(map[string]any)["run_id"] != float64(7) {
		t.Errorf("the signals: %+v", pts)
	}
	for _, c := range []struct{ target, body, code string }{
		{"/v1/kgs/main/queries:health", `{"states":["sad"]}`, "invalid_input.field"},
		{"/v1/kgs/main/queries:quality", `{"metrics":["run_result"]}`, "invalid_input.field"},
		{"/v1/metrics/query", `{"metrics":["nothing_here"]}`, "invalid_input.field"},
		{"/v1/metrics/query", `{"resource_kind":"feed"}`, "invalid_input.field"},
		{"/v1/metrics/query", `{"since":"yesterday"}`, "invalid_input.field"},
		{"/v1/kgs/no-such-kg/queries:health", `{}`, "not_found.resource"},
	} {
		if r := w.post(c.target, c.body); r.status < 400 || r.code(t) != c.code {
			t.Errorf("%s %s: %d %s", c.target, c.body, r.status, r.body)
		}
	}
}

// [REQ-180] the catalog of the metrics is the closed list, filtered like any list.
func TestTheCatalogOfTheMetrics(t *testing.T) {
	w := obsWorld(t)
	validator := contractValidator(t)
	r := w.get("/v1/metrics?filter[area][equals]=objects&sort=name")
	if err := validator.ValidateResponse("GET", "/v1/metrics", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatal(err)
	}
	rows := okJSON(t, r)["data"].([]any)
	if len(rows) < 5 {
		t.Fatalf("rows: %d", len(rows))
	}
	for _, m := range rows {
		if m.(map[string]any)["area"] != "objects" {
			t.Errorf("%+v", m)
		}
	}
	all := okJSON(t, w.get("/v1/metrics?limit=100"))["data"].([]any)
	if len(all) != len(observe.Catalog()) {
		t.Errorf("%d of %d", len(all), len(observe.Catalog()))
	}
}

// [REQ-182] the objectives of the definition store with where each stands.
func TestTheObjectivesAndWhereTheyStand(t *testing.T) {
	w := obsWorld(t)
	validator := contractValidator(t)
	r := w.get("/v1/objectives?kg=main")
	if err := validator.ValidateResponse("GET", "/v1/objectives", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatal(err)
	}
	rows := okJSON(t, r)["data"].([]any)
	if len(rows) != 1 {
		t.Fatalf("%s", r.body)
	}
	o := rows[0].(map[string]any)
	if o["objective_id"] != "ob.racks-named" || o["kind"] != "fill_rate" || o["state"] != "unknown" || o["miss_ratio"] != float64(0) {
		t.Errorf("%+v", o)
	}
	if none := w.get("/v1/objectives?kg=no-such-kg"); none.status != 404 {
		t.Errorf("an unknown KG: %d", none.status)
	}
}

// [REQ-187] an answer read from the KG carries the hint, and what it says follows the health of what the answer read.
func TestTheHintOnTheAnswersOfTheKG(t *testing.T) {
	w := obsWorld(t)
	validator := contractValidator(t)
	r := w.post("/v1/kgs/main/queries:find", `{"object_type":"PhysicalServer","limit":2,"shape":"items"}`)
	if err := validator.ValidateResponse("POST", "/v1/kgs/{kg}/queries:find", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatalf("%v: %s", err, r.body)
	}
	hint := okJSON(t, r)["meta"].(map[string]any)["health_hint"].(map[string]any)
	items := hint["items"].([]any)
	if hint["has_unhealthy_inputs"] != true || hint["worst_state"] != "affected_upstream" || len(items) != 1 {
		t.Fatalf("%+v", hint)
	}
	if cause := items[0].(map[string]any)["cause"].(map[string]any); cause["resource_id"] != "src_servers" || cause["check"] != "run_failed" {
		t.Errorf("the cause: %+v", cause)
	}
	ok := okJSON(t, w.post("/v1/kgs/main/queries:find", `{"object_type":"Rack","limit":2,"shape":"items"}`))["meta"].(map[string]any)["health_hint"].(map[string]any)
	if ok["has_unhealthy_inputs"] != false {
		t.Errorf("a healthy type: %+v", ok)
	}
	// the short form of the read carries it too
	g := okJSON(t, w.get("/v1/kgs/main/objects?filter[object_type][equals]=PhysicalServer&limit=1"))["meta"].(map[string]any)
	if g["health_hint"] == nil {
		t.Errorf("the meta of the short form: %+v", g)
	}
}

// the routes of a server that judges no health say so, but the catalog of the metrics is of the build
func TestWithoutObservabilityTheRoutesSayUnavailable(t *testing.T) {
	w := newKGHarness(t)
	for _, target := range []string{"/v1/kgs/main/health", "/v1/kgs/main/health/source/src_servers", "/v1/objectives"} {
		if r := w.get(target); r.status != 503 {
			t.Errorf("%s: %d", target, r.status)
		}
	}
	if r := w.post("/v1/kgs/main/queries:health", `{}`); r.status != 503 {
		t.Errorf("health query: %d", r.status)
	}
	if r := w.get("/v1/metrics"); r.status != 200 {
		t.Errorf("catalog: %d", r.status)
	}
	if r := w.post("/v1/kgs/main/queries:find", `{"object_type":"Rack","limit":1,"shape":"items"}`); strings.Contains(string(r.body), "health_hint") {
		t.Errorf("a hint with no observability: %s", r.body)
	}
}
