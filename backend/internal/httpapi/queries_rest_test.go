package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The tests of the routes of the queries that people write (ADR-0186) over a fake service. The service itself, with PostgreSQL and the executor,
// is tested in internal/savedquery and cmd/praxium. Every name they add starts with qr.

type qrFake struct {
	saved   map[string]httpapi.SavedQueryInfo
	calls   []httpapi.QueryCall
	adhoc   []httpapi.AdHocCall
	refusal error // what the next call of a query is refused with
}

var qrAt = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

func (f *qrFake) SavedQueries(context.Context) ([]httpapi.SavedQueryInfo, error) {
	out := []httpapi.SavedQueryInfo{}
	for _, s := range f.saved {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *qrFake) SavedQuery(_ context.Context, id string) (httpapi.SavedQueryInfo, error) {
	s, ok := f.saved[id]
	if !ok {
		return s, kernel.Errorf(kernel.CodeNotFound, "no saved query %q", id)
	}
	return s, nil
}

func (f *qrFake) CheckSavedQuery(_ context.Context, in httpapi.SavedQueryInput) (httpapi.SavedQueryVerdict, error) {
	if strings.Contains(string(in.Doc), "SELECT *") {
		return httpapi.SavedQueryVerdict{Problems: []httpapi.QueryProblem{{Pointer: "/sql", Code: "saved_query.sql.select_star", Message: "name the columns", Severity: "error", Line: 1, Column: 8}}}, nil
	}
	return httpapi.SavedQueryVerdict{Columns: []httpapi.QueryColumn{{Name: "serial", Type: "text"}}, MinGrade: "open"}, nil
}

func (f *qrFake) SaveSavedQuery(ctx context.Context, id string, in httpapi.SavedQueryInput) (httpapi.SavedQueryInfo, error) {
	v, _ := f.CheckSavedQuery(ctx, in)
	if len(v.Problems) > 0 {
		return httpapi.SavedQueryInfo{}, &httpapi.QueryInvalid{Problems: v.Problems}
	}
	var doc struct{ ID string }
	_ = json.Unmarshal(in.Doc, &doc)
	if id == "" {
		if _, ok := f.saved[doc.ID]; ok {
			return httpapi.SavedQueryInfo{}, kernel.Errorf(kernel.CodeConflict, "there is a saved query %q already", doc.ID)
		}
		id = doc.ID
	} else if f.saved[id].Revision != in.IfRevision {
		return httpapi.SavedQueryInfo{}, &httpapi.QueryStale{ID: id}
	}
	full := map[string]any{"params": []any{}, "limits": map[string]any{"timeout_ms": 10000, "max_rows": 200}, "expose": []string{"rest"}, "engine": "sql"}
	_ = json.Unmarshal(in.Doc, &full)
	whole, _ := json.Marshal(full)
	s := httpapi.SavedQueryInfo{Doc: whole, ID: id, ToolName: "q_" + strings.ReplaceAll(id, "-", "_"), Revision: f.saved[id].Revision + 1, Columns: v.Columns, MinGrade: v.MinGrade,
		Status: "ok", Problems: []httpapi.QueryProblem{}, CheckedKG: "main", CheckedAt: qrAt, CreatedBy: in.Actor, CreatedAt: qrAt, UpdatedBy: in.Actor, UpdatedAt: qrAt}
	f.saved[id] = s
	return s, nil
}

func (f *qrFake) DeleteSavedQuery(ctx context.Context, id, _ string) error {
	if _, err := f.SavedQuery(ctx, id); err != nil {
		return err
	}
	delete(f.saved, id)
	return nil
}

func (f *qrFake) RecheckSavedQueries(context.Context, string) (httpapi.RecheckSummary, error) {
	return httpapi.RecheckSummary{Checked: len(f.saved), Broken: []string{"cpus"}}, nil
}

func (f *qrFake) answer() httpapi.QueryAnswer {
	return httpapi.QueryAnswer{Columns: []httpapi.QueryColumn{{Name: "serial", Type: "text"}}, Rows: [][]any{{"SN-A"}, {"SN-B"}}, Generation: 1, ChangeSeq: 5, ElapsedMS: 3}
}

func (f *qrFake) RunSavedQuery(ctx context.Context, c httpapi.QueryCall) (httpapi.QueryAnswer, error) {
	f.calls = append(f.calls, c)
	if _, err := f.SavedQuery(ctx, c.ID); err != nil {
		return httpapi.QueryAnswer{}, err
	}
	if f.refusal != nil {
		return httpapi.QueryAnswer{}, f.refusal
	}
	return f.answer(), nil
}

func (f *qrFake) ExplainSavedQuery(ctx context.Context, c httpapi.QueryCall) (json.RawMessage, error) {
	f.calls = append(f.calls, c)
	if _, err := f.SavedQuery(ctx, c.ID); err != nil {
		return nil, err
	}
	return json.RawMessage(`[{"Plan":{"Node Type":"Seq Scan","Total Cost":1.5}}]`), nil
}

func (f *qrFake) RunQuery(_ context.Context, c httpapi.AdHocCall) (httpapi.QueryAnswer, error) {
	f.adhoc = append(f.adhoc, c)
	if !c.Caller.Human || !c.Caller.AdHoc {
		return httpapi.QueryAnswer{}, &httpapi.QueryRefused{Reason: "forbidden", Message: "this caller may not run this kind of query"}
	}
	if f.refusal != nil {
		return httpapi.QueryAnswer{}, f.refusal
	}
	return f.answer(), nil
}

func (f *qrFake) ExplainQuery(ctx context.Context, c httpapi.AdHocCall) (json.RawMessage, error) {
	if _, err := f.RunQuery(ctx, c); err != nil {
		return nil, err
	}
	return json.RawMessage(`[{"Plan":{"Node Type":"Result","Total Cost":0.01}}]`), nil
}

// qrAuth vouches for one token as a person or as a service account.
type qrAuth struct {
	kind  access.SubjectKind
	roles []access.Role
}

func (a qrAuth) Authenticate(token string) (access.Subject, error) {
	if token != testToken {
		return access.Subject{}, kernel.Errorf(access.CodeTokenInvalid, "the token is not known")
	}
	return access.Subject{Kind: a.kind, ID: "caller-1", Roles: a.roles}, nil
}

func qrServer(t *testing.T, svc *qrFake, kind access.SubjectKind, grade func(access.Subject) model.Sensitivity, roles ...access.Role) *irEnv {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	cfg := httpapi.Config{Registry: reg, Authenticator: qrAuth{kind: kind, roles: roles}, Clock: kernel.NewManualClock(qrAt), IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test", QueryGrade: grade, KGs: mainKGSource(t, reg)}
	if svc != nil {
		cfg.SavedQueries = svc
	}
	srv, err := httpapi.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}
}

func qrNew() *qrFake { return &qrFake{saved: map[string]httpapi.SavedQueryInfo{}} }

const qrDef = `{"id":"servers-in-rack","title":"Servers in a rack","description":"Takes the name of a rack and gives the serial of each server in it.","sql":"SELECT serial FROM machine WHERE name = :rack_name","params":[{"name":"rack_name","type":"string","required":true}]}`

func qrSend(e *irEnv, method, target, body string, headers ...string) reply {
	e.t.Helper()
	return e.send(sample{method: method, target: target, body: body}, true, headers...)
}

// [REQ-592] [REQ-593] [REQ-595] [REQ-624]
// Each route answers what the contract declares for it, with a body that fits its schema: a query is saved (201 with its ETag), checked, listed,
// read, changed with If-Match, called, asked for its plan, checked again by an operator, and deleted; the free-form query and its plan too.
func TestQrEveryRouteAnswersWhatTheContractSays(t *testing.T) {
	f := qrNew()
	e := qrServer(t, f, access.SubjectPerson, nil, access.RoleEditor, access.RoleOperator)
	r := qrSend(e, http.MethodPost, "/v1/saved-queries:validate", qrDef)
	e.irFits("POST", "/v1/saved-queries:validate", r)
	if d := irData(t, r); r.status != http.StatusOK || d["valid"] != true || d["min_grade"] != "open" {
		t.Fatalf("a check: %d %s", r.status, r.body)
	}
	r = qrSend(e, http.MethodPost, "/v1/saved-queries", `{"id":"bad","title":"t","description":"d","sql":"SELECT * FROM machine"}`, "Idempotency-Key", "key-00000001")
	e.irFits("POST", "/v1/saved-queries", r)
	if r.status != http.StatusUnprocessableEntity || r.code(t) != "invalid_input.field" || !strings.Contains(string(r.body), "saved_query.sql.select_star") ||
		!strings.Contains(string(r.body), `"pointer":"/sql"`) || !strings.Contains(string(r.body), `"line":1`) {
		t.Fatalf("a wrong definition is told with its place: %d %s", r.status, r.body)
	}
	r = qrSend(e, http.MethodPost, "/v1/saved-queries", qrDef, "Idempotency-Key", "key-00000002")
	e.irFits("POST", "/v1/saved-queries", r)
	d := irData(t, r)
	if d["state"] != "merged" || d["proposal_id"] != nil { // a service that keeps the queries in its table alone makes no proposal (ADR-0208)
		t.Fatalf("the state of a save: %s", r.body)
	}
	d, _ = d["saved_query"].(map[string]any)
	if r.status != http.StatusCreated || r.header.Get("Location") != "/v1/saved-queries/servers-in-rack" || r.header.Get("ETag") != `"r1"` || d["tool_name"] != "q_servers_in_rack" ||
		d["title"] != "Servers in a rack" || d["status"] != "ok" {
		t.Fatalf("a save: %d %v %s", r.status, r.header, r.body)
	}
	r = qrSend(e, http.MethodGet, "/v1/saved-queries?filter[status][equals]=ok", "")
	e.irFits("GET", "/v1/saved-queries", r)
	if items, _ := r.json(t)["data"].([]any); r.status != http.StatusOK || len(items) != 1 {
		t.Fatalf("the list: %d %s", r.status, r.body)
	}
	r = qrSend(e, http.MethodGet, "/v1/saved-queries/servers-in-rack", "")
	e.irFits("GET", "/v1/saved-queries/{query_id}", r)
	if r.status != http.StatusOK || r.header.Get("ETag") != `"r1"` || irData(t, r)["min_grade"] != "open" {
		t.Fatalf("a read: %d %s", r.status, r.body)
	}
	r = qrSend(e, http.MethodPut, "/v1/saved-queries/servers-in-rack", qrDef, "If-Match", `"r1"`)
	e.irFits("PUT", "/v1/saved-queries/{query_id}", r)
	if sq, _ := irData(t, r)["saved_query"].(map[string]any); r.status != http.StatusOK || r.header.Get("ETag") != `"r2"` || sq["revision"] != 2.0 {
		t.Fatalf("a new revision: %d %s", r.status, r.body)
	}
	r = qrSend(e, http.MethodPost, "/v1/kgs/main/saved-queries/servers-in-rack:run", `{"params":{"rack_name":"rack-a-01"},"max_rows":50}`)
	e.irFits("POST", "/v1/kgs/{kg}/saved-queries/{query_id}:run", r)
	meta := r.json(t)["meta"].(map[string]any)
	if rows, _ := r.json(t)["data"].([]any); r.status != http.StatusOK || len(rows) != 2 || meta["result_complete"].(map[string]any)["truncated"] != false || meta["as_of"].(map[string]any)["change_seq"] != 5.0 {
		t.Fatalf("a call: %d %s", r.status, r.body)
	}
	if c := f.calls[0]; c.ID != "servers-in-rack" || c.KG != "main" || c.Params["rack_name"] != "rack-a-01" || c.MaxRows != 50 || c.Caller.Account != "caller-1" || !c.Caller.Human || c.Caller.AdHoc {
		t.Errorf("what the service was asked: %+v", c)
	}
	r = qrSend(e, http.MethodPost, "/v1/kgs/main/saved-queries/servers-in-rack:explain", `{"params":{"rack_name":"x"}}`)
	e.irFits("POST", "/v1/kgs/{kg}/saved-queries/{query_id}:explain", r)
	if plan, _ := irData(t, r)["plan"].([]any); r.status != http.StatusOK || len(plan) != 1 {
		t.Fatalf("a plan: %d %s", r.status, r.body)
	}
	r = qrSend(e, http.MethodPost, "/v1/saved-queries:recheck", ``, "Idempotency-Key", "key-00000009")
	e.irFits("POST", "/v1/saved-queries:recheck", r)
	if d := irData(t, r); r.status != http.StatusOK || d["checked"] != 1.0 || d["broken"].([]any)[0] != "cpus" {
		t.Fatalf("a recheck: %d %s", r.status, r.body)
	}
	r = qrSend(e, http.MethodPost, "/v1/kgs/main/queries:run", `{"sql":"SELECT serial FROM machine WHERE serial = $1","args":["SN-A"]}`)
	e.irFits("POST", "/v1/kgs/{kg}/queries:run", r)
	if r.status != http.StatusOK || len(r.json(t)["data"].([]any)) != 2 || f.adhoc[0].SQL == "" || f.adhoc[0].Args[0] != "SN-A" || f.adhoc[0].KG != "main" || !f.adhoc[0].Caller.AdHoc {
		t.Fatalf("a free-form query: %d %s", r.status, r.body)
	}
	r = qrSend(e, http.MethodPost, "/v1/kgs/main/queries:explain", `{"sql":"SELECT 1"}`)
	e.irFits("POST", "/v1/kgs/{kg}/queries:explain", r)
	if r.status != http.StatusOK {
		t.Fatalf("the plan of a free-form query: %d %s", r.status, r.body)
	}
	r = qrSend(e, http.MethodDelete, "/v1/saved-queries/servers-in-rack", ``, "If-Match", `"r2"`)
	e.irFits("DELETE", "/v1/saved-queries/{query_id}", r)
	if d := irData(t, r); r.status != http.StatusOK || d["state"] != "merged" || d["saved_query"] != nil {
		t.Fatalf("a delete: %d %s", r.status, r.body)
	}
	var events []string
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["audit"] == true {
			events = append(events, m["event"].(string))
		}
	}
	if got, want := strings.Join(events, " "), "saved_query_saved saved_query_saved saved_query_run saved_queries_rechecked query_run saved_query_deleted"; got != want {
		t.Errorf("the audit lines: %s, want %s", got, want)
	}
}

