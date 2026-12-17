package httpapi_test

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

// The contract sweeps of ADR-0253: they walk every operation of the contract and every route of the server, so that a route nobody thought of is held to the
// same rules as the rest. A new route adds no line here; it has to follow the rules.

// listRoutes are the answers that are lists but are not plain GET collections: each says its page in data[] and the rest in meta (ADR-0253 decision 1).
var listRoutes = []string{
	"POST /v1/kgs/{kg}/objects:search",
	"GET /v1/kgs/{kg}/objects/{object_id}/links",
	"POST /v1/kgs/{kg}/queries:reach",
	"POST /v1/kgs/{kg}/objects:batch-get",
	"GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}",
	"POST /v1/kgs/{kg}/queries:run",
	"POST /v1/kgs/{kg}/saved-queries/{query_id}:run",
	"POST /v1/kgs/{kg}/graph-store:query",
	"GET /v1/merge-queue",
	"GET /v1/kgs/{kg}/flapping-states",
	"GET /v1/sources/{source_id}/dataset-candidates",
	"GET /v1/kgs/{kg}/health",
}

// singleReads are the answers that carry a result_complete in their meta and are one resource and not a page.
var singleReads = []string{
	"GET /v1/kgs/{kg}/objects/{object_id}",
	"POST /v1/kgs/{kg}/value-checks",
}

// removedRoutes are the routes ADR-0253 decision 3 took away, with what a caller uses now.
var removedRoutes = map[string]string{
	"GET /v1/kgs/{kg}/objects":                  "POST /v1/kgs/{kg}/objects:search",
	"POST /v1/kgs/{kg}/queries:find":            "POST /v1/kgs/{kg}/objects:search",
	"POST /v1/kgs/{kg}/queries:get":             "GET /v1/kgs/{kg}/objects/{object_id}",
	"POST /v1/kgs/{kg}/queries:neighbors":       "GET /v1/kgs/{kg}/objects/{object_id}/links",
	"POST /v1/kgs/{kg}/queries:health":          "GET /v1/kgs/{kg}/health",
	"POST /v1/saved-queries/{query_id}:run":     "POST /v1/kgs/{kg}/saved-queries/{query_id}:run",
	"POST /v1/saved-queries/{query_id}:explain": "POST /v1/kgs/{kg}/saved-queries/{query_id}:explain",
}

var (
	treeOnce sync.Once
	treeDoc  map[string]any
)

// cachedTree is the contract as a tree, read once for all the sweeps (a read of the 2 MB document for every node is what makes a sweep slow).
func cachedTree() map[string]any {
	treeOnce.Do(func() { treeDoc = contractTree() })
	return treeDoc
}

func cachedOperation(op contract.Operation) map[string]any {
	paths, _ := cachedTree()["paths"].(map[string]any)
	item, _ := paths[op.Path].(map[string]any)
	node, _ := item[strings.ToLower(op.Method)].(map[string]any)
	return node
}

func okSchema(t *testing.T, op contract.Operation) (map[string]any, bool) {
	t.Helper()
	responses, _ := cachedOperation(op)["responses"].(map[string]any)
	for _, status := range []string{"200", "201", "202"} {
		raw, ok := responses[status].(map[string]any)
		if !ok {
			continue
		}
		raw = deref(t, raw)
		content, _ := raw["content"].(map[string]any)
		media, _ := content["application/json"].(map[string]any)
		schema, _ := media["schema"].(map[string]any)
		if schema != nil {
			return deref(t, schema), true
		}
	}
	return nil, false
}

// deref follows $ref to the node it names.
func deref(t *testing.T, node map[string]any) map[string]any {
	t.Helper()
	for i := 0; i < 12; i++ {
		ref, ok := node["$ref"].(string)
		if !ok {
			return node
		}
		cur := any(cachedTree())
		for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			m, _ := cur.(map[string]any)
			cur = m[part]
		}
		next, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("the reference %s does not resolve", ref)
		}
		node = next
	}
	t.Fatal("a reference chain is too deep")
	return nil
}

func prop(t *testing.T, node map[string]any, name string) map[string]any {
	t.Helper()
	props, _ := node["properties"].(map[string]any)
	child, _ := props[name].(map[string]any)
	if child == nil {
		return nil
	}
	return deref(t, child)
}

