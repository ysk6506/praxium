package httpapi_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// ADR-0217: what describes the KG as a whole (the change numbers of its head, the hash of its graph, how many objects its copy wrote) says how much changed out of
// the sight of a caller that is cut by type or by row, so only a caller that reads the KG whole is told it. Every name this file adds starts with kwf.

// kwfGraphs is the service of the graph stores that says one KG copied, with the numbers of its last copy.
type kwfGraphs struct{ *gsFake }

func (kwfGraphs) KGGraph(_ context.Context, kg graph.KG) (httpapi.KGGraph, error) {
	return httpapi.KGGraph{Bound: true, Store: "falkor-main", Graph: "praxium_" + kg.Name, Export: &httpapi.GraphExport{Via: "graph_store", Graph: "praxium_" + kg.Name, Tried: true,
		Loaded: true, OK: true, Nodes: 17, Relationships: 9, Removed: 2, Seq: 41, Generation: 1, At: gsAt, Stale: true}}, nil
}

func kwfWorld(t *testing.T, scope access.Scope) *kgWorld {
	t.Helper()
	at := time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)
	store := &grStore{clock: kernel.NewManualClock(at.Add(time.Hour))}
	store.grants = append(store.grants, access.Grant{ID: "g-1", SubjectID: "test-user", SubjectKind: access.SubjectPerson, Role: access.RoleViewer, MaxGrade: access.GradeOpen,
		Scope: scope, GrantedBy: "root", GrantedAt: at})
	return buildKGWorld(t, kgOptions{grants: store, scopeKeys: true, sealed: true, graphs: kwfGraphs{gsNew()}}, access.RoleViewer)
}

var (
	kwfWholeFields   = []string{"head_change_seq", "readable_through"}
	kwfExportFields  = []string{"nodes", "relationships", "removed", "change_seq"}
	kwfVersionFields = []string{"change_seq", "input_digest", "graph_hash"}
)

func kwfHas(m map[string]any, names []string, want bool) bool {
	for _, n := range names {
		if _, ok := m[n]; ok != want {
			return false
		}
	}
	return true
}

// [REQ-1230] [ADR-0217] A caller that reads the KG whole is told the change numbers of its head, what its copy wrote and the hash of each version; a caller cut by type
// or by row is told none of them, in the KG itself, in the list and in the versions, and the rest of each answer is as it was.
func TestAKGWhichACallerReadsInPartIsNotToldWhatChangedOutOfItsSight(t *testing.T) {
	cases := []struct {
		name  string
		scope access.Scope
		whole bool
	}{
		{"whole", access.Scope{}, true},
		{"by type", access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}, false},
		{"by row", access.Scope{Conditions: map[string][]string{"domain_scope_label": {"alpha"}}}, false},
	}
	for _, c := range cases {
		w := kwfWorld(t, c.scope)
		one := okJSON(t, w.get("/v1/kgs/main"))["data"].(map[string]any)
		if !kwfHas(one, kwfWholeFields, c.whole) || one["id"] == nil || one["generation"] == nil || one["definition_set"] == nil {
			t.Errorf("%s: the KG: %v", c.name, one)
		}
		ex, _ := one["graph_export"].(map[string]any)
		if ex == nil || !kwfHas(ex, kwfExportFields, c.whole) || ex["loaded"] != true || ex["ok"] != true || ex["stale"] != true || ex["running"] != false {
			t.Errorf("%s: the copy: %v", c.name, ex)
		}
		list := okJSON(t, w.get("/v1/kgs"))["data"].([]any)
		if len(list) != 1 || !kwfHas(list[0].(map[string]any), kwfWholeFields, c.whole) {
			t.Errorf("%s: the list: %v", c.name, list)
		}
		versions := okJSON(t, w.get("/v1/kgs/main/graph-versions"))["data"].([]any)
		if len(versions) != 1 {
			t.Fatalf("%s: the versions: %v", c.name, versions)
		}
		v := versions[0].(map[string]any)
		if !kwfHas(v, kwfVersionFields, c.whole) || v["kg_version_id"] == nil || v["no"] != 1.0 || v["seal_kind"] != "sync" || v["created_at"] == nil || v["generation"] == nil {
			t.Errorf("%s: the version: %v", c.name, v)
		}
		// a read that is held to a version, or to a change number, goes on as before: the version is named by its id, the change number is the one the answer of a read
		// says it is as of
		id := v["kg_version_id"].(string)
		if r := w.post("/v1/kgs/main/objects:search", `{"object_type":"Rack","limit":2,"kg_version_id":"`+id+`"}`); r.status != 200 || okJSON(t, r)["meta"].(map[string]any)["as_of"].(map[string]any)["sealed_version"] != id {
			t.Errorf("%s: a read at the version: %d %s", c.name, r.status, r.body)
		}
		asOf := okJSON(t, w.post("/v1/kgs/main/objects:search", `{"object_type":"Rack","limit":2}`))["meta"].(map[string]any)["as_of"].(map[string]any)["change_seq"].(float64)
		if r := w.post("/v1/kgs/main/objects:search", `{"object_type":"Rack","limit":2,"change_seq":`+itoa(int64(asOf))+`}`); r.status != 200 {
			t.Errorf("%s: a read at the change number: %d %s", c.name, r.status, r.body)
		}
	}
}

// [REQ-1230] [ADR-0217] The tag of a KG a caller cut in part reads does not move with a change it may not see: the answer holds no number of the head.
func TestTheTagOfAKGACallerReadsInPartHoldsNoNumberOfTheHead(t *testing.T) {
	w := kwfWorld(t, access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}})
	r := w.get("/v1/kgs/main")
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	for _, name := range append(kwfWholeFields, kwfVersionFields...) {
		if strings.Contains(string(r.body), `"`+name+`"`) {
			t.Errorf("%s is in the answer: %s", name, r.body)
		}
	}
}

// [REQ-1330] The known limit: the answers of reads, and both ends of a difference of versions, name the newest change number of the KG to a caller
// cut by type or by row too, and a read held to that number is answered.
func TestACallerWhoReadsInPartIsStillToldTheChangeNumberOfAnAnswer(t *testing.T) {
	for name, scope := range map[string]access.Scope{
		"by type": {Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}},
		"by row":  {Conditions: map[string][]string{"domain_scope_label": {"alpha"}}},
	} {
		w := kwfWorld(t, scope)
		seqOf := func(m map[string]any) float64 {
			n, ok := m["change_seq"].(float64)
			if !ok || n <= 0 {
				t.Fatalf("%s: no change number in %v", name, m)
			}
			return n
		}
		head := seqOf(okJSON(t, w.post("/v1/kgs/main/objects:search", `{"object_type":"Rack","limit":2}`))["meta"].(map[string]any)["as_of"].(map[string]any))
		if r := w.post("/v1/kgs/main/objects:search", `{"object_type":"Rack","limit":2,"change_seq":`+itoa(int64(head))+`}`); r.status != 200 {
			t.Errorf("%s: a read at the change number: %d %s", name, r.status, r.body)
		}
		id := okJSON(t, w.get("/v1/kgs/main/graph-versions"))["data"].([]any)[0].(map[string]any)["kg_version_id"].(string)
		meta := okJSON(t, w.get("/v1/kgs/main/graph-versions/"+id+"/diff/"+id))["meta"].(map[string]any)
		for _, end := range []string{"from", "to"} {
			if got := seqOf(meta[end].(map[string]any)); got != head {
				t.Errorf("%s: %s is at %v and the reads are at %v", name, end, got, head)
			}
		}
	}
}
