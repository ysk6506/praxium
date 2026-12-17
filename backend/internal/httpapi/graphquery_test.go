package httpapi_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The route of the Cypher query on the copy of a KG (ADR-0207) over a fake desk. The desk itself, with a FalkorDB, the limits and the audit record, is tested
// in cmd/praxium. Every name they add starts with gq.

// gqDesk answers each call with what it was told to and keeps the calls.
type gqDesk struct {
	calls []kgread.CypherRequest
	ans   kgread.CypherAnswer
	p     *kgread.Problem
}

func (d *gqDesk) Cypher(_ context.Context, req kgread.CypherRequest) (kgread.CypherAnswer, *kgread.Problem) {
	d.calls = append(d.calls, req)
	return d.ans, d.p
}

func gqServer(t *testing.T, desk kgread.CypherReader, grade func(access.Subject) model.Sensitivity, roles ...access.Role) *irEnv {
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
		Version: "test", Queries: engine, KGs: store, QueryGrade: grade}
	if desk != nil {
		cfg.GraphQuery = desk
	}
	cfg.Logger = slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	srv, err := httpapi.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: &bytes.Buffer{}}, v: contractValidator(t)}
}

func gqAnswer() kgread.CypherAnswer {
	return kgread.CypherAnswer{Columns: []string{"s.praxium_name", "s.model"}, Rows: [][]any{{"srv-0001", "Model A"}, {"srv-0002", nil}}, ElapsedMS: 3,
		Graph: kgread.CypherGraph{Name: "praxium_main-kg", KGVersionID: "v-0123456789abcdef", AppliedSeq: 41, Generation: 1, LoadedAt: "2030-01-02T03:04:05Z", SchemaVersion: 1, MaxSensitivity: "open"}}
}

const gqPath = "/v1/kgs/main/graph-store:query"

// A viewer asks and gets the rows, the columns, and in meta the graph with its sealed version, change number and time of load; the answer fits the contract.
// The desk is given who asks, the grade, the channel, the values of the parameters typed (2 is an integer, 2.0 a float) and the limits filled in.
//
// [REQ-1181]
func TestGqAViewerGetsTheRowsAndTheGraphTheyWereReadFrom(t *testing.T) {
	desk := &gqDesk{ans: gqAnswer()}
	e := gqServer(t, desk, nil, access.RoleViewer)
	r := e.send(sample{method: http.MethodPost, target: gqPath, body: `{"query":"  MATCH (s) WHERE s.n = $a AND s.f > $b RETURN s.praxium_name, s.model  ","params":{"a":2,"b":2.0,"c":[1,2.5,"x"]}}`}, true)
	e.irFits("POST", "/v1/kgs/{kg}/graph-store:query", r)
	if r.status != http.StatusOK {
		t.Fatalf("%d %s", r.status, r.body)
	}
	body := r.json(t)
	rows, _ := body["data"].([]any)
	meta, _ := body["meta"].(map[string]any)
	complete, _ := meta["result_complete"].(map[string]any)
	if !reflect.DeepEqual(meta["columns"], []any{"s.praxium_name", "s.model"}) || complete["truncated"] != false || meta["elapsed_ms"] != 3.0 || len(rows) != 2 {
		t.Errorf("the data is %v", body)
	}
	g, _ := meta["graph"].(map[string]any)
	if g["kg_version_id"] != "v-0123456789abcdef" || g["applied_seq"] != 41.0 || g["loaded_at"] != "2030-01-02T03:04:05Z" || g["name"] != "praxium_main-kg" || g["max_sensitivity"] != "open" {
		t.Errorf("the graph is %v", g)
	}
	if len(desk.calls) != 1 {
		t.Fatalf("the desk was asked %d times", len(desk.calls))
	}
	c := desk.calls[0]
	if c.Channel != kgread.CypherREST || c.KG != "main" || c.Grade != model.SensitivityOpen || c.MaxRows != kgread.CypherDefaultRows || c.TimeoutMS != kgread.CypherDefaultTimeoutMS ||
		!strings.HasPrefix(c.Query, "MATCH (s)") || strings.HasSuffix(c.Query, " ") || c.Subject.ID == "" {
		t.Errorf("the call is %+v", c)
	}
	if c.Params["a"] != int64(2) || c.Params["b"] != float64(2) || !reflect.DeepEqual(c.Params["c"], []any{int64(1), 2.5, "x"}) {
		t.Errorf("the parameters are typed as written: %#v", c.Params)
	}
	if r.header.Get("Cache-Control") != "no-store" {
		t.Errorf("an answer from a copy is not kept: %q", r.header.Get("Cache-Control"))
	}
}

