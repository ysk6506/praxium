package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The Cypher query on the copy of a KG of a server (ADR-0207) over PostgreSQL and a fake FalkorDB: the route and the tool of MCP, the gate on the grade of the
// caller and the sensitivity of the graph, the limits, and the audit record that holds the hash of the query and no value. Every helper they add starts with gqd.

const (
	gqdMarker = "marker_only_in_the_query_text"
	gqdSecret = "a-value-that-must-not-be-kept"
)

// gqdLoaded starts a server with a store that the KG main is bound to, copies the KG whole and waits for the copy. The Fake answers the reads it is given.
func gqdLoaded(t *testing.T, extra ...string) (*gsdServer, *falkorsink.Fake, func(method, path, body, key string) (int, map[string]any), *[]string) {
	t.Helper()
	return gqdLoadedWith(t, nil, extra...)
}

// gqdLoadedWith is gqdLoaded with the wiring changed by tweak.
func gqdLoadedWith(t *testing.T, tweak gsdTweak, extra ...string) (*gsdServer, *falkorsink.Fake, func(method, path, body, key string) (int, map[string]any), *[]string) {
	t.Helper()
	pgconn.TestInParallel(t)
	f := falkorsink.NewFake(t, "", "")
	s := gsdServeWith(t, pgstore.NewTestDatabase(t), tweak, extra...)
	seen := &[]string{}
	call := func(method, path, body, key string) (int, map[string]any) {
		return s.gsdCall(t, seen, method, path, body, key)
	}
	if code, _ := call("POST", "/v1/graph-stores", `{"id":"falkor-main","addr":"`+f.Addr()+`"}`, "key-gqd-0001"); code != http.StatusCreated {
		t.Fatalf("a store: %d", code)
	}
	if code, out := call("PATCH", "/v1/kgs/main", `{"graph_store":{"id":"falkor-main","graph":"g_main"}}`, ""); code != http.StatusOK {
		t.Fatalf("main is made and bound: %d %v", code, out)
	}
	return s, f, call, seen
}

