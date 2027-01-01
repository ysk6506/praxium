package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The tests of the routes of the check and the introspection of a source, and of the secrets, over fakes of their services (REQ-475,
// REQ-483, REQ-491, REQ-495, REQ-497). The services over a real folder are tested in cmd/praxium (sourceops_test.go). Every name, token and
// address is made up.

const soSecret = "so-fake-token-5e2b"

type soFake struct {
	check  httpapi.SourceCheck
	intro  httpapi.SourceIntrospection
	err    error
	gotIn  httpapi.SourceOpInput
	called int
}

func (f *soFake) Check(_ context.Context, in httpapi.SourceOpInput) (httpapi.SourceCheck, error) {
	f.gotIn, f.called = in, f.called+1
	return f.check, f.err
}
func (f *soFake) Introspect(_ context.Context, in httpapi.SourceOpInput) (httpapi.SourceIntrospection, error) {
	f.gotIn, f.called = in, f.called+1
	return f.intro, f.err
}

func soNewFake() *soFake {
	target := httpapi.SourceTarget{SourceID: "src_inventory", Adapter: "http", Host: "inventory.example.test", Port: 443, Stored: true}
	return &soFake{
		check: httpapi.SourceCheck{Target: target, Datasets: []httpapi.DatasetCheck{{Dataset: "ds_servers", Result: ingestsvc.CheckResult{Kind: ingestsvc.CheckOK, Message: "the first page was read: 2 rows", Rows: 2,
			Steps: []ingestsvc.CheckStep{{Name: "secret", Kind: ingestsvc.CheckOK, Message: "opened"}}, Notes: []ingestsvc.CheckNote{{Code: ingestsvc.NoteWriteAccess, Message: "the account may change 2 tables"}}}}}},
		intro: httpapi.SourceIntrospection{Target: target, Datasets: []httpapi.DatasetSample{{Dataset: "ds_servers", Capabilities: []string{"full_read"}, Kind: ingestsvc.CheckOK,
			Columns: []string{"asset_id", "serial_number"}, Rows: []map[string]string{{"asset_id": "a-1", "serial_number": "s-1"}, {"asset_id": "a-2", "serial_number": "s-2"}}}},
			Tables: []httpapi.DatabaseTable{{Schema: "public", Name: "servers", PrimaryKey: []string{"asset_id"}, Columns: []httpapi.DatabaseColumn{{Name: "asset_id", Type: "text"}}}}},
	}
}

type soSecrets struct {
	meta    httpapi.SecretInfo
	err     error
	created httpapi.SecretCreate
	added   map[string]string
	current int
}

func (s *soSecrets) List(context.Context) ([]httpapi.SecretInfo, error) {
	return []httpapi.SecretInfo{s.meta}, s.err
}
func (s *soSecrets) Get(context.Context, string) (httpapi.SecretInfo, error) { return s.meta, s.err }
func (s *soSecrets) Create(_ context.Context, in httpapi.SecretCreate) (httpapi.SecretInfo, error) {
	s.created = in
	return s.meta, s.err
}
func (s *soSecrets) AddVersion(_ context.Context, _ string, f map[string]string, current int) (httpapi.SecretInfo, error) {
	s.added, s.current = f, current
	return s.meta, s.err
}
func (s *soSecrets) RetireVersion(context.Context, string, int) (httpapi.SecretInfo, error) {
	return s.meta, s.err
}
func (s *soSecrets) Change(context.Context, string, httpapi.SecretChange) (httpapi.SecretInfo, error) {
	return s.meta, s.err
}
func (s *soSecrets) Delete(context.Context, string) error { return s.err }

func soMeta() httpapi.SecretInfo {
	return httpapi.SecretInfo{ID: "inventory_login", Kind: "token", FieldNames: []string{"token"}, Version: 1, CreatedAt: irStart, Scope: []string{"src_inventory"},
		Versions:     []httpapi.SecretVersion{{Version: 1, CreatedAt: irStart}},
		AllowedHosts: []httpapi.SecretHost{{Host: "inventory.example.test", Port: 443}}}
}

func soServer(t *testing.T, ops httpapi.SourceOps, sec httpapi.SecretAdmin, items httpapi.DefinitionItems, roles ...access.Role) (*irEnv, *kernel.ManualClock) {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(irStart)
	logs := &bytes.Buffer{}
	cfg := httpapi.Config{Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: roles}, Clock: clock, IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test"}
	if ops != nil {
		cfg.SourceOps = ops
	}
	if sec != nil {
		cfg.Secrets = sec
	}
	if items != nil {
		cfg.DefinitionItems = items
	}
	srv, err := httpapi.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}, clock
}