// [REQ-1860] [REQ-1861]
func TestEveryListAnswersDataArrayAndMeta(t *testing.T) {
	ops := map[string]contract.Operation{}
	for _, op := range derivedOperations(t) {
		ops[op.Method+" "+op.Path] = op
	}
	for _, key := range listRoutes {
		op, ok := ops[key]
		if !ok {
			t.Errorf("the list route %s is not in the contract", key)
			continue
		}
		schema, ok := okSchema(t, op)
		if !ok {
			t.Errorf("%s has no JSON answer", key)
			continue
		}
		data := prop(t, schema, "data")
		if data == nil || data["type"] != "array" {
			t.Errorf("%s: data is not an array in the contract: %v", key, data["type"])
		}
		meta := prop(t, schema, "meta")
		if meta == nil || prop(t, meta, "result_complete") == nil {
			t.Errorf("%s: the meta of a list has no result_complete", key)
		}
	}
	// no other answer that pages is an object with a list in it
	for key, op := range ops {
		if slices.Contains(listRoutes, key) || slices.Contains(singleReads, key) {
			continue
		}
		schema, ok := okSchema(t, op)
		if !ok {
			continue
		}
		meta := prop(t, schema, "meta")
		data := prop(t, schema, "data")
		if meta == nil || data == nil || prop(t, meta, "result_complete") == nil {
			continue
		}
		if data["type"] != "array" {
			t.Errorf("%s pages (its meta has result_complete) but its data is not an array; it is a list (add it to listRoutes) or one resource (singleReads)", key)
		}
	}
	// the answers of the sample world
	world := newSampleHarness(t, access.RoleViewer)
	for _, key := range listRoutes {
		op, ok := ops[key]
		if !ok {
			continue
		}
		smp, err := sampleOf(op)
		if err != nil {
			t.Errorf("%v", err)
			continue
		}
		r := world.send(smp, true)
		if r.status != http.StatusOK {
			continue
		}
		body := r.json(t)
		if _, ok := body["data"].([]any); !ok {
			t.Errorf("%s answers %T in data, want an array: %s", key, body["data"], r.body)
		}
		meta, _ := body["meta"].(map[string]any)
		rc, _ := meta["result_complete"].(map[string]any)
		for _, field := range []string{"returned", "truncated", "next_cursor", "has_more"} {
			if _, ok := rc[field]; !ok {
				t.Errorf("%s: meta.result_complete has no %s: %s", key, field, r.body)
			}
		}
	}
}

// [REQ-1862]
func TestEveryRouteDeclares429(t *testing.T) {
	for _, op := range derivedOperations(t) {
		responses, _ := cachedOperation(op)["responses"].(map[string]any)
		raw, ok := responses["429"].(map[string]any)
		if !ok {
			t.Errorf("%s %s declares no 429", op.Method, op.Path)
			continue
		}
		if raw["$ref"] != "#/components/responses/TooManyRequests" {
			t.Errorf("%s %s declares its own 429; it uses the common response TooManyRequests: %v", op.Method, op.Path, raw["$ref"])
		}
	}
}

// noStoreLists are the two lists that show values of a source as they were received: they are sent with Cache-Control: no-store, so a cache keeps no copy
// of them, and they have no ETag to ask again with (ADR-0256, decision 4). No other list is let off the tag.
var noStoreLists = map[string]bool{
	"/v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/raw-records": true,
	"/v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/field-masks": true,
}

// [REQ-1862]
func TestEveryListGetDeclaresItsETag(t *testing.T) {
	for _, op := range derivedOperations(t) {
		if op.Method != http.MethodGet {
			continue
		}
		schema, ok := okSchema(t, op)
		if !ok {
			continue
		}
		data := prop(t, schema, "data")
		if data == nil || data["type"] != "array" {
			continue
		}
		responses, _ := cachedOperation(op)["responses"].(map[string]any)
		ok200 := deref(t, responses["200"].(map[string]any))
		headers, _ := ok200["headers"].(map[string]any)
		if noStoreLists[op.Path] { // the raw records are never kept by a cache, so they have no tag to ask again with (ADR-0256)
			if _, has := headers["ETag"]; has {
				t.Errorf("GET %s is sent with no-store and declares an ETag", op.Path)
			}
			if _, has := responses["304"]; has {
				t.Errorf("GET %s is sent with no-store and declares a 304", op.Path)
			}
			if _, has := headers["Cache-Control"]; !has {
				t.Errorf("GET %s is sent with no-store and does not declare the Cache-Control header", op.Path)
			}
			continue
		}
		if _, has := headers["ETag"]; !has {
			t.Errorf("GET %s is a list and its 200 does not declare the ETag header", op.Path)
		}
		if _, has := responses["304"]; !has {
			t.Errorf("GET %s is a list and declares no 304", op.Path)
		}
	}
}

// [REQ-1863]
func TestRemovedRoutesAreGone(t *testing.T) {
	inContract := map[string]bool{}
	for _, op := range derivedOperations(t) {
		inContract[op.Method+" "+op.Path] = true
	}
	for old, now := range removedRoutes {
		if inContract[old] {
			t.Errorf("%s is still in the contract; use %s", old, now)
		}
		if !inContract[now] {
			t.Errorf("%s replaces %s and is not in the contract", now, old)
		}
	}
	for _, r := range httpapi.Routes() {
		if _, removed := removedRoutes[r.Method+" "+r.Path]; removed {
			t.Errorf("the server still serves %s %s", r.Method, r.Path)
		}
	}
	// what a client that still calls a removed route gets: it is not found, like any path the server does not have
	world := newSampleHarness(t, access.RoleViewer)
	for old := range removedRoutes {
		method, path, _ := strings.Cut(old, " ")
		path = pathParam.ReplaceAllStringFunc(path, func(token string) string { return pathSamples[strings.Trim(token, "{}")] })
		r := world.send(sample{method: method, target: path, body: "{}"}, true)
		if r.status != http.StatusNotFound && r.status != http.StatusMethodNotAllowed {
			t.Errorf("%s answers %d, want 404 or 405: %s", old, r.status, r.body)
		}
		// and it is told where the job went, so that a client of an earlier release finds the new route from the answer
		if fix, _ := r.json(t)["fix"].(string); !strings.Contains(fix, "/v1/kgs/{kg}/") {
			t.Errorf("%s: the fix does not name the new route: %s", old, r.body)
		}
	}
}
