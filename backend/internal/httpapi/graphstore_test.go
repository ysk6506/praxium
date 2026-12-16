package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The tests of the routes of the graph stores and of the graph store of each KG (ADR-0173) over a fake service. The service itself, with
// PostgreSQL, the secret store and a FalkorDB, is tested in cmd/praxium. Every name they add starts with gs.

// gsFake is the service: the stores and the one binding of the KG main are kept in memory.
type gsFake struct {
	kgs      httpapi.KGSource
	stores   map[string]httpapi.GraphStoreInfo
	bound    *httpapi.KGGraphRef
	rebuilds int
}

func (f *gsFake) GraphStores(context.Context) ([]httpapi.GraphStoreInfo, error) {
	out := []httpapi.GraphStoreInfo{}
	for _, s := range f.stores {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *gsFake) GraphStore(_ context.Context, id string) (httpapi.GraphStoreInfo, error) {
	s, ok := f.stores[id]
	if !ok {
		return s, kernel.Errorf(kernel.CodeNotFound, "there is no graph store %q", id)
	}
	return s, nil
}

func (f *gsFake) CreateGraphStore(_ context.Context, in httpapi.GraphStoreInput) (httpapi.GraphStoreInfo, error) {
	if _, ok := f.stores[in.ID]; ok {
		return httpapi.GraphStoreInfo{}, kernel.Errorf(kernel.CodeConflict, "there is a graph store %q already", in.ID)
	}
	if in.ID == "no-secret" {
		return httpapi.GraphStoreInfo{}, kernel.Errorf(kernel.CodeInvalidValue, "there is no secret %q", in.PasswordSecret)
	}
	s := httpapi.GraphStoreInfo{ID: in.ID, Kind: "falkordb", Addr: in.Addr, User: in.User, TLS: in.TLS, HasCA: in.CAPEM != "", PasswordSecret: in.PasswordSecret, MaxSensitivity: in.MaxSensitivity, CreatedAt: gsAt, UpdatedAt: gsAt}
	if s.MaxSensitivity == "" {
		s.MaxSensitivity = "open"
	}
	f.stores[in.ID] = s
	return s, nil
}

func (f *gsFake) ChangeGraphStore(ctx context.Context, id string, in httpapi.GraphStoreChange) (httpapi.GraphStoreInfo, error) {
	s, err := f.GraphStore(ctx, id)
	if err != nil {
		return s, err
	}
	if in.Addr != nil {
		s.Addr = *in.Addr
	}
	if in.TLS != nil {
		s.TLS = *in.TLS
	}
	if in.PasswordSecret != nil {
		s.PasswordSecret = *in.PasswordSecret
	}
	moved := false
	if in.MaxSensitivity != nil {
		moved = *in.MaxSensitivity != s.MaxSensitivity
		s.MaxSensitivity = *in.MaxSensitivity
	}
	f.stores[id] = s
	s.ReloadRequired = moved
	return s, nil
}

func (f *gsFake) DeleteGraphStore(ctx context.Context, id string) error {
	if _, err := f.GraphStore(ctx, id); err != nil {
		return err
	}
	if f.bound != nil && f.bound.Store == id {
		return kernel.Errorf(kernel.CodeConflict, "the graph store %q is the store of a KG: take the KG off it first", id)
	}
	delete(f.stores, id)
	return nil
}

func (f *gsFake) TestGraphStore(ctx context.Context, id string) (httpapi.GraphStoreTest, error) {
	s, err := f.GraphStore(ctx, id)
	if err != nil {
		return httpapi.GraphStoreTest{}, err
	}
	if s.Addr == "down.example.test:6379" {
		return httpapi.GraphStoreTest{Code: "falkordb_unreachable", Message: "cannot reach FalkorDB at down.example.test:6379", CheckedAt: gsAt}, nil
	}
	return httpapi.GraphStoreTest{OK: true, CheckedAt: gsAt}, nil
}

func (f *gsFake) KGGraph(_ context.Context, kg graph.KG) (httpapi.KGGraph, error) {
	if f.bound == nil || kg.Name != "main-kg" {
		return httpapi.KGGraph{}, nil
	}
	return httpapi.KGGraph{Bound: true, Store: f.bound.Store, Graph: "praxium_main-kg", Export: &httpapi.GraphExport{Via: "graph_store", Graph: "praxium_main-kg", Tried: true,
		Loaded: true, OK: true, Nodes: 3, Relationships: 1, Seq: 41, Generation: 1, At: gsAt, Running: f.rebuilds > 0}}, nil
}

func (f *gsFake) BindKG(ctx context.Context, ref string, to *httpapi.KGGraphRef) (graph.KG, error) {
	kg, err := f.kgs.GetKG(ctx, ref)
	if err != nil {
		return kg, err
	}
	if to != nil {
		if _, ok := f.stores[to.Store]; !ok {
			return kg, kernel.Errorf(kernel.CodeInvalidValue, "there is no graph store %q: register it first", to.Store)
		}
	}
	f.bound = to
	return kg, nil
}

func (f *gsFake) RebuildKG(ctx context.Context, ref string) (graph.KG, error) {
	kg, err := f.kgs.GetKG(ctx, ref)
	if err != nil {
		return kg, err
	}
	if f.bound == nil {
		return kg, kernel.Errorf(kernel.CodeConflict, "the KG %s is copied nowhere", kg.Name)
	}
	f.rebuilds++
	return kg, nil
}

var gsAt = irStart

// gsServer is a server with one KG, main-kg (the alias main), over the service; a nil service is a server whose store keeps no graph store.
func gsServer(t *testing.T, svc *gsFake, roles ...access.Role) *irEnv {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	store := graph.NewScratchStore()
	clock := kernel.NewManualClock(gsAt)
	if _, err := graph.NewTestKG(context.Background(), store, fx.Reg, kernel.NewSequentialIDs(), clock, graph.KGSpec{Name: "main-kg", Role: graph.RoleProduction}); err != nil {
		t.Fatal(err)
	}
	engine, err := query.New(store, fx.Reg, clock)
	if err != nil {
		t.Fatal(err)
	}
	cfg := httpapi.Config{Registry: fx.Reg, Authenticator: fixedAuthenticator{token: testToken, roles: roles}, Clock: clock, IDs: kernel.NewSequentialIDs(),
		Version: "test", Queries: engine, KGs: store}
	if svc != nil {
		svc.kgs = store
		cfg.GraphStores = svc
	}
	logs := &bytes.Buffer{}
	cfg.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	srv, err := httpapi.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}
}