func (e *irEnv) soAudit(event string) []map[string]any {
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["audit"] == true && m["event"] == event {
			out = append(out, m)
		}
	}
	return out
}

func (e *irEnv) soSend(method, target, body string, headers ...string) reply {
	return e.send(sample{method: method, target: target, body: body}, true, headers...)
}

// [REQ-495] [REQ-491] [REQ-497]
// The check and the introspection of a stored source are for the roles that inspect sources (a viewer is refused), answer what the contract
// says, and are one audit line that names who, the source, the address and the purpose; the source and the dataset of the path and the body
// reach the service with the caller.
func TestSourceOpsAStoredSourceIsCheckedAndIntrospectedByWhoMayInspect(t *testing.T) {
	fake := soNewFake()
	if r, _ := soServer(t, fake, nil, nil, access.RoleViewer); r.soSend("POST", "/v1/sources/src_inventory:check", "").status != 403 {
		t.Error("a viewer may inspect sources")
	}
	e, _ := soServer(t, fake, nil, nil, access.RoleEditor)
	r := e.soSend("POST", "/v1/sources/src_inventory:check", `{"dataset_id":"ds_servers"}`)
	e.irFits("POST", "/v1/sources/{source_id}:check", r)
	data := irData(t, r)
	if r.status != 200 || data["ok"] != true || data["stored"] != true || fake.gotIn.SourceID != "src_inventory" || fake.gotIn.DatasetID != "ds_servers" || fake.gotIn.Actor != "test-user" {
		t.Fatalf("a check: %d %s (%+v)", r.status, r.body, fake.gotIn)
	}
	if notes := data["datasets"].([]any)[0].(map[string]any)["notes"].([]any); len(notes) != 1 || notes[0].(map[string]any)["code"] != "source.write_privilege" {
		t.Errorf("the notes of the check: %v", notes)
	}
	r = e.soSend("POST", "/v1/sources/src_inventory:introspect", `{"max_rows":2}`)
	e.irFits("POST", "/v1/sources/{source_id}:introspect", r)
	data = irData(t, r)
	ds := data["datasets"].([]any)[0].(map[string]any)
	if r.status != 200 || fake.gotIn.MaxRows != 2 || len(ds["rows"].([]any)) != 2 || data["handle"] == "" || ds["capabilities"].([]any)[0] != "full_read" ||
		data["tables"].([]any)[0].(map[string]any)["primary_key"].([]any)[0] != "asset_id" {
		t.Fatalf("an introspection: %d %s", r.status, r.body)
	}
	if r = e.soSend("POST", "/v1/sources/src_inventory:introspect", `{"max_rows":5000}`); r.status != 422 && r.status != 400 {
		t.Errorf("too many rows: %d", r.status)
	}
	if r = e.soSend("POST", "/v1/sources/src_inventory:forget", ``); r.status != 404 {
		t.Errorf("an action that is none: %d", r.status)
	}
	audits := append(e.soAudit("source_checked"), e.soAudit("source_introspected")...)
	if len(audits) != 2 || audits[0]["purpose"] != "check" || audits[1]["purpose"] != "introspect" || audits[0]["host"] != "inventory.example.test" ||
		audits[0]["port"] != 443.0 || audits[0]["actor"] != "test-user" || audits[0]["source_id"] != "src_inventory" {
		t.Errorf("the audit lines: %v", audits)
	}
}

