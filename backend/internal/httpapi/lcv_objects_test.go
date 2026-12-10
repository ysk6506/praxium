package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The sort and the fields of the list of objects and of links, and batch-get over REST (ADR-0223). Every helper starts with lcv.

// lcvItems is the items of the data of an answer of find or neighbors.
func lcvItems(t *testing.T, r reply) []map[string]any {
	t.Helper()
	data, _ := r.json(t)["data"].(map[string]any)
	var out []map[string]any
	for _, it := range data["items"].([]any) {
		out = append(out, it.(map[string]any))
	}
	return out
}

func lcvField(items []map[string]any, field string) []string {
	var out []string
	for _, it := range items {
		out = append(out, lcvText(it[field]))
	}
	return out
}

// [REQ-1304] [REQ-1300]
func TestLcvTheListOfObjectsIsSortedAndTheCursorKeepsTheOrder(t *testing.T) {
	w := newKGHarness(t)
	const base = "/v1/kgs/main/objects?filter[object_type][equals]=PhysicalServer&sort=-display_name"
	r := w.get(base + "&limit=100")
	whole := lcvField(lcvItems(t, r), "display_name")
	if r.status != 200 || len(whole) != 12 || whole[0] <= whole[11] {
		t.Fatalf("falling by name: %d %v", r.status, whole)
	}
	var paged []string
	target := base + "&limit=5"
	for pages := 0; ; pages++ {
		r = w.get(target)
		paged = append(paged, lcvField(lcvItems(t, r), "display_name")...)
		rc := r.json(t)["meta"].(map[string]any)["result_complete"].(map[string]any)
		cursor, _ := rc["next_cursor"].(string)
		if (cursor != "") != (rc["has_more"] == true) {
			t.Fatalf("has_more %v and the cursor %q", rc["has_more"], cursor)
		}
		if cursor == "" {
			break
		}
		target = base + "&limit=5&cursor=" + url.QueryEscape(cursor)
		if pages > 5 {
			t.Fatal("the pages do not end")
		}
	}
	if strings.Join(paged, ",") != strings.Join(whole, ",") {
		t.Errorf("by fives: %v\nwhole %v", paged, whole)
	}
	if r := w.get(base + "&sort=colour"); r.status != 400 || r.code(t) != "invalid_input.sort_field_unknown" {
		t.Errorf("a sort that is none: %d %s", r.status, r.body)
	}
	if r := w.get(base + "&cursor=" + url.QueryEscape("not a cursor")); r.status != 400 {
		t.Errorf("a cursor that is not one: %d", r.status)
	}
	// the same sort asked by POST gives the same order
	q := w.post("/v1/kgs/main/queries:find", `{"object_type":"PhysicalServer","sort":["-display_name"],"limit":100,"shape":"items"}`)
	if got := lcvField(lcvItems(t, q), "display_name"); strings.Join(got, ",") != strings.Join(whole, ",") {
		t.Errorf("by POST: %v", got)
	}
}

// [REQ-1305]
func TestLcvTheListOfObjectsGivesTheAttributesOfFieldsSoThatNoGetIsNeededForEachRow(t *testing.T) {
	w := newKGHarness(t)
	r := w.get("/v1/kgs/main/objects?filter[object_type][equals]=PhysicalServer&fields=model&limit=3")
	items := lcvItems(t, r)
	if r.status != 200 || len(items) != 3 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	for _, it := range items {
		attrs, _ := it["attributes"].([]any)
		if len(attrs) != 1 || attrs[0].(map[string]any)["name"] != "model" || attrs[0].(map[string]any)["value"] != "M1" || attrs[0].(map[string]any)["grade"] != "fact" {
			t.Errorf("the attributes of %v: %v", it["display_name"], it["attributes"])
		}
	}
	if r := w.get("/v1/kgs/main/objects?filter[object_type][equals]=PhysicalServer&fields=colour"); r.status != 400 || r.code(t) != "invalid_input.fields_unknown" {
		t.Errorf("a field that is none: %d %s", r.status, r.body)
	}
	// above the grade of the caller the value is masked, as get masks it
	low := buildKGWorld(t, kgOptions{restricted: true}, access.RoleViewer)
	masked := lcvItems(t, low.get("/v1/kgs/main/objects?filter[object_type][equals]=PhysicalServer&fields=model&limit=2"))
	if len(masked) != 2 {
		t.Fatalf("items %v", masked)
	}
	for _, it := range masked {
		attrs, _ := it["attributes"].([]any)
		if len(attrs) != 1 || attrs[0].(map[string]any)["masked"] != true || attrs[0].(map[string]any)["value"] != nil {
			t.Errorf("a value above the grade of the caller: %v", it["attributes"])
		}
	}
}