// [REQ-592] A change needs the revision it was read at (428 without If-Match, 412 when the query changed since), and an id that is used is a conflict.
func TestQrAChangeNeedsTheRevisionItWasReadAt(t *testing.T) {
	f := qrNew()
	e := qrServer(t, f, access.SubjectPerson, nil, access.RoleEditor)
	qrSend(e, http.MethodPost, "/v1/saved-queries", qrDef, "Idempotency-Key", "key-00000001")
	if r := qrSend(e, http.MethodPost, "/v1/saved-queries", qrDef, "Idempotency-Key", "key-00000009"); r.status != http.StatusConflict || r.code(t) != "conflict.state_not_allowed" {
		t.Errorf("an id that is used: %d %s", r.status, r.body)
	}
	if r := qrSend(e, http.MethodPost, "/v1/saved-queries", qrDef, "Idempotency-Key", ""); r.code(t) != "invalid_input.idempotency_key_required" {
		t.Errorf("a save needs the key: %d %s", r.status, r.body)
	}
	if r := qrSend(e, http.MethodPut, "/v1/saved-queries/servers-in-rack", qrDef); r.status != http.StatusPreconditionRequired {
		t.Errorf("a change without If-Match: %d %s", r.status, r.body)
	}
	qrSend(e, http.MethodPut, "/v1/saved-queries/servers-in-rack", qrDef, "If-Match", `"r1"`)
	if r := qrSend(e, http.MethodPut, "/v1/saved-queries/servers-in-rack", qrDef, "If-Match", `"r1"`); r.status != http.StatusPreconditionFailed || r.header.Get("ETag") != `"r2"` {
		t.Errorf("a change of a revision that is not the current: %d %v", r.status, r.header)
	}
	if r := qrSend(e, http.MethodDelete, "/v1/saved-queries/servers-in-rack", ``); r.status != http.StatusPreconditionRequired {
		t.Errorf("a delete without If-Match: %d", r.status)
	}
	if r := qrSend(e, http.MethodPost, "/v1/saved-queries", `[1]`, "Idempotency-Key", "key-00000010"); r.status != http.StatusUnprocessableEntity {
		t.Errorf("a body that is not an object: %d %s", r.status, r.body)
	}
	if r := qrSend(e, http.MethodGet, "/v1/saved-queries/none", ``); r.status != http.StatusNotFound {
		t.Errorf("a query that is not there: %d", r.status)
	}
}

