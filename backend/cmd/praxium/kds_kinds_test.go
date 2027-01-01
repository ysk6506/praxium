package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/devauth"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The definitions of the kinds that are not a source or a mapping are written, checked and read through the routes with the real checks and a real data folder
// (ADR-0222). The names are made up (example.test, no real data).

type kdsServer struct {
	t       *testing.T
	handler http.Handler
	n       int
}

func kdsNew(t *testing.T) *kdsServer {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	authn, err := devauth.New(devauth.Config{Mode: devauth.ModeDevelopment, Token: fakeToken,
		Roles: []access.Role{access.RoleViewer, access.RoleEditor, access.RoleApprover, access.RoleModelSteward}})
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	d := deps{clock: clock, ids: kernel.NewSequentialIDs()}
	dir := filepath.Join(t.TempDir(), "defs")
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: authn, Clock: clock, IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.DiscardHandler), Version: "test",
		Changes: changesDesk{dir: dir, d: d, records: &recordsHolder{}}, DefinitionKinds: kindsDesk{dir: dir, d: d}, SoloApproval: true})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	kdsSeed(t, dir, d)
	return &kdsServer{t: t, handler: srv.Handler()}
}

// kdsSeed merges a source and a mapping that make the feed f_a, as test setup: an objective and a rule have to be about what the set has (ADR-0219).
func kdsSeed(t *testing.T, dir string, d deps) {
	t.Helper()
	desk := &itemsDesk{dir: dir, d: d}
	st, unlock, err := desk.lockedState()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	changes := []definitions.Change{
		{Kind: ingest.ItemKindSource, Name: "src_a", SchemaVersion: ingest.ItemSchemaVersion, Body: []byte(impSource("src_a", "ds_a"))},
		{Kind: ingest.ItemKindMapping, Name: "src_a", SchemaVersion: ingest.ItemSchemaVersion, Body: []byte(impMapping("src_a", impFeed("f_a", "ds_a")))},
	}
	if _, err := proposeOnce(context.Background(), st, d.clock, oneShot{command: "test kinds", origin: definitions.OriginChange, actor: definitions.Actor{ID: "ada"},
		message: "a feed", changes: changes, check: setCheck{st: st}}); err != nil {
		t.Fatal(err)
	}
}