// [REQ-1304] [REQ-1305]
func TestLcvTheLinksOfAnObjectAreSortedAndSelected(t *testing.T) {
	w := newKGHarness(t)
	rack := sampleRackID
	r := w.get("/v1/kgs/main/objects/" + rack + "/links?sort=-peer_display_name")
	names := lcvField(lcvItems(t, r), "peer_display_name")
	if r.status != 200 || len(names) != 4 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] < names[i] {
			t.Errorf("falling by the peer: %v", names)
		}
	}
	picked := lcvItems(t, w.get("/v1/kgs/main/objects/"+rack+"/links?fields=peer_object_id,peer_display_name&sort=peer_display_name"))
	for _, it := range picked {
		if len(it) != 2 || it["peer_object_id"] == nil {
			t.Errorf("fields keep what they name: %v", it)
		}
	}
	for target, code := range map[string]string{
		"/v1/kgs/main/objects/" + rack + "/links?sort=colour":   "invalid_input.sort_field_unknown",
		"/v1/kgs/main/objects/" + rack + "/links?fields=colour": "invalid_input.fields_unknown",
	} {
		if r := w.get(target); r.status != 400 || r.code(t) != code {
			t.Errorf("%s: %d %s", target, r.status, r.body)
		}
	}
}

// lcvBatch asks batch-get and holds the answer to the contract.
func lcvBatch(w *kgWorld, body string) reply {
	w.t.Helper()
	r := w.post("/v1/kgs/main/objects:batch-get", body)
	if r.status == http.StatusOK {
		v := contractValidator(w.t)
		if err := v.ValidateResponse("POST", "/v1/kgs/{kg}/objects:batch-get", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
			w.t.Fatalf("batch-get: %v\n%s", err, r.body)
		}
	}
	return r
}

func lcvIDsJSON(ids ...string) string {
	out, _ := json.Marshal(map[string]any{"object_ids": ids, "include": []string{"attributes"}})
	return string(out)
}

// [REQ-1306]
func TestLcvBatchGetReadsManyObjectsInTheOrderOfTheIds(t *testing.T) {
	w := newKGHarness(t)
	a, b, rack := w.firstOf("PhysicalServer"), w.firstOf("Site"), w.firstOf("Rack")
	gone := "obj_00000000000000000000000000000000"
	r := lcvBatch(w, lcvIDsJSON(rack, gone, a, b, rack))
	data := r.json(t)["data"].(map[string]any)
	items := data["items"].([]any)
	if r.status != 200 || len(items) != 3 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	for i, id := range []string{rack, a, b} {
		if got := items[i].(map[string]any)["object"].(map[string]any)["object_id"]; got != id {
			t.Errorf("item %d is %v, want %s", i, got, id)
		}
	}
	if nf := data["not_found"].([]any); len(nf) != 1 || nf[0] != gone {
		t.Errorf("not_found: %v", nf)
	}
	// each object is the object of get
	g := w.get("/v1/kgs/main/objects/" + a + "?include=attributes")
	if want, got := g.json(t)["data"], items[1]; fmt.Sprint(want) != fmt.Sprint(got) {
		t.Errorf("an object of batch-get is not the object of get:\n%v\n%v", want, got)
	}
	if r := lcvBatch(w, lcvIDsJSON()); r.status != 422 && r.status != 400 {
		t.Errorf("no ids: %d %s", r.status, r.body)
	}
	for _, bad := range []string{`{"object_ids":["` + a + `"],"colour":1}`, `{"object_ids":[""]}`, `not json`} {
		if r := w.post("/v1/kgs/main/objects:batch-get", bad); r.status < 400 || r.status >= 500 {
			t.Errorf("%s: %d", bad, r.status)
		}
	}
}

