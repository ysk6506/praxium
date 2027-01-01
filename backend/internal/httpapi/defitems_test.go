package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The tests of the routes of the definition items over a fake service that holds the definition store (REQ-496). The documents, the
// names and the values are made up. The service that holds a folder is tested in cmd/praxium (defitems_test.go).

// diFake is a service of the definition items in memory: it answers what it was given and keeps the last call.
type diFake struct {
	list    httpapi.ItemList
	detail  httpapi.ItemDetail
	verdict httpapi.ItemsVerdict
	planned httpapi.ItemsPlanned
	preview httpapi.PreviewResult
	graph   *lineage.Graph
	err     error

	gotPlan    httpapi.ItemsInput
	gotWho     httpapi.ItemsWho
	gotPreview httpapi.PreviewInput
}

func (f *diFake) Items(context.Context) (httpapi.ItemList, error) { return f.list, f.err }
func (f *diFake) Item(_ context.Context, id string) (httpapi.ItemDetail, error) {
	if f.err != nil {
		return httpapi.ItemDetail{}, f.err
	}
	if id != f.detail.ItemID {
		return httpapi.ItemDetail{}, &httpapi.ItemsMissing{Item: -1, ItemID: id}
	}
	return f.detail, nil
}
func (f *diFake) Check(context.Context, httpapi.ItemsInput) (httpapi.ItemsVerdict, error) {
	return f.verdict, f.err
}
func (f *diFake) Plan(_ context.Context, in httpapi.ItemsInput, who httpapi.ItemsWho) (httpapi.ItemsPlanned, error) {
	f.gotPlan, f.gotWho = in, who
	return f.planned, f.err
}
func (f *diFake) Lineage(context.Context) (*lineage.Graph, error) {
	if f.graph == nil {
		return lineage.Build(lineage.Input{}), f.err
	}
	return f.graph, f.err
}
func (f *diFake) Preview(_ context.Context, in httpapi.PreviewInput) (httpapi.PreviewResult, error) {
	f.gotPreview = in
	return f.preview, f.err
}

const diSet = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func diNewFake() *diFake {
	off := false
	src := httpapi.ItemInfo{ItemID: "item-0000000000000001", Kind: "source", Name: "src_inventory", Revision: 3, ContentHash: "aa", Disabled: &off}
	mp := httpapi.ItemInfo{ItemID: "item-0000000000000002", Kind: "mapping", Name: "map_inventory", Revision: 1, ContentHash: "bb"}
	return &diFake{
		list: httpapi.ItemList{SetNo: 13, SetHash: diSet, Items: []httpapi.ItemInfo{mp, src}},
		detail: httpapi.ItemDetail{ItemInfo: src, SetNo: 13, Body: json.RawMessage(`{"id":"src_inventory","adapter":"http"}`),
			History: []httpapi.ItemRevision{{Revision: 3, ContentHash: "aa", CreatedBy: "ada", Message: "add a dataset", CreatedAt: irStart, Current: true},
				{Revision: 2, ContentHash: "a0", CreatedBy: "ada", CreatedAt: irStart}}},
		planned: httpapi.ItemsPlanned{Changes: []definitions.Change{{Kind: "source", Name: "src_inventory", SchemaVersion: 1, Body: json.RawMessage(`{"id":"src_inventory"}`)}},
			Items: []httpapi.ItemVerdict{{Item: 0, Kind: "source", Name: "src_inventory", Status: "new", Change: "mapping"}}},
	}
}

func diServer(t *testing.T, svc httpapi.DefinitionItems, roles ...access.Role) *irEnv {
	t.Helper()
	return diServerWith(t, svc, false, roles...)
}

// diServerWith is diServer with the policy solo_approval and an in-memory store of the definitions, where the changes go in proposals.
func diServerWith(t *testing.T, svc httpapi.DefinitionItems, solo bool, roles ...access.Role) *irEnv {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	clock := kernel.NewManualClock(irStart)
	defs, err := definitions.New(definitions.Config{Store: definitions.NewMemoryStore(), Clock: clock, IDs: kernel.NewSequentialIDs()})
	if err != nil {
		t.Fatal(err)
	}
	changes := &httpapi.DefinitionChanges{Svc: defs, Assess: func(_ context.Context, entries []definitions.BranchEntry) (proposalcheck.Risk, error) {
		return proposalcheck.Risk{Grade: proposalcheck.R1, Need: proposalcheck.NeedOf(proposalcheck.R1)}, nil
	}}
	cfg := httpapi.Config{Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: roles}, Changes: httpapi.StaticChanges(changes), SoloApproval: solo,
		Clock: clock, IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test"}
	if svc != nil {
		cfg.DefinitionItems = svc
	}
	srv, err := httpapi.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}
}