func gsNew() *gsFake { return &gsFake{stores: map[string]httpapi.GraphStoreInfo{}} }

// gsSend sends a request with a body and, when key is not empty, an Idempotency-Key.
func gsSend(e *irEnv, method, target, body, key string) reply {
	e.t.Helper()
	headers := []string{}
	if key != "" && (method == http.MethodPatch || method == http.MethodDelete) { // a change names the version it changes (If-Match), a make the key
		headers = append(headers, "If-Match", key)
	} else if method == http.MethodPost {
		headers = append(headers, "Idempotency-Key", key) // an empty key is an empty header: the call has none
	}
	return e.send(sample{method: method, target: target, body: body}, true, headers...)
}

const gsStoreBody = `{"id":"falkor-main","addr":"falkor.example.test:6379","user":"reader","tls":true,"password_secret":"sec_falkor"}`

// [REQ-467] [REQ-468] [REQ-469]
// Each route of the graph stores answers, for an operator, what the contract declares for it, with a body that fits its schema: a store is made
// (201 and its address), listed, read, changed, tested (a store that cannot be reached is a result), a KG is bound to it and says so, a rebuild
// is taken (202), and a store in use is not deleted until the KG is taken off it. No answer holds the password, only the name of its secret.
func TestGsEveryRouteAnswersWhatTheContractSays(t *testing.T) {
	e := gsServer(t, gsNew(), access.RoleOperator)
	r := gsSend(e, http.MethodPost, "/v1/graph-stores", gsStoreBody, "key-00000001")
	e.irFits("POST", "/v1/graph-stores", r)
	data := irData(t, r)
	if r.status != http.StatusCreated || r.header.Get("Location") != "/v1/graph-stores/falkor-main" || data["id"] != "falkor-main" || data["has_password"] != true ||
		data["password_secret"] != "sec_falkor" || data["kind"] != "falkordb" {
		t.Fatalf("a make: %d %v %s", r.status, r.header, r.body)
	}
	r = e.get("/v1/graph-stores")
	e.irFits("GET", "/v1/graph-stores", r)
	if items, _ := r.json(t)["data"].([]any); r.status != http.StatusOK || len(items) != 1 {
		t.Fatalf("the list: %d %s", r.status, r.body)
	}
	r = e.get("/v1/graph-stores/falkor-main")
	e.irFits("GET", "/v1/graph-stores/{store_id}", r)
	if r.status != http.StatusOK || irData(t, r)["addr"] != "falkor.example.test:6379" {
		t.Fatalf("a read: %d %s", r.status, r.body)
	}
	r = gsSend(e, http.MethodPatch, "/v1/graph-stores/falkor-main", `{"addr":"down.example.test:6379"}`, "*")
	e.irFits("PATCH", "/v1/graph-stores/{store_id}", r)
	if r.status != http.StatusOK || irData(t, r)["addr"] != "down.example.test:6379" || irData(t, r)["user"] != "reader" {
		t.Fatalf("a change keeps what it does not name: %d %s", r.status, r.body)
	}
	r = gsSend(e, http.MethodPost, "/v1/graph-stores/falkor-main:test", ``, "key-00000002")
	e.irFits("POST", "/v1/graph-stores/{store_id}:test", r)
	if d := irData(t, r); r.status != http.StatusOK || d["ok"] != false || d["code"] != "falkordb_unreachable" {
		t.Fatalf("a store that cannot be reached is a result: %d %s", r.status, r.body)
	}

	r = gsSend(e, http.MethodPatch, "/v1/kgs/main", `{"graph_store":{"id":"falkor-main","graph":""}}`, "*")
	e.irFits("PATCH", "/v1/kgs/{kg}", r)
	d := irData(t, r)
	if gs, _ := d["graph_store"].(map[string]any); r.status != http.StatusOK || gs["id"] != "falkor-main" || gs["graph"] != "praxium_main-kg" {
		t.Fatalf("a bind: %d %s", r.status, r.body)
	}
	r = e.get("/v1/kgs/main")
	e.irFits("GET", "/v1/kgs/{kg}", r)
	if ex, _ := irData(t, r)["graph_export"].(map[string]any); ex["via"] != "graph_store" || ex["ok"] != true || ex["running"] != false || ex["change_seq"] != 41.0 {
		t.Fatalf("the KG says how the copy went: %s", r.body)
	}
	r = gsSend(e, http.MethodPost, "/v1/kgs/main/graph-store:rebuild", ``, "key-00000003")
	e.irFits("POST", "/v1/kgs/{kg}/graph-store:rebuild", r)
	if ex, _ := irData(t, r)["graph_export"].(map[string]any); r.status != http.StatusAccepted || ex["running"] != true || r.header.Get("Location") == "" {
		t.Fatalf("a rebuild is taken: %d %v %s", r.status, r.header, r.body)
	}

	r = gsSend(e, http.MethodDelete, "/v1/graph-stores/falkor-main", ``, "*")
	e.irFits("DELETE", "/v1/graph-stores/{store_id}", r)
	if r.status != http.StatusConflict || r.code(t) != "conflict.state_not_allowed" {
		t.Fatalf("a store of a KG is not deleted: %d %s", r.status, r.body)
	}
	if r = gsSend(e, http.MethodPatch, "/v1/kgs/main", `{"graph_store":null}`, "*"); r.status != http.StatusOK || irData(t, r)["graph_store"] != nil || irData(t, r)["graph_export"] != nil {
		t.Fatalf("a KG taken off its store: %d %s", r.status, r.body)
	}
	r = gsSend(e, http.MethodDelete, "/v1/graph-stores/falkor-main", ``, "*")
	e.irFits("DELETE", "/v1/graph-stores/{store_id}", r)
	if d := irData(t, r); r.status != http.StatusOK || d["deleted"] != true {
		t.Fatalf("a delete: %d %s", r.status, r.body)
	}
	if r = e.get("/v1/graph-stores/falkor-main"); r.status != http.StatusNotFound {
		t.Fatalf("a store that is gone: %d %s", r.status, r.body)
	}
	var events []string
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["audit"] == true {
			events = append(events, m["event"].(string))
		}
	}
	want := []string{"graph_store_created", "graph_store_changed", "kg_graph_store_changed", "kg_graph_store_rebuild_asked", "kg_graph_store_changed", "graph_store_deleted"}
	if !slices.Equal(events, want) {
		t.Errorf("each change writes one audit line, and a refused one none: %v, want %v", events, want)
	}
}