// [REQ-595] A call runs in the grade the server gives the caller (the rule of Config.QueryGrade, open by default), and what the executor refuses is
// told by a code that says why: the grade that is too low, the busy pool, a query that is off, a database that cannot answer, a broken query.
func TestQrACallCarriesTheGradeAndARefusalIsToldByItsCode(t *testing.T) {
	f := qrNew()
	e := qrServer(t, f, access.SubjectPerson, func(access.Subject) model.Sensitivity { return model.SensitivityRestricted }, access.RoleViewer)
	f.saved["servers-in-rack"] = httpapi.SavedQueryInfo{Doc: json.RawMessage(qrDef), ID: "servers-in-rack", Revision: 1, Status: "ok", CheckedAt: qrAt, CreatedAt: qrAt, UpdatedAt: qrAt}
	qrSend(e, http.MethodPost, "/v1/kgs/main/saved-queries/servers-in-rack:run", `{}`)
	if f.calls[0].Caller.Grade != model.SensitivityRestricted {
		t.Errorf("the grade of the call: %q", f.calls[0].Caller.Grade)
	}
	for _, c := range []struct {
		err    error
		status int
		code   string
		reason string
	}{
		{&httpapi.QueryRefused{Reason: "denied", Message: "the query reads what only a caller of the grade confidential may read"}, 422, "invalid_input.query_failed", "denied"},
		{&httpapi.QueryRefused{Reason: "timeout", Message: "the query took longer than its time limit"}, 422, "invalid_input.query_failed", "timeout"},
		{&httpapi.QueryRefused{Reason: "database", Message: "the database refused the query", SQLState: "42703", Value: "column nothing does not exist"}, 422, "invalid_input.query_failed", "database"},
		{&httpapi.QueryRefused{Reason: "busy", Message: "the server is busy", RetryAfter: 1500 * time.Millisecond}, 429, "rate_limited.concurrency", "busy"},
		{&httpapi.QueryRefused{Reason: "killed", Message: "this query is turned off"}, 409, "conflict.state_not_allowed", "killed"},
		{&httpapi.QueryRefused{Reason: "unhardened", Message: "the database is not prepared"}, 503, "server.unavailable", "unhardened"},
		{&httpapi.QueryBroken{ID: "servers-in-rack", Problems: []httpapi.QueryProblem{{Pointer: "/sql", Code: "saved_query.sql.prepare_failed", Message: "no column", Severity: "error"}}}, 409,
			"conflict.state_not_allowed", "saved_query_broken"},
		{&httpapi.QueryInvalid{Problems: []httpapi.QueryProblem{{Pointer: "/params/rack_name", Code: "saved_query.field.required", Message: "the param rack_name is required"}}}, 422,
			"invalid_input.field", ""},
	} {
		f.refusal = c.err
		r := qrSend(e, http.MethodPost, "/v1/kgs/main/saved-queries/servers-in-rack:run", `{}`)
		e.irFits("POST", "/v1/kgs/{kg}/saved-queries/{query_id}:run", r)
		params, _ := r.json(t)["params"].(map[string]any)
		if r.status != c.status || r.code(t) != c.code || (c.reason != "" && params["reason"] != c.reason) {
			t.Errorf("%v: %d %s", c.err, r.status, r.body)
		}
		if c.reason == "busy" && r.header.Get("Retry-After") != "2" {
			t.Errorf("a busy answer says when to come again: %q", r.header.Get("Retry-After"))
		}
		if c.reason == "database" && (params["sqlstate"] != "42703" || params["value"] != "column nothing does not exist") {
			t.Errorf("what the database said is a value in params: %v", params)
		}
	}
}