// diAudits are the audit lines of the saves of definition items.
func (e *irEnv) diAudits() []map[string]any {
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["audit"] == true && m["event"] == "definitions_proposed" {
			out = append(out, m)
		}
	}
	return out
}

const diChange = `{"title":"add a dataset","items":[{"kind":"source","name":"src_inventory","body":{"id":"src_inventory"}}]}`

// [REQ-485] [REQ-438]
// The list gives the sources and the mappings by kind, name and the tag of the revision, filtered by kind in the grammar of the lists; one
// item gives its document, its revisions and the tag in a header; the adapters give what a source definition may name. Each answer fits the
// contract, and a mapping has no disabled.
func TestDefinitionItemsTheReadsAnswerWhatTheContractSays(t *testing.T) {
	e := diServer(t, diNewFake(), access.RoleViewer)

	r := e.get("/v1/definition-items")
	e.irFits("GET", "/v1/definition-items", r)
	rows := r.json(t)["data"].([]any)
	if r.status != 200 || len(rows) != 2 || rows[0].(map[string]any)["kind"] != "mapping" || rows[0].(map[string]any)["disabled"] != nil ||
		rows[1].(map[string]any)["etag"] != `"r3"` || rows[1].(map[string]any)["disabled"] != false {
		t.Fatalf("the list: %d %s", r.status, r.body)
	}
	if set := r.json(t)["meta"].(map[string]any)["definition_set"].(map[string]any); set["set_no"] != 13.0 || set["set_hash"] != diSet {
		t.Errorf("the set of the list: %v", set)
	}

	r = e.get("/v1/definition-items?filter[kind][equals]=source")
	e.irFits("GET", "/v1/definition-items", r)
	if rows = r.json(t)["data"].([]any); r.status != 200 || len(rows) != 1 || rows[0].(map[string]any)["name"] != "src_inventory" {
		t.Errorf("the list of sources: %d %s", r.status, r.body)
	}
	if r = e.get("/v1/definition-items?filter[kind][equals]=mapping&filter[name][equals]=x"); r.status != 400 {
		t.Errorf("a filter the list does not have: %d", r.status)
	}

	r = e.get("/v1/definition-items/item-0000000000000001")
	e.irFits("GET", "/v1/definition-items/{item_id}", r)
	data := irData(t, r)
	if r.status != 200 || r.header.Get("ETag") != `"r3"` || data["body"].(map[string]any)["id"] != "src_inventory" || len(data["history"].([]any)) != 2 || data["set_no"] != 13.0 {
		t.Fatalf("one item: %d %v %s", r.status, r.header, r.body)
	}
	if acts := r.json(t)["meta"].(map[string]any)["allowed_actions"].([]any); len(acts) != 2 || acts[0].(map[string]any)["allowed"] != false {
		t.Errorf("a viewer may not edit: %v", acts)
	}
	if r = e.get("/v1/definition-items/item-ffffffffffffffff"); r.status != 404 {
		t.Errorf("an item that is none: %d %s", r.status, r.body)
	}

	r = e.get("/v1/adapters")
	e.irFits("GET", "/v1/adapters", r)
	ids := []string{}
	for _, a := range r.json(t)["data"].([]any) {
		ids = append(ids, a.(map[string]any)["id"].(string))
	}
	if r.status != 200 || strings.Join(ids, ",") != "file,http,kafka,postgres" {
		t.Errorf("the adapters: %d %s", r.status, r.body)
	}
	if body := string(r.body); !strings.Contains(body, "token_request") || !strings.Contains(body, "link_header") {
		t.Errorf("the http adapter does not say its authentication and pagination: %s", body)
	}
}

// [REQ-485]
// A server without -source-ingestion answers the routes of the items with the code of the routes of the sources, and the adapters, which
// are the build's, answer anyway.
func TestDefinitionItemsAServerWithoutTheFeatureSaysSo(t *testing.T) {
	e := diServer(t, nil, access.RoleEditor)
	for _, target := range []string{"/v1/definition-items", "/v1/definition-items/item-0000000000000001"} {
		if r := e.get(target); r.status != 503 || r.json(t)["code"] != "server.feature_disabled" {
			t.Errorf("%s: %d %s", target, r.status, r.body)
		}
	}
	if r := e.irPost("/v1/proposals", diChange, "key-00000001"); r.status != 503 {
		t.Errorf("a proposal of sources: %d %s", r.status, r.body)
	}
	if r := e.get("/v1/adapters"); r.status != 200 {
		t.Errorf("the adapters: %d", r.status)
	}
}

