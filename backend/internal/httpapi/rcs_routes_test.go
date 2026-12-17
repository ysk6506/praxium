package httpapi_test

import (
	"net/http"
	"testing"
)

// One route for each job (ADR-0253 decision 3): what the removed routes did is done by the one route that is left.

// [REQ-1863] The one search of objects answers what the removed find answered: the rows are the data, the counts per type are in meta, and a page is
// continued by the cursor of its meta.
func TestRcsOneSearchOfObjectsDoesTheJobOfTheFindAndTheList(t *testing.T) {
	w := newKGHarness(t)
	summary := w.post("/v1/kgs/main/objects:search", `{"object_type":"Rack","shape":"summary"}`)
	meta, _ := summary.json(t)["meta"].(map[string]any)
	counts, _ := meta["counts_by_type"].([]any)
	if summary.status != http.StatusOK || len(counts) != 1 || counts[0].(map[string]any)["count"] != 4.0 {
		t.Fatalf("a summary: %d %s", summary.status, summary.body)
	}
	if rows, ok := summary.json(t)["data"].([]any); !ok || len(rows) != 0 {
		t.Errorf("a summary has no rows and its data is still an array: %s", summary.body)
	}
	items := w.post("/v1/kgs/main/objects:search", `{"object_type":"Rack","shape":"items","limit":2}`)
	if rows, _ := items.json(t)["data"].([]any); items.status != http.StatusOK || len(rows) != 2 {
		t.Fatalf("items: %d %s", items.status, items.body)
	}
	if rc := items.json(t)["meta"].(map[string]any)["result_complete"].(map[string]any); rc["next_cursor"] == nil || rc["has_more"] != true {
		t.Errorf("the page tells its cursor: %v", rc)
	}
}

// [REQ-1863] The links of an object are one route and the rows are the data; the object they start from and the counts per group are in meta.
func TestRcsTheLinksOfAnObjectAreOneRouteWithTheGroupsInMeta(t *testing.T) {
	w := newKGHarness(t)
	r := w.get("/v1/kgs/main/objects/" + sampleRackID + "/links?shape=items")
	body := r.json(t)
	meta, _ := body["meta"].(map[string]any)
	rows, _ := body["data"].([]any)
	obj, _ := meta["object"].(map[string]any)
	if r.status != http.StatusOK || len(rows) == 0 || obj["object_id"] != sampleRackID || len(meta["groups"].([]any)) == 0 {
		t.Fatalf("links: %d %s", r.status, r.body)
	}
}

// [REQ-1863] The health of a KG is read by GET health alone, filtered by the list's own filter; the question that did it is gone.
func TestRcsHealthIsReadByOneRoute(t *testing.T) {
	w := obsWorld(t)
	r := w.get("/v1/kgs/main/health?filter[health_state][in]=failing,affected_upstream")
	if r.status != http.StatusOK {
		t.Fatalf("health: %d %s", r.status, r.body)
	}
	for _, row := range r.json(t)["data"].([]any) {
		if state := row.(map[string]any)["health_state"]; state != "failing" && state != "affected_upstream" {
			t.Errorf("the filter let a %v through", state)
		}
	}
	if gone := w.post("/v1/kgs/main/queries:health", `{}`); gone.status != http.StatusNotFound && gone.status != http.StatusMethodNotAllowed {
		t.Errorf("the removed health question answered %d", gone.status)
	}
}

// [REQ-1863] A saved query is run and explained under the path of a KG only; the routes without a KG are gone.
func TestRcsASavedQueryRunsOnlyUnderTheKGPath(t *testing.T) {
	w := newKGHarness(t)
	for _, target := range []string{"/v1/saved-queries/anything:run", "/v1/saved-queries/anything:explain"} {
		if r := w.post(target, `{}`); r.status != http.StatusNotFound && r.status != http.StatusMethodNotAllowed {
			t.Errorf("%s answered %d", target, r.status)
		}
	}
}
