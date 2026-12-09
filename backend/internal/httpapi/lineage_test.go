package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/lineage"
)

// The tests of the routes of the lineage of the definitions over a fake service (REQ-172, REQ-186, REQ-122). The documents and the names
// are made up.

func lnGraph() *lineage.Graph {
	col := func(names ...string) []ingest.Column {
		out := []ingest.Column{}
		for _, n := range names {
			out = append(out, ingest.Column{Name: n})
		}
		return out
	}
	src := ingest.Source{ID: "src_inventory", Adapter: "file", Datasets: []ingest.Dataset{{ID: "ds_servers", NaturalKey: []string{"asset_id"}, Columns: col("asset_id", "hostname")}}}
	m := ingest.Mapping{ID: "src_inventory", Feeds: []ingest.Feed{{ID: "f_servers", Dataset: "ds_servers", ObjectType: "PhysicalServer", Basis: "configured",
		Attributes: []ingest.AttrMap{{Attribute: "name", Column: "hostname", Rank: 1}}}}}
	return lineage.Build(lineage.Input{SetNo: 13, SetHash: diSet, Sources: []lineage.SourceDoc{{ItemID: "item-0000000000000001", Source: src}},
		Mappings: []lineage.MappingDoc{{ItemID: "item-0000000000000002", Mapping: m, SourceID: "src_inventory"}}})
}

func lnServer(t *testing.T) *irEnv {
	f := diNewFake()
	f.graph = lnGraph()
	return diServer(t, f, access.RoleViewer)
}

// [REQ-172] the graph is the whole one, or what an item reaches in a direction, and each answer fits the contract.
func TestLineageGraphRoute(t *testing.T) {
	e := lnServer(t)
	r := e.get("/v1/definitions-lineage")
	e.irFits("GET", "/v1/definitions-lineage", r)
	data := r.json(t)["data"].(map[string]any)
	if r.status != 200 || len(data["nodes"].([]any)) < 5 || len(data["edges"].([]any)) < 4 {
		t.Fatalf("the graph: %d %s", r.status, r.body)
	}
	if set := r.json(t)["meta"].(map[string]any)["definition_set"].(map[string]any); set["set_no"] != 13.0 {
		t.Errorf("the set: %v", set)
	}
	r = e.get("/v1/definitions-lineage?item_id=item-0000000000000001&direction=down")
	e.irFits("GET", "/v1/definitions-lineage", r)
	if nodes := r.json(t)["data"].(map[string]any)["nodes"].([]any); r.status != 200 || len(nodes) < 5 {
		t.Errorf("what the source reaches: %d %s", r.status, r.body)
	}
	if r = e.get("/v1/definitions-lineage?item_id=item-ffffffffffffffff"); r.status != 404 {
		t.Errorf("an unknown item: %d %s", r.status, r.body)
	}
	if r = e.get("/v1/definitions-lineage?direction=sideways"); r.status != 400 {
		t.Errorf("an unknown direction: %d %s", r.status, r.body)
	}
	if r = e.get("/v1/definitions-lineage?color=red"); r.status != 400 {
		t.Errorf("an unknown parameter: %d %s", r.status, r.body)
	}
}

// [REQ-172] [REQ-186] what-depends answers what a deleted column reaches, and says which field of a wrong target is wrong.
func TestLineageWhatDependsRoute(t *testing.T) {
	e := lnServer(t)
	body := `{"target":{"kind":"column","source":"src_inventory","dataset":"ds_servers","column":"hostname"},"action":"delete"}`
	r := e.irPost("/v1/definitions-lineage/what-depends", body, "")
	e.irFits("POST", "/v1/definitions-lineage/what-depends", r)
	data := r.json(t)["data"].(map[string]any)
	deps := data["depends"].([]any)
	if r.status != 200 || len(deps) != 1 || deps[0].(map[string]any)["class"] != "will_break" || deps[0].(map[string]any)["item_id"] != "item-0000000000000002" {
		t.Fatalf("the answer: %d %s", r.status, r.body)
	}
	if types := data["types"].([]any); len(types) != 1 || types[0].(map[string]any)["name"] != "PhysicalServer" {
		t.Errorf("the types: %s", r.body)
	}
	r = e.irPost("/v1/definitions-lineage/what-depends", `{"target":{"kind":"object_type","object_type":"PhysicalServer"}}`, "")
	e.irFits("POST", "/v1/definitions-lineage/what-depends", r)
	if got := r.json(t)["data"].(map[string]any); r.status != 200 || got["action"] != "modify" {
		t.Errorf("a type, no action: %d %s", r.status, r.body)
	}
	for _, c := range []struct {
		body   string
		status int
	}{
		{`{"target":{"kind":"column","source":"src_inventory"},"action":"delete"}`, 422},
		{`{"target":{"kind":"table"}}`, 422},
		{`{"target":{"kind":"feed","feed":"f_servers"},"action":"rename"}`, 422},
		{`{"target":{"kind":"feed","feed":"f_none"},"action":"delete"}`, 404},
		{`{"target":{"kind":"feed","feed":"f_servers"},"extra":1}`, 422},
	} {
		r = e.irPost("/v1/definitions-lineage/what-depends", c.body, "")
		e.irFits("POST", "/v1/definitions-lineage/what-depends", r)
		if r.status != c.status {
			t.Errorf("%s: %d %s, want %d", c.body, r.status, r.body, c.status)
		}
	}
}

// [REQ-122] trace gives the record and the rule of a value, and refuses a question it cannot read.
func TestLineageTraceRoute(t *testing.T) {
	e := lnServer(t)
	path := "/v1/definitions-lineage/trace?source_ref=src_inventory/ds_servers/a-1&object_type=PhysicalServer&attribute=name"
	r := e.get(path)
	e.irFits("GET", "/v1/definitions-lineage/trace", r)
	data := r.json(t)["data"].(map[string]any)
	rules := data["rules"].([]any)
	if r.status != http.StatusOK || data["record"].(map[string]any)["row_key"] != "a-1" || len(rules) != 1 || rules[0].(map[string]any)["column"] != "hostname" ||
		rules[0].(map[string]any)["feed"] != "f_servers" {
		t.Fatalf("the trace: %d %s", r.status, r.body)
	}
	for _, target := range []string{
		"/v1/definitions-lineage/trace",
		"/v1/definitions-lineage/trace?source_ref=probe&object_type=Rack&attribute=name",
		"/v1/definitions-lineage/trace?source_ref=a/b/c&object_type=Rack",
		"/v1/definitions-lineage/trace?source_ref=a/b/c&object_type=Rack&link_type=x",
	} {
		r = e.get(target)
		e.irFits("GET", "/v1/definitions-lineage/trace", r)
		if r.status != 400 {
			t.Errorf("%s: %d %s", target, r.status, r.body)
		}
	}
}