// [REQ-1506] [REQ-445]
// A proposal of items asks the service with the body and what the role table lets the caller do, puts the changes in a proposal that waits in review (202,
// Location is the proposal) and writes one audit line that names kinds and names and the class of the change and no document. Without a key it is refused.
func TestDefinitionItemsAProposalWaitsInReviewAndIsAudited(t *testing.T) {
	fake := diNewFake()
	e := diServer(t, fake, access.RoleEditor)

	if r := e.irPost("/v1/proposals", diChange, ""); r.status != 400 || r.json(t)["code"] != "invalid_input.idempotency_key_required" {
		t.Errorf("a proposal without a key: %d %s", r.status, r.body)
	}
	r := e.irPost("/v1/proposals", diChange, "key-00000001")
	e.irFits("POST", "/v1/proposals", r)
	data := irData(t, r)
	item := data["items"].([]any)[0].(map[string]any)
	if r.status != 202 || data["state"] != "in_review" || item["status"] != "new" || !strings.HasPrefix(r.header.Get("Location"), "/v1/proposals/") || data["proposal_id"] == nil {
		t.Fatalf("a proposal: %d %s %v", r.status, r.body, r.header)
	}
	if fake.gotPlan.Message != "add a dataset" || len(fake.gotPlan.Items) != 1 || fake.gotPlan.Items[0].Kind != "source" || !strings.Contains(string(fake.gotPlan.Items[0].Body), "src_inventory") {
		t.Errorf("the service got %+v", fake.gotPlan)
	}
	if fake.gotWho.ID != "test-user" || fake.gotWho.AllowConnection {
		t.Errorf("an editor alone is no one who may change a connection: %+v", fake.gotWho)
	}
	lines := e.diAudits()
	if len(lines) != 1 || lines[0]["actor"] != "test-user" || lines[0]["state"] != "in_review" || lines[0]["connection_change"] != false || lines[0]["trace_id"] != r.header.Get("X-Trace-Id") {
		t.Fatalf("the audit lines: %v", lines)
	}
	if strings.Contains(e.logs.String(), "src_inventory\"}") || strings.Contains(e.logs.String(), `"adapter"`) {
		t.Errorf("the log holds a document: %s", e.logs.String())
	}

	// the same key and body give the first answer again and the service is asked once
	again := e.irPost("/v1/proposals", diChange, "key-00000001")
	if again.status != 202 || again.header.Get("Idempotent-Replayed") != "true" || len(e.diAudits()) != 1 {
		t.Errorf("a replay: %d %v", again.status, again.header)
	}
}

// [REQ-1508] [REQ-236]
// Where the server lets a person approve their own change (solo_approval) the proposal is approved and merged in the same call (201); an editor who does not hold
// the approval ability is left waiting. There is no other way to a change that skips the review.
func TestDefinitionItemsOnlyTheServerPolicyShortensTheWay(t *testing.T) {
	both := diServerWith(t, diNewFake(), true, access.RoleEditor, access.RoleApprover)
	r := both.irPost("/v1/proposals", diChange, "key-00000011")
	both.irFits("POST", "/v1/proposals", r)
	if data := irData(t, r); r.status != 201 || data["state"] != "merged" || data["set_no"] == nil {
		t.Errorf("solo approval: %d %s", r.status, r.body)
	}
	editor := diServerWith(t, diNewFake(), true, access.RoleEditor)
	if r := editor.irPost("/v1/proposals", diChange, "key-00000012"); r.status != 202 || irData(t, r)["state"] != "in_review" {
		t.Errorf("an editor without the approval ability: %d %s", r.status, r.body)
	}
	for _, path := range []string{"/v1/definition-items:apply", "/v1/definition-items:validate"} {
		if r := both.irPost(path, diChange, "key-00000013"); r.status != 404 && r.status != 405 {
			t.Errorf("%s still answers: %d", path, r.status)
		}
	}
}