// [REQ-599] A free-form query is for a person whose role may write queries: a viewer is refused by the role, a service account by the executor
// whatever role it has, and a person with the role gets the answer. A body with no SQL is a wrong field.
func TestQrAFreeFormQueryIsForAPersonWithTheRole(t *testing.T) {
	body := `{"sql":"SELECT 1"}`
	if r := qrSend(qrServer(t, qrNew(), access.SubjectPerson, nil, access.RoleViewer), http.MethodPost, "/v1/kgs/main/queries:run", body); r.status != http.StatusForbidden {
		t.Errorf("a viewer: %d %s", r.status, r.body)
	}
	if r := qrSend(qrServer(t, qrNew(), access.SubjectSystemAccount, nil, access.RoleEditor), http.MethodPost, "/v1/kgs/main/queries:run", body); r.status != http.StatusForbidden || r.code(t) != "permission.role_missing" {
		t.Errorf("a service account with the role of an editor: %d %s", r.status, r.body)
	}
	e := qrServer(t, qrNew(), access.SubjectPerson, nil, access.RoleEditor)
	for _, role := range []access.Role{access.RoleOperator, access.RoleAdmin} {
		if r := qrSend(qrServer(t, qrNew(), access.SubjectPerson, nil, role), http.MethodPost, "/v1/kgs/main/queries:run", body); r.status != http.StatusOK {
			t.Errorf("%s: %d %s", role, r.status, r.body)
		}
	}
	if r := qrSend(e, http.MethodPost, "/v1/kgs/main/queries:run", body); r.status != http.StatusOK {
		t.Errorf("an editor: %d %s", r.status, r.body)
	}
	for _, b := range []string{`{}`, `{"sql":"  "}`, `{"sql":"SELECT 1","max_rows":-1}`, `{"sql":"SELECT 1","password":"x"}`} {
		if r := qrSend(e, http.MethodPost, "/v1/kgs/main/queries:run", b); r.code(t) != "invalid_input.field" {
			t.Errorf("%s: %d %s", b, r.status, r.body)
		}
	}
	if r := qrSend(qrServer(t, qrNew(), access.SubjectPerson, nil, access.RoleOperator, access.RoleViewer), http.MethodPost, "/v1/saved-queries", qrDef, "Idempotency-Key", "key-00000001"); r.status != http.StatusForbidden {
		t.Errorf("an operator does not save a query: %d", r.status)
	}
	if r := qrSend(qrServer(t, qrNew(), access.SubjectPerson, nil, access.RoleEditor), http.MethodPost, "/v1/saved-queries:recheck", ``, "Idempotency-Key", "key-00000010"); r.status != http.StatusForbidden {
		t.Errorf("an editor does not ask for the check of all: %d", r.status)
	}
}

