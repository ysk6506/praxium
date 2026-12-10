package httpapi_test

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// ADR-0213: a KG that no grant of the caller reaches is not there for the caller, on every route that reads it.

func scopedWorld(t *testing.T, scope access.Scope, roles ...access.Role) *kgWorld {
	t.Helper()
	role := access.RoleViewer
	if len(roles) > 0 {
		role = roles[0]
	}
	at := time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)
	store := &grStore{clock: kernel.NewManualClock(at.Add(time.Hour))}
	store.grants = append(store.grants, access.Grant{ID: "g-1", SubjectID: "test-user", SubjectKind: access.SubjectPerson, Role: role, MaxGrade: access.GradeOpen,
		Scope: scope, GrantedBy: "root", GrantedAt: at})
	return buildKGWorld(t, kgOptions{grants: store}, role)
}

// [REQ-1230] The list of KGs leaves out a KG outside the grants and its detail, its objects, its versions, its schema and its flapping states answer 404,
// the same answer as for a KG that does not exist, not an empty answer that says the KG is there.
func TestAKGOutsideTheGrantsIsNotFoundOnEveryRoute(t *testing.T) {
	w := scopedWorld(t, access.Scope{KGs: []string{"other-kg"}})
	list := w.get("/v1/kgs")
	if list.status != 200 || len(list.json(t)["data"].([]any)) != 0 {
		t.Fatalf("the list keeps the KG: %d %s", list.status, list.body)
	}
	gone := w.get("/v1/kgs/nothing")
	for _, target := range []string{
		"/v1/kgs/main",
		"/v1/kgs/main/objects?filter[object_type][equals]=Rack&limit=2",
		"/v1/kgs/main/graph-versions",
		"/v1/kgs/main/schema",
	} {
		r := w.get(target)
		if r.status != 404 || r.json(t)["code"] != gone.json(t)["code"] {
			t.Errorf("%s: %d %s, want the answer of a KG that is not there (%d %s)", target, r.status, r.body, gone.status, gone.body)
		}
	}
	op := scopedWorld(t, access.Scope{KGs: []string{"other-kg"}}, access.RoleOperator)
	if r := op.get("/v1/kgs/main/flapping-states"); r.status != 404 {
		t.Errorf("flapping states: %d %s", r.status, r.body)
	}
	if r := w.post("/v1/kgs/main/queries:find", `{"object_type":"Rack","limit":2}`); r.status != 404 {
		t.Errorf("find: %d %s", r.status, r.body)
	}
}

// [REQ-1230] A grant of the KG, by its alias, its name or its id, reads it as before.
func TestAKGInsideTheGrantsIsReadAsBefore(t *testing.T) {
	for _, ref := range []string{"main", "main-kg"} {
		w := scopedWorld(t, access.Scope{KGs: []string{ref}})
		if r := w.get("/v1/kgs"); len(r.json(t)["data"].([]any)) != 1 {
			t.Errorf("%s: the list: %s", ref, r.body)
		}
		for _, target := range []string{"/v1/kgs/main", "/v1/kgs/main/objects?filter[object_type][equals]=Rack&limit=2", "/v1/kgs/main/graph-versions", "/v1/kgs/main/schema"} {
			if r := w.get(target); r.status != 200 {
				t.Errorf("%s by %s: %d %s", target, ref, r.status, r.body)
			}
		}
	}
}