// [REQ-467]
// A request cannot carry a password, and what the routes refuse is told as a wrong field: an id or an address of the wrong form, a field that
// is not known (password among them), a make without the Idempotency-Key; and the words of the service's refusals reach the caller.
func TestGsAWrongRequestIsRefusedAndNoPasswordIsTaken(t *testing.T) {
	e := gsServer(t, gsNew(), access.RoleOperator)
	for _, c := range []struct{ name, body, code string }{
		{"password", `{"id":"a","addr":"falkor.example.test:6379","password":"hunter2-hunter2"}`, "invalid_input.field"},
		{"no id", `{"addr":"falkor.example.test:6379"}`, "invalid_input.field"},
		{"bad id", `{"id":"Falkor Main","addr":"falkor.example.test:6379"}`, "invalid_input.field"},
		{"no addr", `{"id":"a"}`, "invalid_input.field"},
		{"url as addr", `{"id":"a","addr":"redis://falkor.example.test:6379"}`, "invalid_input.field"},
		{"no port", `{"id":"a","addr":"falkor.example.test"}`, "invalid_input.field"},
		{"bad secret", `{"id":"a","addr":"falkor.example.test:6379","password_secret":"a b"}`, "invalid_input.field"},
		{"the service refuses", `{"id":"no-secret","addr":"falkor.example.test:6379","password_secret":"sec_gone"}`, "invalid_input.field"},
	} {
		r := gsSend(e, http.MethodPost, "/v1/graph-stores", c.body, "key-"+strings.ReplaceAll(c.name, " ", "-")+"-1")
		if r.status != http.StatusBadRequest && r.status != http.StatusUnprocessableEntity || r.code(t) != c.code {
			t.Errorf("%s: %d %s", c.name, r.status, r.body)
		}
		if strings.Contains(string(r.body), "hunter2") || strings.Contains(e.logs.String(), "hunter2") {
			t.Errorf("%s: the password is in an answer or a log: %s", c.name, r.body)
		}
	}
	if r := gsSend(e, http.MethodPost, "/v1/graph-stores", gsStoreBody, ""); r.code(t) != "invalid_input.idempotency_key_required" {
		t.Errorf("a make needs the key: %d %s", r.status, r.body)
	}
	if r := gsSend(e, http.MethodPost, "/v1/graph-stores", gsStoreBody, "key-00000010"); r.status != http.StatusCreated {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if r := gsSend(e, http.MethodPost, "/v1/graph-stores", gsStoreBody, "key-00000011"); r.status != http.StatusConflict || r.code(t) != "conflict.state_not_allowed" {
		t.Errorf("a store of that id is there: %d %s", r.status, r.body)
	}
	if r := gsSend(e, http.MethodPost, "/v1/graph-stores", gsStoreBody, "key-00000010"); r.header.Get("Idempotent-Replayed") != "true" || r.status != http.StatusCreated {
		t.Errorf("the same key and body replay the answer: %d %v", r.status, r.header)
	}
	if r := gsSend(e, http.MethodPatch, "/v1/graph-stores/falkor-main", `{"addr":"nowhere"}`, "*"); r.code(t) != "invalid_input.field" {
		t.Errorf("a change with a wrong address: %d %s", r.status, r.body)
	}
	if r := gsSend(e, http.MethodPatch, "/v1/graph-stores/none", `{"tls":true}`, "*"); r.status != http.StatusNotFound {
		t.Errorf("a store that is not there: %d %s", r.status, r.body)
	}
	if r := gsSend(e, http.MethodPost, "/v1/graph-stores/none:test", ``, "key-00000012"); r.status != http.StatusNotFound {
		t.Errorf("a test of a store that is not there: %d %s", r.status, r.body)
	}
}

// [REQ-468] [REQ-469]
// A KG is bound by a body that says graph_store (an object or null); a body without it, with a field that is not known or with an id of the
// wrong form is refused; a KG that is not there is not found; a store that is not registered is a wrong field; a rebuild of a KG that is
// copied nowhere is a conflict.
func TestGsAWrongChangeOfAKGIsRefused(t *testing.T) {
	f := gsNew()
	e := gsServer(t, f, access.RoleAdmin)
	for _, body := range []string{`{}`, `{"graph_store":"falkor-main"}`, `{"graph_store":{"id":"Bad Id"}}`, `{"graph_store":{"id":"a","host":"x"}}`, `{"name":"x"}`} {
		if r := gsSend(e, http.MethodPatch, "/v1/kgs/main", body, "*"); r.code(t) != "invalid_input.field" {
			t.Errorf("%s: %d %s", body, r.status, r.body)
		}
	}
	if r := gsSend(e, http.MethodPatch, "/v1/kgs/other", `{"graph_store":null}`, "*"); r.status != http.StatusNotFound {
		t.Errorf("a KG that is not there: %d %s", r.status, r.body)
	}
	if r := gsSend(e, http.MethodPatch, "/v1/kgs/main", `{"graph_store":{"id":"nothing"}}`, "*"); r.code(t) != "invalid_input.field" || !strings.Contains(string(r.body), "register it first") {
		t.Errorf("a store that is not registered: %d %s", r.status, r.body)
	}
	if r := gsSend(e, http.MethodPost, "/v1/kgs/main/graph-store:rebuild", ``, "key-00000020"); r.status != http.StatusConflict || r.code(t) != "conflict.state_not_allowed" {
		t.Errorf("a rebuild of a KG that is copied nowhere: %d %s", r.status, r.body)
	}
	if r := e.get("/v1/kgs/main"); irData(t, r)["graph_store"] != nil || irData(t, r)["graph_export"] != nil {
		t.Errorf("a KG that is copied nowhere says null and null: %s", r.body)
	}
}

// [REQ-467] [REQ-468]
// Only administrators and operators may see or change the graph stores and the graph store of a KG; a viewer reads the KG, with where it is
// copied, and may not change it. A server whose store keeps no graph store says so for every route, and still answers the read of a KG.
func TestGsOnlyAdministratorsAndOperatorsMayChangeWhereKGsAreCopied(t *testing.T) {
	for _, role := range []access.Role{access.RoleAdmin, access.RoleOperator} {
		e := gsServer(t, gsNew(), role)
		if r := gsSend(e, http.MethodPost, "/v1/graph-stores", gsStoreBody, "key-00000030"); r.status != http.StatusCreated {
			t.Errorf("%s: %d %s", role, r.status, r.body)
		}
	}
	for _, role := range []access.Role{access.RoleViewer, access.RoleEditor, access.RoleIngester} {
		e := gsServer(t, gsNew(), role)
		for _, c := range []struct{ method, target, body string }{
			{http.MethodGet, "/v1/graph-stores", ""}, {http.MethodPost, "/v1/graph-stores", gsStoreBody},
			{http.MethodPatch, "/v1/kgs/main", `{"graph_store":null}`}, {http.MethodPost, "/v1/kgs/main/graph-store:rebuild", ``},
		} {
			if r := gsSend(e, c.method, c.target, c.body, "key-00000031"); r.status != http.StatusForbidden {
				t.Errorf("%s %s %s: %d", role, c.method, c.target, r.status)
			}
		}
	}
	viewer := gsServer(t, gsNew(), access.RoleViewer)
	if r := viewer.get("/v1/kgs/main"); r.status != http.StatusOK {
		t.Errorf("a viewer reads a KG: %d %s", r.status, r.body)
	}
	none := gsServer(t, nil, access.RoleAdmin)
	for _, c := range []struct{ method, target, body string }{
		{http.MethodGet, "/v1/graph-stores", ""}, {http.MethodPost, "/v1/graph-stores", gsStoreBody}, {http.MethodGet, "/v1/graph-stores/a", ""},
		{http.MethodPatch, "/v1/kgs/main", `{"graph_store":null}`}, {http.MethodPost, "/v1/kgs/main/graph-store:rebuild", ``},
	} {
		if r := gsSend(none, c.method, c.target, c.body, "key-00000032"); r.status != http.StatusServiceUnavailable || r.code(t) != "server.feature_disabled" {
			t.Errorf("without a service %s %s: %d %s", c.method, c.target, r.status, r.body)
		}
	}
	r := none.get("/v1/kgs/main")
	none.irFits("GET", "/v1/kgs/{kg}", r)
	if d := irData(t, r); r.status != http.StatusOK || d["graph_store"] != nil || d["graph_export"] != nil {
		t.Errorf("a KG of a server without graph stores: %d %s", r.status, r.body)
	}
}

// [REQ-467] [REQ-468]
// A change names the version it changes (rest-api.md 3-6): without If-Match it is 428, with a tag that is not the current one it is 412 that
// says the current tag, and the tag a read gave is the one that goes through (and after it the old tag is stale). "*" goes through as well.
func TestGsAChangeNeedsTheVersionItChanges(t *testing.T) {
	e := gsServer(t, gsNew(), access.RoleOperator)
	if r := gsSend(e, http.MethodPost, "/v1/graph-stores", gsStoreBody, "key-00000020"); r.status != http.StatusCreated || r.header.Get("ETag") == "" {
		t.Fatalf("a make gives the tag: %d %v %s", r.status, r.header, r.body)
	}
	read := e.get("/v1/graph-stores/falkor-main")
	tag := read.header.Get("ETag")
	if tag == "" {
		t.Fatalf("a read gives the tag: %v", read.header)
	}
	change := `{"addr":"other.example.test:6379"}`
	if r := gsSend(e, http.MethodPatch, "/v1/graph-stores/falkor-main", change, ""); r.status != http.StatusPreconditionRequired || r.code(t) != "invalid_input.precondition_required" {
		t.Errorf("a change without If-Match: %d %s", r.status, r.body)
	}
	if r := gsSend(e, http.MethodDelete, "/v1/graph-stores/falkor-main", ``, ""); r.status != http.StatusPreconditionRequired {
		t.Errorf("a delete without If-Match: %d %s", r.status, r.body)
	}
	if r := gsSend(e, http.MethodPatch, "/v1/graph-stores/falkor-main", change, `"stale"`); r.status != http.StatusPreconditionFailed || r.code(t) != "conflict.version_mismatch" ||
		r.header.Get("ETag") != tag || r.json(t)["params"].(map[string]any)["current_etag"] != tag {
		t.Errorf("a change of another version: %d %v %s", r.status, r.header, r.body)
	}
	r := gsSend(e, http.MethodPatch, "/v1/graph-stores/falkor-main", change, tag)
	if r.status != http.StatusOK || irData(t, r)["addr"] != "other.example.test:6379" || r.header.Get("ETag") == "" || r.header.Get("ETag") == tag {
		t.Fatalf("a change of the version read: %d %v %s", r.status, r.header, r.body)
	}
	if r := gsSend(e, http.MethodPatch, "/v1/graph-stores/falkor-main", `{"addr":"again.example.test:6379"}`, tag); r.status != http.StatusPreconditionFailed {
		t.Errorf("the tag of before the change is stale: %d %s", r.status, r.body)
	}
	if r := gsSend(e, http.MethodDelete, "/v1/graph-stores/falkor-main", ``, r.header.Get("ETag")); r.status != http.StatusOK {
		t.Errorf("a delete of the version read: %d %s", r.status, r.body)
	}

	if r := gsSend(e, http.MethodPatch, "/v1/kgs/main", `{"graph_store":null}`, ""); r.status != http.StatusPreconditionRequired {
		t.Errorf("a bind without If-Match: %d %s", r.status, r.body)
	}
	if r := gsSend(e, http.MethodPatch, "/v1/kgs/main", `{"graph_store":null}`, `"stale"`); r.status != http.StatusPreconditionFailed {
		t.Errorf("a bind of another version: %d %s", r.status, r.body)
	}
	kgTag := e.get("/v1/kgs/main").header.Get("ETag")
	if r := gsSend(e, http.MethodPatch, "/v1/kgs/main", `{"graph_store":null}`, kgTag); r.status != http.StatusOK {
		t.Errorf("a bind of the version read: %d %s", r.status, r.body)
	}
}

// [REQ-1180]
// A graph store says the highest sensitivity it takes (open when none is given), a make with a level outside the three is refused, a change that
// moves the level answers reload_required (a change that does not says nothing of it, and the tag of the store does not hold it), and a read
// never has it.
func TestGsAStoreSaysTheHighestSensitivityItTakesAndAMoveOfItNeedsAReload(t *testing.T) {
	e := gsServer(t, gsNew(), access.RoleOperator)
	r := gsSend(e, http.MethodPost, "/v1/graph-stores", gsStoreBody, "key-00000030")
	if irData(t, r)["max_sensitivity"] != "open" || r.status != http.StatusCreated {
		t.Fatalf("a make without a level is open: %d %s", r.status, r.body)
	}
	bad := `{"id":"falkor-bad","addr":"falkor.example.test:6379","password_secret":"sec_falkor","max_sensitivity":"secret"}`
	if r := gsSend(e, http.MethodPost, "/v1/graph-stores", bad, "key-00000031"); r.status != http.StatusUnprocessableEntity {
		t.Errorf("a level that is not one of the three: %d %s", r.status, r.body)
	}
	tag := e.get("/v1/graph-stores/falkor-main").header.Get("ETag")
	if r := gsSend(e, http.MethodPatch, "/v1/graph-stores/falkor-main", `{"max_sensitivity":"secret"}`, tag); r.status != http.StatusUnprocessableEntity {
		t.Errorf("a change to a level that is not one of the three: %d %s", r.status, r.body)
	}
	r = gsSend(e, http.MethodPatch, "/v1/graph-stores/falkor-main", `{"max_sensitivity":"restricted"}`, tag)
	d := irData(t, r)
	if r.status != http.StatusOK || d["max_sensitivity"] != "restricted" || d["reload_required"] != true {
		t.Fatalf("a move of the level needs a reload: %d %s", r.status, r.body)
	}
	tag2 := r.header.Get("ETag")
	if read := e.get("/v1/graph-stores/falkor-main"); irData(t, read)["max_sensitivity"] != "restricted" || irData(t, read)["reload_required"] != nil || read.header.Get("ETag") != tag2 {
		t.Errorf("a read has the level and no reload flag: %s", read.body)
	}
	r = gsSend(e, http.MethodPatch, "/v1/graph-stores/falkor-main", `{"max_sensitivity":"restricted","addr":"other.example.test:6379"}`, tag2)
	if d := irData(t, r); r.status != http.StatusOK || d["reload_required"] != nil {
		t.Errorf("the same level needs no reload: %d %s", r.status, r.body)
	}
}