// [REQ-495]
// A definition that is not stored needs edit_definitions and run_sources both: an editor alone and an operator alone are refused, a caller
// with both reaches the service with the document; the body must have the document.
func TestSourceOpsADefinitionThatIsNotStoredNeedsBothAbilities(t *testing.T) {
	fake := soNewFake()
	const body = `{"source":{"id":"src_new","adapter":"http"}}`
	for _, role := range []access.Role{access.RoleEditor, access.RoleOperator} {
		e, _ := soServer(t, fake, nil, nil, role)
		for _, target := range []string{"/v1/sources:check", "/v1/sources:introspect"} {
			if r := e.soSend("POST", target, body); r.status != 403 || r.json(t)["code"] != "permission.role_missing" {
				t.Errorf("%s as %s: %d %s", target, role, r.status, r.body)
			}
		}
	}
	if fake.called != 0 {
		t.Fatalf("the service was reached by a caller who may not: %d", fake.called)
	}
	e, _ := soServer(t, fake, nil, nil, access.RoleEditor, access.RoleOperator)
	r := e.soSend("POST", "/v1/sources:check", body)
	e.irFits("POST", "/v1/sources:check", r)
	if r.status != 200 || !strings.Contains(string(fake.gotIn.Document), "src_new") || fake.gotIn.SourceID != "" {
		t.Fatalf("a definition that is not stored: %d %s %+v", r.status, r.body, fake.gotIn)
	}
	r = e.soSend("POST", "/v1/sources:introspect", body)
	e.irFits("POST", "/v1/sources:introspect", r)
	if r.status != 200 {
		t.Errorf("introspect: %d %s", r.status, r.body)
	}
	if r = e.soSend("POST", "/v1/sources:check", `{}`); r.status != 400 && r.status != 422 {
		t.Errorf("no document: %d", r.status)
	}
	// a document that is wrong is told at its place, and a source that is none is not found
	fake.err = &httpapi.ItemsInvalid{Problems: []httpapi.ItemProblem{{Item: -1, Pointer: "/source/connection/base_url", Code: "invalid_input.field_format", Message: "wrong"}}}
	if r = e.soSend("POST", "/v1/sources:check", body); r.status != 422 || !strings.Contains(string(r.body), "/source/connection/base_url") {
		t.Errorf("a wrong document: %d %s", r.status, r.body)
	}
	fake.err = kernel.Errorf(kernel.CodeNotFound, "no source")
	if r = e.soSend("POST", "/v1/sources/src_x:check", ``); r.status != 404 {
		t.Errorf("a source that is none: %d %s", r.status, r.body)
	}
	if e2, _ := soServer(t, nil, nil, nil, access.RoleEditor); e2.soSend("POST", "/v1/sources/src_x:check", ``).status != 503 {
		t.Error("a server without the feature")
	}
}

type soItems struct{ diFake }

// [REQ-483] [REQ-654]
// An introspection keeps its samples for the caller: the handle is used by the preview of a mapping as the samples (the rows given with
// the request take the place of those of the same dataset) and says the values were the shown ones; it is of the caller who made it, ends
// after ten minutes, and a caller has five at most (the oldest goes first); a caller who may not inspect sources cannot use one.
func TestSourceOpsTheSamplesAreKeptForTheCallerForAWhile(t *testing.T) {
	items := &soItems{*diNewFake()}
	e, clock := soServer(t, soNewFake(), nil, items, access.RoleOperator)
	handle := func() string {
		clock.Advance(time.Second)
		r := e.soSend("POST", "/v1/sources/src_inventory:introspect", ``)
		return irData(t, r)["handle"].(string)
	}
	h := handle()
	r := e.soSend("POST", "/v1/definition-items:preview", `{"sample_handle":"`+h+`","mapping_id":"src_inventory"}`)
	e.irFits("POST", "/v1/definition-items:preview", r)
	sample := irData(t, r)["sample"].(map[string]any)
	if r.status != 200 || sample["origin"] != "introspection" || sample["masked_values_used"] != true || len(items.gotPreview.Samples["ds_servers"]) != 2 {
		t.Fatalf("a preview by a handle: %d %s (%v)", r.status, r.body, items.gotPreview.Samples)
	}
	r = e.soSend("POST", "/v1/definition-items:preview", `{"sample_handle":"`+h+`","samples":{"ds_servers":[{"asset_id":"a-9"}]}}`)
	if r.status != 200 || len(items.gotPreview.Samples["ds_servers"]) != 1 {
		t.Errorf("rows given take the place of the kept ones: %d %v", r.status, items.gotPreview.Samples)
	}
	if r = e.soSend("POST", "/v1/definition-items:preview", `{"sample_handle":"smp-nowhere"}`); r.status != 404 {
		t.Errorf("a handle that is none: %d %s", r.status, r.body)
	}
	// five at most: the sixth lets the first go
	for i := 0; i < 5; i++ {
		handle()
	}
	if r = e.soSend("POST", "/v1/definition-items:preview", `{"sample_handle":"`+h+`"}`); r.status != 404 {
		t.Errorf("the oldest of six: %d", r.status)
	}
	last := handle()
	clock.Advance(10*time.Minute + time.Second)
	if r = e.soSend("POST", "/v1/definition-items:preview", `{"sample_handle":"`+last+`"}`); r.status != 404 {
		t.Errorf("a handle after ten minutes: %d", r.status)
	}
	// a handle is the caller's own: another caller (a viewer, who may not inspect) is refused, and nobody else's handle is found
	other, _ := soServer(t, soNewFake(), nil, items, access.RoleViewer)
	if r = other.soSend("POST", "/v1/definition-items:preview", `{"sample_handle":"`+last+`"}`); r.status != 403 {
		t.Errorf("a caller who may not inspect sources: %d", r.status)
	}
}