// [REQ-439] [REQ-445]
// A caller who holds edit_definitions and run_sources is allowed to change a connection, which the service is told; the audit line marks a change of the
// connection. A viewer may not propose at all.
func TestDefinitionItemsTheConnectionNeedsBothAbilities(t *testing.T) {
	fake := diNewFake()
	fake.planned.Items = []httpapi.ItemVerdict{{Item: 0, Kind: "source", Name: "src_new", Status: "new", Change: "connection", Reasons: []string{"new_source"}}}
	both := diServer(t, fake, access.RoleEditor, access.RoleOperator)
	r := both.irPost("/v1/proposals", `{"items":[{"kind":"source","name":"src_new","body":{"id":"src_new"}}]}`, "key-00000002")
	both.irFits("POST", "/v1/proposals", r)
	if r.status != 202 || !fake.gotWho.AllowConnection {
		t.Fatalf("both abilities: %d %+v", r.status, fake.gotWho)
	}
	if lines := both.diAudits(); len(lines) != 1 || lines[0]["connection_change"] != true {
		t.Errorf("the audit line of a new source: %v", lines)
	}
	if got := irData(t, r)["items"].([]any)[0].(map[string]any); got["change"] != "connection" || got["reasons"].([]any)[0] != "new_source" {
		t.Errorf("the item: %v", got)
	}

	viewer := diServer(t, diNewFake(), access.RoleViewer)
	if r := viewer.irPost("/v1/proposals", diChange, "key-00000003"); r.status != 403 {
		t.Errorf("a viewer proposes: %d", r.status)
	}
}

// [REQ-1506] [REQ-440] [REQ-1855] [REQ-1864]
// What the service refuses is answered with the code of the contract and the item it is about: the problems of a document with their place in the body, the
// code and the params; a change of the connection by a caller without run_sources (403); an item that has a newer revision (412 with the tag it has); a name
// that is taken (409); an item that is none (404); a store another praxium holds (503).
func TestDefinitionItemsTheRefusalsNameTheItem(t *testing.T) {
	fake := diNewFake()
	e := diServer(t, fake, access.RoleEditor)

	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"invalid", &httpapi.ItemsInvalid{Problems: []httpapi.ItemProblem{{Item: 1, Document: "source", Pointer: "/items/1/body/connection/headers/Authorization",
			Code: "definition.secret.field_value", Params: map[string]any{"name": "authorization"}, Message: "a value is written in the definition"}}, Omitted: 2}, 422, "invalid_input.field"},
		{"need", &httpapi.ItemsNeedConnection{Item: 0, Reasons: []string{"new_source", "auth"}}, 403, "permission.role_missing"},
		{"stale", &httpapi.ItemsStale{Item: 0, ItemID: "item-0000000000000001", Current: `"r5"`}, 412, "conflict.version_mismatch"},
		{"taken", &httpapi.ItemsNameTaken{Item: 0, Kind: "source", Name: "src_inventory", ItemID: "item-0000000000000001"}, 409, "conflict.state_not_allowed"},
		{"missing", &httpapi.ItemsMissing{Item: 0, ItemID: "item-ffffffffffffffff"}, 404, "not_found.resource"},
		{"busy", &httpapi.ItemsBusy{Reason: "the definition store is in use"}, 503, "server.unavailable"},
		{"other", context.DeadlineExceeded, 503, "server.unavailable"},
	}
	for i, c := range cases {
		fake.err = c.err
		r := e.irPost("/v1/proposals", diChange, "key-0000000"+string(rune('a'+i)))
		e.irFits("POST", "/v1/proposals", r)
		body := r.json(t)
		if r.status != c.status || body["code"] != c.code {
			t.Errorf("%s: %d %s", c.name, r.status, r.body)
		}
	}

	fake.err = &httpapi.ItemsInvalid{Problems: []httpapi.ItemProblem{{Item: 1, Document: "source", Pointer: "/items/1/body/connection/headers/Authorization",
		Code: "definition.secret.field_value", Params: map[string]any{"name": "authorization"}, Message: "a value is written in the definition"}}}
	r := e.irPost("/v1/proposals", diChange, "key-00000099")
	errs := r.json(t)["errors"].([]any)
	first := errs[0].(map[string]any)
	params := first["params"].(map[string]any)
	if first["pointer"] != "/items/1/body/connection/headers/Authorization" || first["code"] != "definition.secret.field_value" || params["item"] != 1.0 ||
		params["document"] != "source" || params["name"] != "authorization" || params["message"] == "" {
		t.Errorf("the problem of a document: %v", first)
	}
	fake.err = &httpapi.ItemsStale{Item: 0, ItemID: "item-0000000000000001", Current: `"r5"`}
	r = e.irPost("/v1/proposals", diChange, "key-00000098")
	if r.header.Get("ETag") != `"r5"` || r.json(t)["params"].(map[string]any)["current_etag"] != `"r5"` || r.json(t)["params"].(map[string]any)["item"] != 0.0 {
		t.Errorf("the tag of a stale item: %v %s", r.header, r.body)
	}
	// REQ-1864: changed_fields is what the service found between the revision the caller read and the current one, and it is left out when the service cannot
	// tell: an empty list would say that nothing changed
	if _, told := r.json(t)["changed_fields"]; told {
		t.Errorf("a stale item whose earlier revision is unknown has no changed_fields: %s", r.body)
	}
	fake.err = &httpapi.ItemsStale{Item: 0, ItemID: "item-0000000000000001", Current: `"r5"`, Sent: `"r4"`, Changed: []string{"/connection/base_url", "/tags/0"}}
	r = e.irPost("/v1/proposals", diChange, "key-00000096")
	if got, _ := r.json(t)["changed_fields"].([]any); len(got) != 2 || got[0] != "/connection/base_url" || got[1] != "/tags/0" {
		t.Errorf("a stale item says the values that changed: %s", r.body)
	}
	fake.err = &httpapi.ItemsNeedConnection{Item: 2, Reasons: []string{"auth"}}
	r = e.irPost("/v1/proposals", diChange, "key-00000097")
	if p := r.json(t)["params"].(map[string]any); p["ability"] != "run_sources" || p["item"] != 2.0 || p["required"].([]any)[0] != "operator" {
		t.Errorf("the refusal of a connection change: %s", r.body)
	}
	// REQ-1855: the refusal says what the caller holds and what to do, as every refusal for who the caller is does
	p := r.json(t)["params"].(map[string]any)
	if held, _ := p["held_roles"].([]any); len(held) != 1 || held[0] != "editor" || !strings.Contains(p["message"].(string), "run_sources") || !strings.Contains(p["message"].(string), "auth") {
		t.Errorf("the refusal of a connection change does not say what the caller holds and what is asked: %s", r.body)
	}
	if len(e.diAudits()) != 0 {
		t.Errorf("a proposal that was refused is audited as one: %v", e.diAudits())
	}
}