// [REQ-1306] A batch of more than 100 ids is refused, and one of exactly 100 is read.
func TestLcvBatchGetTakesAtMostAHundredIds(t *testing.T) {
	w := newKGHarness(t)
	var ids []string
	for i := 0; i < 101; i++ {
		ids = append(ids, fmt.Sprintf("obj_%032d", i))
	}
	r := w.post("/v1/kgs/main/objects:batch-get", lcvIDsJSON(ids...))
	if r.status != 422 && r.status != 400 {
		t.Fatalf("101 ids: %d %s", r.status, r.body)
	}
	if r := lcvBatch(w, lcvIDsJSON(ids[:100]...)); r.status != 200 || len(r.json(t)["data"].(map[string]any)["not_found"].([]any)) != 100 {
		t.Errorf("100 ids: %d", r.status)
	}
}

// [REQ-1306] [REQ-1237] The objects of a batch count in the hour of the account as the objects of any other read do.
func TestLcvBatchGetCountsTheObjectsItReturnsInTheHourlyBudget(t *testing.T) {
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	limits := kgread.NewAccountLimits(kgread.LimitSettings{ObjectsPerHour: 5}, clock)
	w := buildKGWorld(t, kgOptions{limits: limits})
	var racks []string
	for _, it := range lcvItems(t, w.get("/v1/kgs/main/objects?filter[object_type][equals]=Rack&limit=4")) {
		racks = append(racks, it["object_id"].(string))
	}
	limits = kgread.NewAccountLimits(kgread.LimitSettings{ObjectsPerHour: 5}, clock)
	w = buildKGWorld(t, kgOptions{limits: limits})
	if r := w.post("/v1/kgs/main/objects:batch-get", lcvIDsJSON(racks[:3]...)); r.status != 200 {
		t.Fatalf("the first batch: %d %s", r.status, r.body)
	}
	if r := w.post("/v1/kgs/main/objects:batch-get", lcvIDsJSON(racks[:3]...)); r.status != 200 {
		t.Fatalf("the second batch (counted when made): %d %s", r.status, r.body)
	}
	r := w.post("/v1/kgs/main/objects:batch-get", lcvIDsJSON(racks[:1]...))
	if r.status != 429 || r.json(t)["code"] != "rate_limited.compute_budget" || r.header.Get("Retry-After") == "" {
		t.Errorf("over the budget: %d %s", r.status, r.body)
	}
	// ids that name nothing read nothing
	fresh := buildKGWorld(t, kgOptions{limits: kgread.NewAccountLimits(kgread.LimitSettings{ObjectsPerHour: 5}, clock)})
	for i := 0; i < 4; i++ {
		if r := fresh.post("/v1/kgs/main/objects:batch-get", lcvIDsJSON("obj_00000000000000000000000000000000")); r.status != 200 {
			t.Fatalf("a batch that finds nothing: %d %s", r.status, r.body)
		}
	}
}

// [REQ-1306] The roles that read may batch-get, the ingester may not, and what a grant hides is told from nothing else than what is not there.
func TestLcvBatchGetIsReadByTheRolesThatReadAndKeepsTheScopeOfTheCaller(t *testing.T) {
	ing := buildKGWorld(t, kgOptions{}, access.RoleIngester)
	if r := ing.post("/v1/kgs/main/objects:batch-get", lcvIDsJSON("obj_00000000000000000000000000000000")); r.status != http.StatusForbidden {
		t.Errorf("an ingester: %d %s", r.status, r.body)
	}
	anon := buildKGWorld(t, kgOptions{})
	if r := anon.send(sample{method: http.MethodPost, target: "/v1/kgs/main/objects:batch-get", body: lcvIDsJSON("x")}, false); r.status != http.StatusUnauthorized {
		t.Errorf("no token: %d", r.status)
	}
	all := buildKGWorld(t, kgOptions{})
	rack, server := all.firstOf("Rack"), all.firstOf("PhysicalServer")
	racksOnly := scopedWorld(t, access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}})
	r := racksOnly.post("/v1/kgs/main/objects:batch-get", lcvIDsJSON(rack, server))
	data := r.json(t)["data"].(map[string]any)
	if r.status != 200 || len(data["items"].([]any)) != 1 || len(data["not_found"].([]any)) != 1 || data["not_found"].([]any)[0] != server {
		t.Errorf("a caller of the racks only: %d %s", r.status, r.body)
	}
	missing := racksOnly.post("/v1/kgs/main/objects:batch-get", lcvIDsJSON("obj_00000000000000000000000000000000"))
	if got := missing.json(t)["data"].(map[string]any)["not_found"].([]any); len(got) != 1 {
		t.Errorf("an id of nothing: %s", missing.body)
	}
}