// [REQ-475] [REQ-497] [REQ-1327]
// The secrets are read by anyone who reads and changed by operators and admins only; a value is in the request and nowhere else: not in the
// answer, not in the audit line, not in the log, and the body is not kept for an Idempotency-Key; an error of the store is told as a code.
func TestSecretsAreChangedByOperatorsAndNeverAnswerOrLogAValue(t *testing.T) {
	sec := &soSecrets{meta: soMeta()}
	body := `{"id":"inventory_login","kind":"token","fields":{"token":"` + soSecret + `"},"scope":["src_inventory"],"allowed_hosts":[{"host":"inventory.example.test","port":443}]}`
	viewer, _ := soServer(t, nil, sec, nil, access.RoleViewer)
	if r := viewer.soSend("POST", "/v1/secrets", body); r.status != 403 {
		t.Errorf("a viewer puts in a secret: %d", r.status)
	}
	r := viewer.get("/v1/secrets")
	viewer.irFits("GET", "/v1/secrets", r)
	if r.status != 200 || len(r.json(t)["data"].([]any)) != 1 {
		t.Errorf("a viewer reads the list: %d %s", r.status, r.body)
	}
	r = viewer.get("/v1/secrets/inventory_login")
	viewer.irFits("GET", "/v1/secrets/{secret_id}", r)
	etag := r.header.Get("ETag")
	if r.status != 200 || etag == "" {
		t.Fatalf("a secret: %d %v", r.status, r.header)
	}

	e, _ := soServer(t, nil, sec, nil, access.RoleOperator)
	r = e.soSend("POST", "/v1/secrets", body)
	e.irFits("POST", "/v1/secrets", r)
	if r.status != 201 || sec.created.Fields["token"] != soSecret || sec.created.Scope[0] != "src_inventory" || sec.created.AllowedHosts[0].Port != 443 || r.header.Get("Location") != "/v1/secrets/inventory_login" {
		t.Fatalf("a put: %d %s %+v", r.status, r.body, sec.created)
	}
	// REQ-1327: a new version and a retire name the tag the secret was read with, like a change and a delete do
	for _, target := range []string{"/v1/secrets/inventory_login/versions", "/v1/secrets/inventory_login/versions/1:retire"} {
		body := `{"fields":{"token":"` + soSecret + `-2"}}`
		if strings.HasSuffix(target, ":retire") {
			body = ``
		}
		if r = e.soSend("POST", target, body); r.status != 428 {
			t.Errorf("%s without If-Match: %d", target, r.status)
		}
		if r = e.soSend("POST", target, body, "If-Match", `"stale"`); r.status != 412 || r.header.Get("ETag") == "" {
			t.Errorf("%s with a stale tag: %d %v", target, r.status, r.header)
		}
	}
	if sec.added != nil {
		t.Fatalf("a refused request put in a version: %+v", sec.added)
	}
	r = e.soSend("POST", "/v1/secrets/inventory_login/versions", `{"fields":{"token":"`+soSecret+`-2"}}`, "If-Match", etag)
	e.irFits("POST", "/v1/secrets/{secret_id}/versions", r)
	if r.status != 201 || sec.added["token"] != soSecret+"-2" || sec.current != 1 {
		t.Fatalf("a new version: %d %s", r.status, r.body)
	}
	r = e.soSend("POST", "/v1/secrets/inventory_login/versions/1:retire", ``, "If-Match", etag)
	e.irFits("POST", "/v1/secrets/{secret_id}/versions/{version}:retire", r)
	if r.status != 200 {
		t.Errorf("a retire: %d %s", r.status, r.body)
	}
	if r = e.soSend("PATCH", "/v1/secrets/inventory_login", `{"scope":["src_inventory"]}`); r.status != 428 {
		t.Errorf("a change without If-Match: %d", r.status)
	}
	if r = e.soSend("PATCH", "/v1/secrets/inventory_login", `{"scope":["src_inventory"]}`, "If-Match", `"stale"`); r.status != 412 {
		t.Errorf("a change of a secret that moved: %d", r.status)
	}
	if r = e.soSend("PATCH", "/v1/secrets/inventory_login", `{}`, "If-Match", etag); r.status != 400 && r.status != 422 {
		t.Errorf("a change that changes nothing: %d", r.status)
	}
	r = e.soSend("PATCH", "/v1/secrets/inventory_login", `{"allowed_hosts":[{"host":"b.example.test","port":8443}]}`, "If-Match", etag)
	e.irFits("PATCH", "/v1/secrets/{secret_id}", r)
	if r.status != 200 {
		t.Errorf("a change: %d %s", r.status, r.body)
	}
	now := r.header.Get("ETag")
	if now == "" {
		t.Fatal("a change gave no ETag")
	}
	if r = e.soSend("DELETE", "/v1/secrets/inventory_login", ``); r.status != 428 {
		t.Errorf("a delete without If-Match: %d", r.status)
	}
	if r = e.soSend("DELETE", "/v1/secrets/inventory_login", ``, "If-Match", `"stale"`); r.status != 412 {
		t.Errorf("a delete of a secret that moved: %d", r.status)
	}
	r = e.soSend("DELETE", "/v1/secrets/inventory_login", ``, "If-Match", now)
	e.irFits("DELETE", "/v1/secrets/{secret_id}", r)
	if r.status != 200 {
		t.Errorf("a delete: %d %s", r.status, r.body)
	}
	var events []string
	for _, ev := range []string{"secret_created", "secret_version_added", "secret_version_retired", "secret_binding_changed", "secret_deleted"} {
		if len(e.soAudit(ev)) == 1 {
			events = append(events, ev)
		}
	}
	if len(events) != 5 {
		t.Errorf("the audit lines of the changes: %v in %s", events, e.logs.String())
	}
	if strings.Contains(e.logs.String(), soSecret) {
		t.Errorf("the log holds a value: %s", e.logs.String())
	}

	// the refusals of the store are codes with ids and reasons, never words of the store
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{&httpapi.SecretMissing{ID: "inventory_login"}, 404, "not_found.resource"},
		{&httpapi.SecretExists{ID: "inventory_login"}, 409, "conflict.state_not_allowed"},
		{&httpapi.SecretReferenced{ID: "inventory_login", Sources: []string{"src_inventory"}}, 409, "conflict.state_not_allowed"},
		{&httpapi.SecretStale{ID: "inventory_login", Current: 3}, 412, "conflict.version_mismatch"},
		{&httpapi.SecretInvalid{Pointer: "/fields/token", Reason: "value_required"}, 422, "invalid_input.field"},
		{&httpapi.SecretUnavailable{Reason: "the master key is not there"}, 503, "server.unavailable"},
		{context.DeadlineExceeded, 503, "server.unavailable"},
		{kernel.Errorf(kernel.CodeInternal, "cannot write /data/secrets as "+soSecret), 500, "server.internal"},
	} {
		sec.err = c.err
		r = e.soSend("POST", "/v1/secrets", body)
		if r.status != c.status || r.json(t)["code"] != c.code || strings.Contains(string(r.body), "/data/secrets") || strings.Contains(string(r.body), soSecret) {
			t.Errorf("%v: %d %s", c.err, r.status, r.body)
		}
	}
	if strings.Contains(e.logs.String(), soSecret) || strings.Contains(e.logs.String(), "/data/secrets") {
		t.Errorf("the log of the failures holds a value: %s", e.logs.String())
	}
	sec.err = nil
	if r = viewer.soSend("GET", "/v1/secrets", ``); r.status != 200 {
		t.Errorf("list: %d", r.status)
	}
	if r, _ := soServer(t, nil, nil, nil, access.RoleOperator); r.soSend("POST", "/v1/secrets", body).status != 503 {
		t.Error("a server without the feature")
	}
}

// [REQ-475]
// The body of a secret is not kept for an Idempotency-Key: the same key sent twice is two calls to the service, not a replay of the first
// answer (which would keep the hash of a body that holds a value).
func TestSecretsKeepNothingForAnIdempotencyKey(t *testing.T) {
	sec := &soSecrets{meta: soMeta()}
	e, _ := soServer(t, nil, sec, nil, access.RoleAdmin)
	body := `{"id":"inventory_login","kind":"token","fields":{"token":"` + soSecret + `"}}`
	for i := 0; i < 2; i++ {
		r := e.soSend("POST", "/v1/secrets", body, "Idempotency-Key", "key-0000000001")
		if r.status != 201 || r.header.Get("Idempotent-Replayed") != "" {
			t.Errorf("call %d: %d %v", i, r.status, r.header)
		}
	}
	sec.created = httpapi.SecretCreate{}
}