// [REQ-1506] [REQ-446]
// A check changes nothing and is for the role that reads: a change that is wrong is a 200 that lists its problems, each item says whether it changes the
// connection and whether this caller may propose it. An empty change and a body with a field of no use are refused.
func TestDefinitionItemsACheckListsTheProblemsAndWhatTheCallerMay(t *testing.T) {
	fake := diNewFake()
	fake.verdict = httpapi.ItemsVerdict{
		Problems: []httpapi.ItemProblem{{Item: 0, Document: "source", Pointer: "/items/0/body/datasets/0/natural_key/0", Code: "source.dataset.key_unknown_column",
			Params: map[string]any{"candidates": []string{"asset_id"}}, Message: "the natural key names a column the dataset does not have"}},
		Items: []httpapi.ItemVerdict{{Item: 0, ItemID: "item-0000000000000001", Kind: "source", Name: "src_inventory", Status: "changed", Change: "connection", Reasons: []string{"auth"}}},
	}
	for _, c := range []struct {
		roles   []access.Role
		allowed bool
	}{{[]access.Role{access.RoleViewer}, false}, {[]access.Role{access.RoleEditor}, false}, {[]access.Role{access.RoleEditor, access.RoleOperator}, true}} {
		e := diServer(t, fake, c.roles...)
		r := e.send(sample{method: http.MethodPost, target: "/v1/proposals:validate", body: diChange}, true)
		e.irFits("POST", "/v1/proposals:validate", r)
		data := irData(t, r)
		item := data["items"].([]any)[0].(map[string]any)
		prob := data["problems"].([]any)[0].(map[string]any)
		if r.status != 200 || data["valid"] != false || item["allowed"] != c.allowed || item["change"] != "connection" || prob["pointer"] != "/items/0/body/datasets/0/natural_key/0" ||
			prob["params"].(map[string]any)["candidates"].([]any)[0] != "asset_id" || prob["params"].(map[string]any)["item"] != 0.0 {
			t.Errorf("%v: a check: %d %s", c.roles, r.status, r.body)
		}
	}
	e := diServer(t, fake, access.RoleViewer)
	if r := e.send(sample{method: http.MethodPost, target: "/v1/proposals:validate", body: `{"items":[]}`}, true); r.status != 422 {
		t.Errorf("a change without items: %d %s", r.status, r.body)
	}
	if r := e.send(sample{method: http.MethodPost, target: "/v1/proposals:validate", body: `{"items":[{"body":{},"extra":1}]}`}, true); r.status != 422 {
		t.Errorf("an item with a field of no use: %d %s", r.status, r.body)
	}
	if len(fake.gotPlan.Items) != 0 {
		t.Errorf("a check proposed: %+v", fake.gotPlan)
	}
}