func gqdRebuild(t *testing.T, s *gsdServer, call func(method, path, body, key string) (int, map[string]any), key string) {
	t.Helper()
	if code, _ := call("POST", "/v1/kgs/main/graph-store:rebuild", ``, key); code != http.StatusAccepted {
		t.Fatalf("a rebuild: %d", code)
	}
	for i := 0; ; i++ {
		_, out := call("GET", "/v1/kgs/main", ``, "")
		if ex, _ := gsdData(out)["graph_export"].(map[string]any); ex["ok"] == true && ex["running"] == false {
			return
		}
		if i == 500 {
			t.Fatalf("the rebuild did not end: %v %s", out, s.errs())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// viewer is a second server over the same database that serves an account of the role viewer alone, the only one /mcp takes (the server of the test
// makes its stores and runs its copies as an administrator).
func (s *gsdServer) viewer(t *testing.T) *gsdServer {
	t.Helper()
	// the closed beta runs one server on a database (ADR-0212), so this second one takes a lock of its own key: what it tests is the gate of the grade, not the lock
	return gsdServeWith(t, s.dsn, func(d *wiring) { d.serverLock = pgconn.ServerLockOptions{Key: 0x7669657765720001} }, "-dev-roles", "viewer")
}

func gqdAudit(t *testing.T, call func(method, path, body, key string) (int, map[string]any)) []map[string]any {
	t.Helper()
	code, out := call("GET", "/v1/audit-records?filter[action][equals]=graph_query&limit=100", ``, "")
	if code != http.StatusOK {
		t.Fatalf("the audit record: %d %v", code, out)
	}
	var rows []map[string]any
	for _, r := range out["data"].([]any) {
		rows = append(rows, r.(map[string]any))
	}
	return rows
}

// [REQ-1181] [REQ-1182] [REQ-1178]
// A person asks a query of the copy of the KG: it goes to the server of the graph through GRAPH.RO_QUERY with the time, the rows come back with the graph's
// own meta (the sealed version, the change number and the time of the load, from the meta node), the audit record holds the hash of the query and the
// number of rows and neither the text nor a value; a graph that is not loaded, a KG that is copied nowhere, a query the server refuses and an answer that is too
// large are each said in a code of the catalogue.
func TestGqdACypherQueryIsReadOnTheCopyAndAuditedWithoutValues(t *testing.T) {
	// the clock is the real one: a query that the server stopped after the time it was given is a timeout by the clock
	s, f, call, seen := gqdLoadedWith(t, func(d *wiring) { d.clock = kernel.SystemClock{} })
	asked := "MATCH (n) WHERE n.praxium_name = $name RETURN n.praxium_name // " + gqdMarker
	body := `{"query":"` + asked + `","params":{"name":"` + gqdSecret + `"},"max_rows":10,"timeout_ms":2000}`
	// the graph is not loaded yet: the copy has not run
	if code, out := call("POST", "/v1/kgs/main/graph-store:query", body, ""); code != http.StatusConflict || !strings.Contains((*seen)[len(*seen)-1], "graph_not_loaded") {
		t.Fatalf("a graph that is not loaded: %d %v", code, out)
	}
	gqdRebuild(t, s, call, "key-gqd-0002")
	f.SetReader(func(graph, query string, params map[string]any) (falkorsink.FakeResult, string) {
		switch {
		case graph != "g_main":
			return falkorsink.FakeResult{}, "ERR wrong graph"
		case strings.Contains(query, "too_large"):
			rows := make([][]any, 100)
			for i := range rows {
				rows[i] = []any{strings.Repeat("x", 64<<10)}
			}
			return falkorsink.FakeResult{Columns: []string{"s"}, Rows: rows}, ""
		case strings.Contains(query, "refused"):
			return falkorsink.FakeResult{}, "ERR Invalid input 'X': expected a query"
		case strings.Contains(query, "slow"):
			time.Sleep(80 * time.Millisecond)
			return falkorsink.FakeResult{}, "ERR Query timed out"
		}
		if params["name"] != gqdSecret {
			return falkorsink.FakeResult{}, "ERR the value did not come"
		}
		return falkorsink.FakeResult{Columns: []string{"n.praxium_name"}, Rows: [][]any{{"srv-1"}, {"srv-2"}, {"srv-3"}}}, ""
	})
	code, out := call("POST", "/v1/kgs/main/graph-store:query", body, "")
	rows, _ := out["data"].([]any)
	qmeta, _ := out["meta"].(map[string]any)
	done, _ := qmeta["result_complete"].(map[string]any)
	if code != http.StatusOK || len(rows) != 3 || done["truncated"] != false || qmeta["columns"].([]any)[0] != "n.praxium_name" {
		t.Fatalf("a query: %d %v %s", code, out, s.errs())
	}
	g := out["meta"].(map[string]any)["graph"].(map[string]any)
	if g["name"] != "g_main" || g["schema_version"] != 1.0 || g["max_sensitivity"] != "open" || g["loaded_at"] == nil || g["generation"] == nil || g["applied_seq"] == nil {
		t.Fatalf("the meta of the graph: %v", g)
	}
	sent := f.ROQueries()
	if len(sent) == 0 || !strings.Contains(sent[len(sent)-1], "TIMEOUT 2000 --compact") || !strings.Contains(sent[len(sent)-1], "name=") {
		t.Fatalf("the query was sent as GRAPH.RO_QUERY with its time: %q", sent)
	}
	for _, l := range f.Log() {
		if strings.HasPrefix(l, "GRAPH.QUERY") && strings.Contains(l, gqdMarker) {
			t.Fatalf("a read went through GRAPH.QUERY: %q", l)
		}
	}
	// the rows are cut at the limit the caller asked for
	if code, out = call("POST", "/v1/kgs/main/graph-store:query", `{"query":"RETURN 1","params":{"name":"`+gqdSecret+`"},"max_rows":2}`, ""); code != http.StatusOK ||
		len(out["data"].([]any)) != 2 || out["meta"].(map[string]any)["result_complete"].(map[string]any)["truncated"] != true {
		t.Fatalf("the rows are cut: %d %v", code, out)
	}
	for _, c := range []struct {
		query  string
		status int
		code   string
		reason string
	}{
		{"MATCH (n) RETURN refused", http.StatusUnprocessableEntity, "invalid_input.query_failed", "graph_query_failed"},
		{"MATCH (n) RETURN too_large", http.StatusUnprocessableEntity, "invalid_input.query_failed", "result_too_large"},
	} {
		code, out := call("POST", "/v1/kgs/main/graph-store:query", `{"query":"`+c.query+`"}`, "")
		if code != c.status || out["code"] != c.code || out["params"].(map[string]any)["reason"] != c.reason {
			t.Errorf("%s: %d %v", c.query, code, out)
		}
	}
	if code, out = call("POST", "/v1/kgs/main/graph-store:query", `{"query":"MATCH (n) RETURN slow","timeout_ms":50}`, ""); code != http.StatusUnprocessableEntity || out["params"].(map[string]any)["reason"] != "timeout" {
		t.Errorf("a query the server stopped is a timeout: %d %v", code, out)
	}
	// a user who may not run the command: the server says so
	f.SetFault(falkorsink.FaultOn("GRAPH.RO_QUERY", "", falkorsink.FakeNoPerm("graph.ro_query")))
	if code, out = call("POST", "/v1/kgs/main/graph-store:query", `{"query":"RETURN 1"}`, ""); code != http.StatusServiceUnavailable || out["code"] != "server.unavailable" ||
		strings.Contains(jsonText(out), "NOPERM") {
		t.Errorf("a store that refuses its user is unavailable, and what it said stays in the log: %d %v", code, out)
	}
	f.SetFault(nil)

	// the audit record: one line for each run, the hash, the rows and the outcome, never the text or a value
	lines := gqdAudit(t, call)
	if len(lines) < 6 {
		t.Fatalf("every run is in the audit record: %d lines", len(lines))
	}
	var ok map[string]any
	for _, l := range lines {
		if l["outcome"] == "ok" && l["detail"].(map[string]any)["rows"] == 3.0 {
			ok = l
		}
	}
	d, _ := ok["detail"].(map[string]any)
	hash, _ := d["query_hash"].(string)
	if ok == nil || !strings.HasPrefix(hash, "sha256:") || d["channel"] != "rest" || d["graph_max_sensitivity"] != "open" || d["truncated"] != false || ok["action"] != "graph_query" {
		t.Fatalf("the line of the run: %v", ok)
	}
	// the first run of this test was refused (the graph was not loaded) and is in the record too
	var refused bool
	for _, l := range lines {
		if l["outcome"] == "refused" && l["detail"].(map[string]any)["reason"] == "graph_not_loaded" {
			refused = true
		}
	}
	if !refused {
		t.Errorf("a run that was refused is in the record: %v", lines)
	}
	raw := jsonText(lines)
	logs := s.errs()
	for _, forbidden := range []string{gqdMarker, gqdSecret, "praxium_name = $name"} {
		if strings.Contains(raw, forbidden) || strings.Contains(logs, forbidden) {
			t.Errorf("%q is in the audit record or the log", forbidden)
		}
	}

	// a KG taken off its store is copied nowhere
	if code, _ := call("PATCH", "/v1/kgs/main", `{"graph_store":null}`, ""); code != http.StatusOK {
		t.Fatalf("a KG taken off its store: %d", code)
	}
	if code, out := call("POST", "/v1/kgs/main/graph-store:query", `{"query":"RETURN 1"}`, ""); code != http.StatusConflict || !strings.Contains(jsonText(out), "kg_not_copied") {
		t.Errorf("a KG that is copied nowhere: %d %v", code, out)
	}
	if code, out := call("POST", "/v1/kgs/other/graph-store:query", `{"query":"RETURN 1"}`, ""); code != http.StatusNotFound {
		t.Errorf("a KG that is not there: %d %v", code, out)
	}
}

// [REQ-1180] [REQ-1182]
// A caller whose grade is below the sensitivity the graph holds is refused: the level of the store gates the route at once (before the graph is read), and
// the level the meta node of the graph says gates it too, so a store that was lowered after a load does not open a graph that still holds more.
func TestGqdTheGradeOfTheCallerMustReachTheSensitivityOfTheGraph(t *testing.T) {
	s, f, call, seen := gqdLoaded(t)
	gqdRebuild(t, s, call, "key-gqd-0003")
	f.SetReader(func(string, string, map[string]any) (falkorsink.FakeResult, string) {
		return falkorsink.FakeResult{Columns: []string{"x"}, Rows: [][]any{{1}}}, ""
	})
	// the store says nothing: its graphs hold open, so the caller of the open grade reads
	if code, out := call("POST", "/v1/kgs/main/graph-store:query", `{"query":"RETURN 1"}`, ""); code != http.StatusOK || out["data"].([]any)[0].([]any)[0] != 1.0 {
		t.Fatalf("an open graph is read by the open grade: %d %v", code, out)
	}
	before := len(f.ROQueries())
	// the store is raised: the answer of the change says the graphs need a reload, and the route refuses at once
	code, out := call("PATCH", "/v1/graph-stores/falkor-main", `{"max_sensitivity":"restricted"}`, "")
	if code != http.StatusOK || gsdData(out)["max_sensitivity"] != "restricted" || gsdData(out)["reload_required"] != true {
		t.Fatalf("a store is raised: %d %v", code, out)
	}
	if code, out = call("POST", "/v1/kgs/main/graph-store:query", `{"query":"RETURN 1"}`, ""); code != http.StatusForbidden || out["code"] != "permission.not_in_scope" ||
		out["params"].(map[string]any)["reason"] != "graph_sensitivity" {
		t.Fatalf("a caller below the level of the store: %d %v", code, out)
	}
	if len(f.ROQueries()) != before {
		t.Errorf("the graph was asked for a caller that is refused: %v", f.ROQueries()[before:])
	}
	if lines := gqdAudit(t, call); len(lines) == 0 || lines[0]["outcome"] != "denied" || lines[0]["detail"].(map[string]any)["reason"] != "grade_below_graph" {
		t.Errorf("a refusal for the grade is in the record: %v", lines)
	}
	// the MCP tool is gated the same way
	res := s.viewer(t).mcpToolCall(t, "kg_cypher", map[string]any{"query": "RETURN 1"})
	if res["isError"] != true || !strings.Contains(jsonText(res), "permission.not_in_scope") {
		t.Errorf("the tool is gated the same: %v", res)
	}
	// the graph is loaded again under the raised level, and then the store is lowered: the meta node of the graph still says restricted, which gates the call
	gqdRebuild(t, s, call, "key-gqd-0006")
	if code, out = call("PATCH", "/v1/graph-stores/falkor-main", `{"max_sensitivity":"open"}`, ""); code != http.StatusOK || gsdData(out)["reload_required"] != true {
		t.Fatalf("a store is lowered: %d %v", code, out)
	}
	before = len(f.ROQueries())
	if code, out = call("POST", "/v1/kgs/main/graph-store:query", `{"query":"RETURN 1"}`, ""); code != http.StatusForbidden || out["params"].(map[string]any)["graph_max_sensitivity"] != "restricted" {
		t.Fatalf("a graph that still holds more than its store says: %d %v", code, out)
	}
	for _, q := range f.ROQueries()[before:] {
		if strings.Contains(q, "RETURN 1") {
			t.Errorf("the query was run on a graph the caller may not read: %q", q)
		}
	}
	_ = seen
}

// [REQ-1183]
// The tool of MCP runs the same query through the same desk, on the channel of an agent, and its run is in the audit record with the channel mcp.
func TestGqdTheToolOfMCPRunsTheQueryOnTheSameDesk(t *testing.T) {
	s, f, call, _ := gqdLoaded(t)
	gqdRebuild(t, s, call, "key-gqd-0004")
	f.SetReader(func(_, query string, params map[string]any) (falkorsink.FakeResult, string) {
		if params["n"] != int64(2) {
			return falkorsink.FakeResult{}, "ERR the number did not come as an integer"
		}
		return falkorsink.FakeResult{Columns: []string{"x"}, Rows: [][]any{{1}, {2}}}, ""
	})
	res := s.viewer(t).mcpToolCall(t, "kg_cypher", map[string]any{"query": "RETURN $n", "params": map[string]any{"n": 2}})
	if res["isError"] == true {
		t.Fatalf("the tool: %v", res)
	}
	sc, _ := res["structuredContent"].(map[string]any)
	meta, rows := sc["meta"].(map[string]any), sc["data"].([]any)
	if len(rows) != 2 || meta["columns"].([]any)[0] != "x" || meta["graph"] != "g_main" || meta["applied_seq"] == nil || meta["loaded_at"] == nil || meta["schema_version"] != 1.0 {
		t.Fatalf("the answer of the tool: %v", sc)
	}
	var mcp bool
	for _, l := range gqdAudit(t, call) {
		if l["detail"].(map[string]any)["channel"] == "mcp" && l["outcome"] == "ok" {
			mcp = true
		}
	}
	if !mcp {
		t.Error("the run of the tool is in the audit record with its channel")
	}
}

// [REQ-1182]
// The calls of an account to the route are counted against the limits (the same numbers as those of /mcp, counted apart): over the limit, the call is refused
// at once with the code and the seconds to wait, and the graph is not asked.
func TestGqdTheCallsToTheRouteAreLimitedPerAccount(t *testing.T) {
	s, f, call, _ := gqdLoaded(t, "-mcp-calls-per-minute", "3")
	gqdRebuild(t, s, call, "key-gqd-0005")
	f.SetReader(func(string, string, map[string]any) (falkorsink.FakeResult, string) {
		return falkorsink.FakeResult{Columns: []string{"x"}, Rows: [][]any{{1}}}, ""
	})
	for i := 0; i < 3; i++ {
		if code, out := call("POST", "/v1/kgs/main/graph-store:query", `{"query":"RETURN 1"}`, ""); code != http.StatusOK {
			t.Fatalf("call %d: %d %v", i, code, out)
		}
	}
	before := len(f.ROQueries())
	if code, out := call("POST", "/v1/kgs/main/graph-store:query", `{"query":"RETURN 1"}`, ""); code != http.StatusTooManyRequests || out["code"] != "rate_limited.requests" {
		t.Fatalf("over the limit: %d %v", code, out)
	}
	if len(f.ROQueries()) != before {
		t.Error("the graph was asked for a call over the limit")
	}
}
