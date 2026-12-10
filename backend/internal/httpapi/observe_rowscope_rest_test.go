package httpapi_test

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// A caller whose grants cut the rows of a type by object conditions (ADR-0204) reads the health and the metrics of what it reads, and none of the numbers made
// over the rows it may not read (ADR-0203 decision 12). The server judges it by the grants it holds, as for any read.

func conditionedWorld(t *testing.T) (*kgWorld, *grStore) {
	t.Helper()
	store := &grStore{clock: kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))}
	return obsWorldWith(t, kgOptions{grants: store, scopeKeys: true}, true), store
}

func cutGrant() access.Grant {
	return access.Grant{ID: "g-1", SubjectID: "test-user", SubjectKind: access.SubjectPerson, Role: access.RoleViewer, MaxGrade: access.GradeOpen,
		Scope:     access.Scope{Conditions: map[string][]string{"domain_scope_label": {"alpha"}}},
		GrantedBy: "root", GrantedAt: time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)}
}

func rowsByID(t *testing.T, r reply) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, x := range okJSON(t, r)["data"].([]any) {
		m := x.(map[string]any)
		out[m["resource_kind"].(string)+" "+m["resource_id"].(string)] = m
	}
	return out
}

func checkNames(row map[string]any) []string {
	var out []string
	for _, c := range row["checks"].([]any) {
		out = append(out, c.(map[string]any)["check"].(string))
	}
	return out
}

// [REQ-181] the health of a caller whose rows are cut keeps its states and loses the reasons made of records, and the number of what is hidden is not told.
func TestHealthOfACallerWhoseRowsAreCut(t *testing.T) {
	w, store := conditionedWorld(t)
	before := rowsByID(t, w.get("/v1/kgs/main/health"))
	if got := checkNames(before["dataset src_racks/ds_racks"]); len(got) != 1 || got[0] != "no_data" {
		t.Fatalf("a caller whose rows are not cut is told why: %v", got)
	}
	store.grants = append(store.grants, cutGrant())
	r := w.get("/v1/kgs/main/health")
	rows := rowsByID(t, r)
	ds := rows["dataset src_racks/ds_racks"]
	if ds == nil || ds["health_state"] != "degraded" || len(checkNames(ds)) != 0 {
		t.Errorf("the dataset of the cut rows keeps its state and loses its reason: %+v", ds)
	}
	rack := rows["object_type Rack"]
	if rack == nil || rack["health_state"] != "affected_upstream" {
		t.Fatalf("Rack: %+v", rack)
	}
	if c := rack["cause_refs"].([]any); len(c) != 1 || c[0].(map[string]any)["resource_id"] != "src_racks/ds_racks" || c[0].(map[string]any)["check"] != "" {
		t.Errorf("the cause names the dataset and not what is wrong with its records: %+v", c)
	}
	for id := range rows {
		if id == "object_type PhysicalServer" || id == "source src_servers" {
			t.Errorf("%s is shown to a caller that does not read it", id)
		}
	}
	meta := okJSON(t, r)["meta"].(map[string]any)
	if meta["some_hidden"] != true || meta["hidden_count"] != nil {
		t.Errorf("what is hidden is told as a number to a caller whose rows are cut: %+v", meta)
	}
	one := okJSON(t, w.post("/v1/kgs/main/queries:health", `{"resource_kind":"dataset","resource_id":"src_racks/ds_racks"}`))["data"].(map[string]any)["resource"].(map[string]any)
	if len(checkNames(one)) != 0 {
		t.Errorf("the question health: %+v", one)
	}
}

// [REQ-150] [REQ-180] the quality and the points of the metrics made over the cut rows are left out of a list and refused when named, with one code.
func TestQualityAndMetricsOfACallerWhoseRowsAreCut(t *testing.T) {
	w, store := conditionedWorld(t)
	store.grants = append(store.grants, cutGrant())
	list := okJSON(t, w.post("/v1/kgs/main/queries:quality", `{"metrics":["attribute_fill"]}`))
	if len(list["data"].(map[string]any)["series"].([]any)) != 0 || list["meta"].(map[string]any)["some_hidden"] != true {
		t.Errorf("the fill of the cut rows is given: %+v", list)
	}
	named := w.post("/v1/kgs/main/queries:quality", `{"metrics":["attribute_fill"],"resource_kind":"attribute","resource_id":"Rack.name"}`)
	if named.status != 403 || named.code(t) != "permission.not_in_scope" || named.json(t)["params"].(map[string]any)["reason"] != "row_scope_aggregate" {
		t.Errorf("a named resource: %d %s", named.status, named.body)
	}
	pts := okJSON(t, w.post("/v1/metrics:query", `{}`))["data"].([]any)
	var sawDuration bool
	for _, p := range pts {
		m := p.(map[string]any)
		if m["metric"] == "records_received" {
			t.Errorf("a count of the records is given: %+v", m)
		}
		sawDuration = sawDuration || m["metric"] == "run_duration_s"
	}
	if !sawDuration {
		t.Errorf("how a run went is not given: %+v", pts)
	}
	refused := w.post("/v1/metrics:query", `{"metrics":["records_received"],"resource_kind":"dataset","resource_id":"src_racks/ds_racks"}`)
	if refused.status != 403 || refused.code(t) != "permission.not_in_scope" {
		t.Errorf("the records of a dataset of cut rows: %d %s", refused.status, refused.body)
	}
	if obj := okJSON(t, w.get("/v1/objectives?kg=main"))["data"].([]any); len(obj) != 0 {
		t.Errorf("an objective over the fill of cut rows is given: %+v", obj)
	}
}