func (s *kdsServer) call(method, target, body string, headers ...string) (int, map[string]any, http.Header) {
	s.t.Helper()
	s.n++
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	if method == http.MethodPost || method == http.MethodPut {
		req.Header.Set("Content-Type", "application/json")
	}
	if method == http.MethodPost {
		req.Header.Set("Idempotency-Key", "kds-key-"+strings.Repeat("0", 8)+time.Duration(s.n).String())
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Header()
}

func kdsData(m map[string]any) map[string]any { d, _ := m["data"].(map[string]any); return d }

const (
	kdsObjective = `{"id":"kds-fresh","target":{"kind":"feed","id":"f_a"},"kind":"freshness","threshold":{"within":"36h"},"period":"28d","allowed_miss":0.05,"severity":"warning"}`
	kdsRule      = `{"id":"kds-failing","kind":"run_failed","severity":"critical","route":"default","match":{"resource_kind":"source","resource_id":"src_a"}}`
	kdsEdge      = `{"id":"kds-rack-of","title":"Rack of a server","description":"A server is mounted in a rack.","sql":"SELECT s.id AS src, r.id AS dst FROM machine s JOIN rack r ON r.id = s.rack_id"}`
	kdsOverlay   = `{"type":"PhysicalServer","properties":[{"name":"org.management_department","value_type":"string","display_names":{"ko":"관리 부서"}}]}`
)

// [REQ-1272] A check of a document of each kind says what is wrong at the pointer of the field, with a code and the values of its sentence, and stores nothing.
func TestKdsEveryKindChecksADocumentAtItsFields(t *testing.T) {
	s := kdsNew(t)
	for _, c := range []struct{ route, doc, pointer, code string }{
		{"/v1/objectives:validate", strings.Replace(kdsObjective, `"warning"`, `"loud"`, 1), "/severity", "objective.severity.value"},
		{"/v1/objectives:validate", strings.Replace(kdsObjective, `"within":"36h"`, `"min":0.5`, 1), "/threshold", "objective.threshold.within"},
		{"/v1/alert-rules:validate", strings.Replace(kdsRule, `"critical"`, `"dire"`, 1), "/severity", "alert_rule.severity.value"},
		{"/v1/alert-rules:validate", strings.Replace(kdsRule, `"resource_kind":"source"`, `"resource_kind":"planet"`, 1), "/match/resource_kind", "alert_rule.match.resource_kind.value"},
		{"/v1/edge-definitions:validate", strings.Replace(kdsEdge, `SELECT s.id AS src, r.id AS dst FROM machine s JOIN rack r ON r.id = s.rack_id`, `DELETE FROM machine`, 1), "/sql", "edge_definition."},
		{"/v1/type-overlays:validate", strings.Replace(kdsOverlay, `PhysicalServer`, `NoSuchType`, 1), "", "type_overlay."},
	} {
		st, out, _ := s.call("POST", c.route, c.doc)
		d := kdsData(out)
		ps, _ := d["problems"].([]any)
		if st != 200 || d["valid"] != false || len(ps) == 0 {
			t.Errorf("%s: %d %v", c.route, st, out)
			continue
		}
		found := false
		for _, p := range ps {
			p := p.(map[string]any)
			if strings.HasPrefix(p["code"].(string), c.code) && (c.pointer == "" || p["pointer"] == c.pointer) && p["params"] != nil && p["message"] != "" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: no problem at %q with the code %q: %v", c.route, c.pointer, c.code, ps)
		}
	}
	for _, c := range []struct{ route, doc string }{{"/v1/objectives:validate", kdsObjective}, {"/v1/alert-rules:validate", kdsRule}, {"/v1/edge-definitions:validate", kdsEdge}, {"/v1/type-overlays:validate", kdsOverlay}} {
		if st, out, _ := s.call("POST", c.route, c.doc); kdsData(out)["valid"] != true {
			t.Errorf("%s: a right document is refused: %d %v", c.route, st, out)
		}
	}
	if st, out, _ := s.call("GET", "/v1/objectives/kds-fresh", ""); st != 404 {
		t.Errorf("a check stores nothing: %d %v", st, out)
	}
}

// [REQ-1273] [REQ-1275] [REQ-1864] An objective, a rule and an edge definition are written by a proposal that is merged where the caller may approve it; the read gives the tag, a replace needs it
// and the history says what each revision changed.
func TestKdsWritesAndReadsTheObjectiveRuleAndEdge(t *testing.T) {
	s := kdsNew(t)
	for _, c := range []struct{ coll, id, doc, prefix string }{
		{"/v1/objectives", "kds-fresh", kdsObjective, "ob."}, {"/v1/alert-rules", "kds-failing", kdsRule, "al."}, {"/v1/edge-definitions", "kds-rack-of", kdsEdge, "ed."},
	} {
		st, out, h := s.call("POST", c.coll, c.doc)
		d := kdsData(out)
		if st != 201 || d["state"] != "merged" || d["risk_grade"] == nil || h.Get("ETag") != `"r1"` || h.Get("Location") != c.coll+"/"+c.id {
			t.Fatalf("%s: a save: %d %v %v", c.coll, st, out, h)
		}
		if st, out, _ = s.call("POST", c.coll, c.doc); st != 409 {
			t.Errorf("%s: an item that is there is not added twice: %d %v", c.coll, st, out)
		}
		if c.coll != "/v1/edge-definitions" { // the edge definitions have a read of their own, with the state in each KG
			if st, out, h = s.call("GET", c.coll+"/"+c.id, ""); st != 200 || h.Get("ETag") != `"r1"` || kdsData(out)["item_id"] != c.prefix+c.id {
				t.Errorf("%s: the read: %d %v", c.coll, st, out)
			}
		}
		if st, out, _ = s.call("PUT", c.coll+"/"+c.id, c.doc); st != 428 {
			t.Errorf("%s: a replace needs If-Match: %d %v", c.coll, st, out)
		}
		if st, out, _ = s.call("PUT", c.coll+"/"+c.id, c.doc, "If-Match", `"r1"`); st != 200 || kdsData(out)["state"] != "unchanged" {
			t.Errorf("%s: the same document makes no proposal: %d %v", c.coll, st, out)
		}
	}
	changed := strings.Replace(kdsObjective, `"36h"`, `"24h"`, 1)
	if st, out, h := s.call("PUT", "/v1/objectives/kds-fresh", changed, "If-Match", `"r1"`); st != 200 || h.Get("ETag") != `"r2"` || kdsData(out)["state"] != "merged" {
		t.Fatalf("a replace: %d %v", st, out)
	}
	// REQ-1864: the server keeps the revision the caller read, so a 412 says which values differ between it and the current one
	if st, out, _ := s.call("PUT", "/v1/objectives/kds-fresh", kdsObjective, "If-Match", `"r1"`); st != 412 {
		t.Errorf("a stale tag: %d %v", st, out)
	} else if got, _ := out["changed_fields"].([]any); len(got) != 1 || got[0] != "/threshold/within" || out["current_etag"] != `"r2"` {
		t.Errorf("a stale tag says what changed since the revision it read: %v", out)
	}
	if st, out, _ := s.call("PUT", "/v1/objectives/kds-fresh", strings.Replace(changed, `"id":"kds-fresh"`, `"id":"another"`, 1), "If-Match", `"r2"`); st != 422 {
		t.Errorf("the id of the document is the one of the path: %d %v", st, out)
	} else if errs, _ := out["errors"].([]any); len(errs) != 1 || errs[0].(map[string]any)["pointer"] != "/id" {
		t.Errorf("the problem is at /id: %v", out)
	}
	st, out, _ := s.call("GET", "/v1/definition-items/ob.kds-fresh/diff?from=1&to=2", "")
	cs, _ := kdsData(out)["changes"].([]any)
	if st != 200 || len(cs) != 1 || cs[0].(map[string]any)["pointer"] != "/threshold/within" || cs[0].(map[string]any)["after"] != "24h" {
		t.Errorf("the diff: %d %v", st, out)
	}
	if st, out, _ = s.call("DELETE", "/v1/objectives/kds-fresh", "", "If-Match", `"r2"`); st != 200 || kdsData(out)["state"] != "merged" {
		t.Errorf("a removal: %d %v", st, out)
	}
	if st, out, _ = s.call("GET", "/v1/definition-items/ob.kds-fresh/revisions", ""); st != 200 || len(out["data"].([]any)) != 2 {
		t.Errorf("a removed item keeps its history: %d %v", st, out)
	}
}

// [REQ-1272] A change that the check of the merged set refuses is answered with the problems of the set at the pointer of the field with a code and values: an objective about a
// feed that no mapping of the set makes is refused at /target/id, and a rule about a source the set does not have at /match/resource_id.
func TestKdsTheCheckOfTheSetAnswersWithTheFieldAndTheCode(t *testing.T) {
	s := kdsNew(t)
	st, out, _ := s.call("POST", "/v1/objectives", strings.Replace(kdsObjective, `"id":"f_a"`, `"id":"f_none"`, 1))
	problems := blockedProblems(out)
	if st != 409 || len(problems) != 1 || problems[0]["code"] != "objective.target.unknown" || problems[0]["pointer"] != "/target/id" || problems[0]["item_id"] != "ob.kds-fresh" {
		t.Fatalf("an objective about a feed the set does not have: %d %v", st, out)
	}
	if params, _ := problems[0]["params"].(map[string]any); params["kind"] != "feed" || params["id"] != "f_none" {
		t.Errorf("the values of the problem: %v", problems[0])
	}
	st, out, _ = s.call("POST", "/v1/alert-rules", strings.Replace(kdsRule, `"resource_id":"src_a"`, `"resource_id":"src_none"`, 1))
	if problems = blockedProblems(out); st != 409 || len(problems) != 1 || problems[0]["code"] != "alert_rule.match.resource_id.unknown" || problems[0]["pointer"] != "/match/resource_id" {
		t.Fatalf("a rule about a source the set does not have: %d %v", st, out)
	}
	if st, out, _ = s.call("GET", "/v1/objectives/kds-fresh", ""); st != 404 {
		t.Errorf("nothing was stored: %d %v", st, out)
	}
}

func blockedProblems(out map[string]any) []map[string]any {
	params, _ := out["params"].(map[string]any)
	var list []map[string]any
	raw, _ := params["problems"].([]any)
	for _, p := range raw {
		list = append(list, p.(map[string]any))
	}
	return list
}

// [REQ-1274] An overlay is written the way a person writes it: the server gives the ids and the numbers, reads it back in the stored form, keeps the number of a property
// that was stored, and a removal of the properties goes the same way.
func TestKdsAnOverlayIsWrittenAsAPersonWritesIt(t *testing.T) {
	s := kdsNew(t)
	st, out, h := s.call("POST", "/v1/type-overlays", kdsOverlay)
	d := kdsData(out)
	item, _ := d["item"].(map[string]any)
	if st != 201 || d["state"] != "merged" || d["risk_grade"] == nil || h.Get("ETag") != `"r1"` || item["item_id"] != "ov.ot.physical_server" {
		t.Fatalf("a save: %d %v", st, out)
	}
	props := item["document"].(map[string]any)["properties"].([]any)
	if len(props) != 1 || props[0].(map[string]any)["attr_no"] != float64(model.OrgNumberBase) || props[0].(map[string]any)["id"] == "" {
		t.Fatalf("the server gives the id and the number: %v", props)
	}
	if st, out, _ = s.call("GET", "/v1/type-overlays", ""); st != 200 || len(out["data"].([]any)) != 1 {
		t.Errorf("the list: %d %v", st, out)
	}
	if st, out, _ = s.call("PUT", "/v1/type-overlays/ot.physical_server", kdsOverlay, "If-Match", `"r1"`); st != 200 || kdsData(out)["state"] != "unchanged" {
		t.Errorf("the same overlay makes no proposal: %d %v", st, out)
	}
	two := `{"type":"PhysicalServer","properties":[{"name":"org.management_department","value_type":"string","display_names":{"ko":"관리 부서"}},{"name":"org.cost_center","value_type":"string"}]}`
	st, out, h = s.call("PUT", "/v1/type-overlays/ot.physical_server", two, "If-Match", `"r1"`)
	item, _ = kdsData(out)["item"].(map[string]any)
	if st != 200 || h.Get("ETag") != `"r2"` || item == nil {
		t.Fatalf("a replace: %d %v", st, out)
	}
	props = item["document"].(map[string]any)["properties"].([]any)
	numbers := map[string]float64{}
	for _, p := range props {
		numbers[p.(map[string]any)["name"].(string)] = p.(map[string]any)["attr_no"].(float64)
	}
	if len(props) != 2 || numbers["org.management_department"] != float64(model.OrgNumberBase) || numbers["org.cost_center"] != float64(model.OrgNumberBase+1) {
		t.Errorf("the number of a stored property stays and a new one gets the next: %v", numbers)
	}
	if st, out, _ = s.call("PUT", "/v1/type-overlays/ot.site", strings.Replace(two, "PhysicalServer", "Site", 1), "If-Match", `"r1"`); st != 404 {
		t.Errorf("an overlay that is not there is not replaced: %d %v", st, out)
	}
	if st, out, _ = s.call("PUT", "/v1/type-overlays/ot.site", two, "If-Match", `"r1"`); st != 422 {
		t.Errorf("a document of another target than the path: %d %v", st, out)
	} else if errs, _ := out["errors"].([]any); len(errs) != 1 || errs[0].(map[string]any)["code"] != "type_overlay.id.name_mismatch" {
		t.Errorf("the problem: %v", out)
	}
	// the removal of properties is graded as every change of the model is (R3: two approvals, one of them the admin's), so it waits in review
	if st, out, _ = s.call("DELETE", "/v1/type-overlays/ot.physical_server", "", "If-Match", `"r2"`); st != 202 || kdsData(out)["state"] != "in_review" || kdsData(out)["risk_grade"] != "R3" {
		t.Errorf("a removal: %d %v", st, out)
	}
	if st, _, _ = s.call("GET", "/v1/type-overlays/ot.physical_server", ""); st != 200 {
		t.Errorf("the overlay stays until the proposal is merged: %d", st)
	}
}

// [REQ-1271] The catalogs are made of the lists the checks use: the operations of a refinement with the fields each reads, the kinds of definition with their schemas.
func TestKdsCatalogsAreServedFromTheChecks(t *testing.T) {
	s := kdsNew(t)
	st, out, _ := s.call("GET", "/v1/catalog/refinement-ops?limit=100", "")
	var filter map[string]any
	for _, it := range out["data"].([]any) {
		if it.(map[string]any)["id"] == "filter" {
			filter = it.(map[string]any)
		}
	}
	if st != 200 || filter == nil || len(filter["fields"].([]any)) == 0 || filter["fields"].([]any)[0].(map[string]any)["name"] == "" {
		t.Fatalf("the operations of a refinement: %d %v", st, out)
	}
	st, out, _ = s.call("GET", "/v1/catalog/definition-kinds", "")
	kinds := map[string]map[string]any{}
	for _, it := range out["data"].([]any) {
		kinds[it.(map[string]any)["id"].(string)] = it.(map[string]any)["attributes"].(map[string]any)
	}
	if st != 200 || len(kinds) != 8 || kinds["objective"]["schema"] != "ObjectiveBody" || kinds["type_overlay"]["read_schema"] != "TypeOverlayBody" || kinds["objective"]["collection"] != "/v1/objectives" {
		t.Fatalf("the kinds of definition: %d %v", st, kinds)
	}
	if st, out, _ = s.call("GET", "/v1/catalog/definition-error-codes?limit=500", ""); st != 200 || len(out["data"].([]any)) < 50 {
		t.Fatalf("the codes of the problems of a document: %d", st)
	}
	_, idx, _ := s.call("GET", "/v1/catalog?limit=100", "")
	names := map[string]bool{}
	for _, r := range idx["data"].([]any) {
		names[r.(map[string]any)["name"].(string)] = true
	}
	for _, c := range (kindsDesk{}).Catalogs() {
		if !names[c.Name] {
			t.Errorf("the index does not list the catalog %s", c.Name)
		}
		if st, _, _ := s.call("GET", "/v1/catalog/"+c.Name+"?limit=500", ""); st != 200 {
			t.Errorf("the catalog %s: %d", c.Name, st)
		}
	}
}