// [REQ-446]
// A preview is asked with the mapping and the rows, and gives the counts of the sample, the ends of the links that may be outside it and what
// it cannot tell. A caller who may not inspect sources (a viewer) gets the counts of the problems by kind and not the keys and sentences; one
// who may gets them.
func TestDefinitionItemsAPreviewCutsValuesForACallerWhoMayNotInspect(t *testing.T) {
	fake := diNewFake()
	fake.preview = httpapi.PreviewResult{SourceID: "src_inventory", MappingID: "map_inventory", MaxRows: 200, Unchecked: []string{"natural_key_overlap_outside_sample", "merge_with_kg"},
		Datasets: []httpapi.PreviewDataset{{Dataset: "ds_servers", Rows: 2, Records: 2, Feeds: []httpapi.PreviewFeed{{Feed: "f_servers", ObjectType: "PhysicalServer", Keyed: 1, Distinct: 1, NoIdentity: 1}}}},
		Links:    []httpapi.PreviewLink{{Link: "l_rack", LinkType: "located_in", FromEnds: 2, ToEnds: 1, Matched: 1, OutsideMay: 1}},
		Problems: []httpapi.PreviewProblem{{Dataset: "ds_servers", Feed: "f_servers", Kind: "missing_identity", Field: "serial_number", Row: 2, Key: "a-2", Reason: "no serial number"}}}
	body := `{"mapping_id":"map_inventory","samples":{"ds_servers":[{"asset_id":"a-1"},{"asset_id":"a-2"}]}}`

	viewer := diServer(t, fake, access.RoleViewer)
	r := viewer.send(sample{method: http.MethodPost, target: "/v1/definition-items:preview", body: body}, true)
	viewer.irFits("POST", "/v1/definition-items:preview", r)
	data := irData(t, r)
	if r.status != 200 || data["values_shown"] != false || len(data["problems"].([]any)) != 0 || data["problem_counts"].(map[string]any)["missing_identity"] != 1.0 ||
		strings.Contains(string(r.body), "a-2") || strings.Contains(string(r.body), "no serial number") {
		t.Fatalf("a viewer's preview: %d %s", r.status, r.body)
	}
	if fake.gotPreview.MappingID != "map_inventory" || fake.gotPreview.MaxRows != 200 || len(fake.gotPreview.Samples["ds_servers"]) != 2 {
		t.Errorf("the service got %+v", fake.gotPreview)
	}
	if data["may_be_outside_sample"].(map[string]any)["link_ends"] != 1.0 || len(data["unchecked"].([]any)) != 2 || data["sample"].(map[string]any)["origin"] != "request" {
		t.Errorf("what a sample cannot tell: %s", r.body)
	}

	editor := diServer(t, fake, access.RoleEditor)
	r = editor.send(sample{method: http.MethodPost, target: "/v1/definition-items:preview", body: body}, true)
	editor.irFits("POST", "/v1/definition-items:preview", r)
	data = irData(t, r)
	if probs := data["problems"].([]any); data["values_shown"] != true || len(probs) != 1 || probs[0].(map[string]any)["key"] != "a-2" || probs[0].(map[string]any)["row"] != 2.0 {
		t.Errorf("an editor's preview: %s", r.body)
	}

	if r := viewer.send(sample{method: http.MethodPost, target: "/v1/definition-items:preview", body: `{"max_rows":5000,"samples":{"d":[]}}`}, true); r.status != 422 {
		t.Errorf("too many rows: %d %s", r.status, r.body)
	}
	if r := viewer.send(sample{method: http.MethodPost, target: "/v1/definition-items:preview", body: `{}`}, true); r.status != 422 {
		t.Errorf("no samples: %d %s", r.status, r.body)
	}
}