// [REQ-595] A server without the service says so, with one code, for every route that needs it.
func TestQrWithoutTheServiceTheRoutesSaySo(t *testing.T) {
	e := qrServer(t, nil, access.SubjectPerson, nil, access.RoleEditor, access.RoleOperator)
	for _, c := range [][3]string{{"GET", "/v1/saved-queries", ""}, {"POST", "/v1/kgs/main/saved-queries/x:run", `{}`}, {"POST", "/v1/kgs/main/queries:run", `{"sql":"SELECT 1"}`}} {
		if r := qrSend(e, c[0], c[1], c[2]); r.status != http.StatusServiceUnavailable || r.code(t) != "server.feature_disabled" || irParams(t, r)["flag"] != "-queries" {
			t.Errorf("%s %s: %d %s", c[0], c[1], r.status, r.body)
		}
	}
}

// [REQ-231] [REQ-129] [REQ-237]
// A saved query is run and asked for its plan under the path of a KG, which names the KG and not the body; the point of the KG the call reads (a
// version or a change number, not both) and the generation the caller expects go to the service as they were written.
func TestQrASavedQueryRunsUnderTheKGPathAndKeepsItsPin(t *testing.T) {
	f := qrNew()
	e := qrServer(t, f, access.SubjectPerson, nil, access.RoleEditor, access.RoleOperator)
	r := qrSend(e, http.MethodPost, "/v1/saved-queries", qrDef, "Idempotency-Key", "key-00000002")
	if r.status != http.StatusCreated {
		t.Fatalf("a save: %d %s", r.status, r.body)
	}
	r = qrSend(e, http.MethodPost, "/v1/kgs/kg-one/saved-queries/servers-in-rack:run",
		`{"params":{"rack_name":"rack-a-01"},"kg_version_id":"kv_00000000000000000000000000000001","generation":3}`)
	e.irFits("POST", "/v1/kgs/{kg}/saved-queries/{query_id}:run", r)
	if r.status != http.StatusOK {
		t.Fatalf("a call under the path of a KG: %d %s", r.status, r.body)
	}
	c := f.calls[len(f.calls)-1]
	if c.KG != "kg-one" || c.Pin.KGVersionID != "kv_00000000000000000000000000000001" || c.Pin.Generation != 3 || c.Pin.ChangeSeq != 0 {
		t.Errorf("what the service was asked: %+v", c)
	}
	r = qrSend(e, http.MethodPost, "/v1/kgs/main/saved-queries/servers-in-rack:run", `{"change_seq":4}`)
	if c := f.calls[len(f.calls)-1]; r.status != http.StatusOK || c.KG != "main" || c.Pin.ChangeSeq != 4 {
		t.Errorf("a change number: %d %s %+v", r.status, r.body, c)
	}
	r = qrSend(e, http.MethodPost, "/v1/kgs/main/saved-queries/servers-in-rack:explain", `{"change_seq":4}`)
	e.irFits("POST", "/v1/kgs/{kg}/saved-queries/{query_id}:explain", r)
	if r.status != http.StatusOK {
		t.Errorf("a plan under the path of a KG: %d %s", r.status, r.body)
	}
	for name, body := range map[string]string{
		"both points": `{"change_seq":4,"kg_version_id":"kv_00000000000000000000000000000001"}`,
		"change zero": `{"change_seq":0}`,
		"generation":  `{"generation":-1}`,
	} {
		r = qrSend(e, http.MethodPost, "/v1/kgs/main/saved-queries/servers-in-rack:run", body)
		if r.status != http.StatusUnprocessableEntity && r.status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
}

func (f *qrFake) edge() httpapi.EdgeDefinitionInfo {
	return httpapi.EdgeDefinitionInfo{ID: "next-machine", Title: "Next machine", Description: "A machine and the one after it.", SQL: "SELECT a.id AS src, b.id AS dst FROM machine a JOIN machine b ON b.id = a.id + 1",
		ItemID: "ed.next-machine", ContentHash: "h1", View: "next_machine", Revision: 2, KGs: []httpapi.EdgeKGInfo{
			{KG: "main", State: "ok", MinGrade: "open", CheckedAt: qrAt},
			{KG: "trial", State: "unusable", Reason: "column \"rack\" does not exist", CheckedAt: qrAt}}}
}

func (f *qrFake) EdgeDefinitions(context.Context) ([]httpapi.EdgeDefinitionInfo, error) {
	return []httpapi.EdgeDefinitionInfo{f.edge()}, nil
}

func (f *qrFake) EdgeDefinition(_ context.Context, id string) (httpapi.EdgeDefinitionInfo, error) {
	if id != "next-machine" {
		return httpapi.EdgeDefinitionInfo{}, kernel.Errorf(kernel.CodeNotFound, "no edge definition %q", id)
	}
	return f.edge(), nil
}

// [REQ-600]
// The edge definitions are listed and read with their state in each KG: a KG that cannot make the view says unusable with the reason, and the others are not
// held back. A caller of the read role may read them; one that is not there is not found.
func TestQrTheEdgeDefinitionsSayWhatBecameOfThemInEachKG(t *testing.T) {
	e := qrServer(t, qrNew(), access.SubjectPerson, nil, access.RoleViewer)
	r := qrSend(e, http.MethodGet, "/v1/edge-definitions", "")
	e.irFits("GET", "/v1/edge-definitions", r)
	list, _ := r.json(t)["data"].([]any)
	if r.status != http.StatusOK || len(list) != 1 {
		t.Fatalf("the list: %d %s", r.status, r.body)
	}
	r = qrSend(e, http.MethodGet, "/v1/edge-definitions/next-machine", "")
	e.irFits("GET", "/v1/edge-definitions/{edge_id}", r)
	d, _ := r.json(t)["data"].(map[string]any)
	kgs, _ := d["kgs"].([]any)
	if r.status != http.StatusOK || d["view"] != "next_machine" || r.header.Get("ETag") != `"r2"` || len(kgs) != 2 {
		t.Fatalf("the read: %d %s", r.status, r.body)
	}
	bad := kgs[1].(map[string]any)
	if bad["state"] != "unusable" || bad["min_grade"] != nil || !strings.Contains(bad["reason"].(string), "rack") || kgs[0].(map[string]any)["min_grade"] != "open" {
		t.Fatalf("the state of each KG: %v", kgs)
	}
	if r = qrSend(e, http.MethodGet, "/v1/edge-definitions/none", ""); r.status != http.StatusNotFound {
		t.Fatalf("one that is not there: %d %s", r.status, r.body)
	}
}