// The grade the desk is given is the grade of the caller in the KG; a server given a rule for the grade uses it.
//
// [REQ-1181]
func TestGqTheDeskIsGivenTheGradeOfTheCaller(t *testing.T) {
	desk := &gqDesk{ans: gqAnswer()}
	e := gqServer(t, desk, func(access.Subject) model.Sensitivity { return model.SensitivityConfidential }, access.RoleViewer)
	r := e.send(sample{method: http.MethodPost, target: gqPath, body: `{"query":"RETURN 1"}`}, true)
	if r.status != http.StatusOK || len(desk.calls) != 1 || desk.calls[0].Grade != model.SensitivityConfidential {
		t.Fatalf("%d %s %+v", r.status, r.body, desk.calls)
	}
}

// What the desk refuses is said in the code of the catalogue it chose: a graph that holds more than the caller may read, a limit, a query the server
// stopped, a graph that is not loaded, a store that cannot be reached. A refusal of a limit says when to try again.
//
// [REQ-1181][REQ-1182]
func TestGqEachRefusalOfTheDeskIsAnAnswerOfTheCatalogue(t *testing.T) {
	cases := []struct {
		p      *kgread.Problem
		status int
		code   string
	}{
		{&kgread.Problem{Code: "permission.not_in_scope", Params: map[string]any{"reason": "graph_sensitivity", "kg": "main-kg", "graph_max_sensitivity": "confidential"}}, http.StatusForbidden, "permission.not_in_scope"},
		{&kgread.Problem{Code: "invalid_input.query_failed", Params: map[string]any{"reason": "timeout", "timeout_ms": 5000}}, http.StatusUnprocessableEntity, "invalid_input.query_failed"},
		{&kgread.Problem{Code: "conflict.state_not_allowed", Params: map[string]any{"resource": "kg", "id": "main-kg", "reason": "graph_not_loaded"}}, http.StatusConflict, "conflict.state_not_allowed"},
		{&kgread.Problem{Code: "server.unavailable", Params: map[string]any{"reason": "graph_store_unavailable"}}, http.StatusServiceUnavailable, "server.unavailable"},
		{&kgread.Problem{Code: "rate_limited.requests", Params: map[string]any{"limit_kind": "requests", "limit": 120, "retry_after_seconds": 7}, RetryAfter: 7}, http.StatusTooManyRequests, "rate_limited.requests"},
	}
	for _, c := range cases {
		e := gqServer(t, &gqDesk{p: c.p}, nil, access.RoleViewer)
		r := e.send(sample{method: http.MethodPost, target: gqPath, body: `{"query":"RETURN 1"}`}, true)
		if r.status != c.status || r.code(t) != c.code {
			t.Errorf("%s: %d %s", c.code, r.status, r.body)
		}
		if c.p.RetryAfter > 0 && r.header.Get("Retry-After") != "7" {
			t.Errorf("a limit says when to come back: %q", r.header.Get("Retry-After"))
		}
	}
}

// A body that is wrong is refused before the desk is asked: no query, a query that starts with CYPHER, a name of a parameter that cannot be one,
// limits out of range, and parameters that are not an object.
//
// [REQ-1182]
func TestGqABodyThatIsWrongNeverReachesTheDesk(t *testing.T) {
	desk := &gqDesk{ans: gqAnswer()}
	e := gqServer(t, desk, nil, access.RoleViewer)
	for _, body := range []string{`{}`, `{"query":"   "}`, `{"query":"CYPHER a=1 RETURN $a"}`, `{"query":"RETURN 1","params":{"A b":1}}`, `{"query":"RETURN 1","max_rows":5000}`,
		`{"query":"RETURN 1","timeout_ms":60000}`, `{"query":"RETURN 1","params":[1]}`, `{"query":"RETURN 1","params":{"x":1e999}}`, `{"query":"RETURN 1\u0000"}`,
		`{"query":"` + strings.Repeat("x", 9000) + `"}`} {
		r := e.send(sample{method: http.MethodPost, target: gqPath, body: body}, true)
		if r.status != http.StatusUnprocessableEntity || r.code(t) != "invalid_input.field" {
			t.Errorf("%.60s: %d %s", body, r.status, r.body)
		}
	}
	if len(desk.calls) != 0 {
		t.Errorf("the desk was asked for a body that is wrong: %d", len(desk.calls))
	}
}

// A server that keeps no copy (no desk) says so; and the route is for a reader: a caller with no token is refused.
//
// [REQ-1181]
func TestGqAServerWithoutADeskSaysSo(t *testing.T) {
	e := gqServer(t, nil, nil, access.RoleViewer)
	r := e.send(sample{method: http.MethodPost, target: gqPath, body: `{"query":"RETURN 1"}`}, true)
	if r.status != http.StatusServiceUnavailable || r.code(t) != "server.feature_disabled" || irParams(t, r)["feature"] != "graph_query" {
		t.Fatalf("%d %s", r.status, r.body)
	}
	e = gqServer(t, &gqDesk{ans: gqAnswer()}, nil, access.RoleViewer)
	if r := e.send(sample{method: http.MethodPost, target: gqPath, body: `{"query":"RETURN 1"}`}, false); r.status != http.StatusUnauthorized {
		t.Fatalf("without a token: %d %s", r.status, r.body)
	}
}
