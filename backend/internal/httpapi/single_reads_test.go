package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// [REQ-1509]
// A branch read with include=before says beside each item what it held where the branch began, null for an item the branch adds; without it there is no such field.
func TestABranchReadWithBeforeSaysWhatEachItemHeld(t *testing.T) {
	e := dfcNew(t, false, nil)
	kept := mergeNote(t, e, "", "kept", `{"a":1}`)
	branch, _, _, _ := e.open("ed1", "edit-and-add", `[{"item_id":"`+kept+`","schema_version":1,"body":{"a":2}},{"kind":"note","name":"fresh","schema_version":1,"body":{"n":1}}]`)
	items := func(query string) map[string]map[string]any {
		st, out := e.call("viewer", "GET", "/v1/branches/"+branch+query, "/v1/branches/{branch_id}", "")
		if st != 200 {
			t.Fatalf("%s: %d %v", query, st, out)
		}
		byName := map[string]map[string]any{}
		for _, it := range dfcData(out)["items"].([]any) {
			m := it.(map[string]any)
			byName[dfcStr(m, "name")] = m
		}
		return byName
	}
	with := items("?include=before")
	if was, ok := with["kept"]["before"].(map[string]any); !ok || was["a"] != 1.0 {
		t.Errorf("the item that was there: %v", with["kept"])
	}
	if was, ok := with["fresh"]["before"]; !ok || was != nil {
		t.Errorf("the item the branch adds: %v", with["fresh"])
	}
	for name, it := range items("") {
		if _, ok := it["before"]; ok {
			t.Errorf("%s says before unasked: %v", name, it)
		}
	}
}

// taggedRead reads a resource, and again with the tag it was given: the second answer is 304 with no body.
func taggedRead(t *testing.T, handler http.Handler, token, target string) {
	t.Helper()
	read := func(tag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	first := read("")
	tag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || tag == "" {
		t.Errorf("%s: %d, ETag %q: %s", target, first.Code, tag, first.Body.String())
		return
	}
	if again := read(tag); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
		t.Errorf("%s with its tag: %d %s", target, again.Code, again.Body.String())
	}
}

// [REQ-1524]
// The reads of one branch, proposal, source and sync run give an ETag, and a request that holds it is answered 304.
func TestTheReadOfOneBranchProposalSourceAndRunHasATag(t *testing.T) {
	d := dfcNew(t, false, nil)
	branch, proposal, _, _ := d.open("ed1", "tagged", dfcPut("note", "one"))
	taggedRead(t, d.handler, "viewer", "/v1/branches/"+branch)
	taggedRead(t, d.handler, "viewer", "/v1/proposals/"+proposal)

	fake := irNewFake()
	fake.sources = irSources()
	fake.irPut(irRun(7, "src_inventory", "succeeded"))
	e := irServer(t, fake, access.RoleOperator)
	taggedRead(t, e.handler, testToken, "/v1/sources/src_inventory")
	taggedRead(t, e.handler, testToken, "/v1/sync-runs/R-000007")
}
