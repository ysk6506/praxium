package mcpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/query"
)

func someReached() []query.ReachItem {
	return []query.ReachItem{
		{ObjectID: "ob_a", ObjectType: "Rack", DisplayName: "rack‮-a", Depth: 1}, {ObjectID: "ob_b", ObjectType: "Rack", DisplayName: "rack-b", Depth: 2}}
}

// [REQ-596] [REQ-589] kg_reachable gives the objects reached with their depth, takes the link types and the budget as the graph function does, and the
// problems of the executor reach the caller as the codes of the catalogue.
func TestReachableAnswersAndRefuses(t *testing.T) {
	w := newReadWorld(t)
	w.reads.reached = someReached()
	rg := readRig(t, w)
	sc, isErr, text := callTool(t, rg, "kg_reachable", map[string]any{"object_id": "ob_start", "link_types": []string{"runs_on"}, "direction": "in", "max_depth": 3, "max_nodes": 500})
	if isErr {
		t.Fatalf("%s", text)
	}
	items, _ := sc["data"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["display_name"] != "rack-a" || items[1].(map[string]any)["depth"] != float64(2) {
		t.Errorf("items %v", items)
	}
	if got := w.reads.reach[0]; got.ObjectID != "ob_start" || got.Direction != "in" || got.MaxDepth != 3 || got.MaxNodes != 500 || got.KG != "main" || got.LinkTypes[0] != "runs_on" {
		t.Errorf("asked %+v", got)
	}
	if who := w.reads.who[0]; !who.Agent {
		t.Errorf("a tool reads on the channel of an agent: %+v", who)
	}
	if meta := sc["meta"].(map[string]any); meta["change_seq"] != float64(41) || meta["returned"] != float64(2) || sc["next"] != reachNextWhole {
		t.Errorf("meta %v", meta)
	}
	for name, args := range map[string]map[string]any{
		"no object":     {"link_types": []string{"runs_on"}},
		"no link types": {"object_id": "x"},
		"depth zero":    {"object_id": "x", "link_types": []string{"a"}, "max_depth": 0},
		"unknown":       {"object_id": "x", "link_types": []string{"a"}, "sql": "SELECT 1"},
	} {
		want := "invalid_input.field"
		if name == "no object" || name == "no link types" {
			want = "invalid_input.field_required" // the code the REST route says for a field that is not there
		}
		if _, isErr, text = callTool(t, rg, "kg_reachable", args); !isErr || errorCode(t, text) != want {
			t.Errorf("%s: %v %s", name, isErr, text)
		}
	}
	w.reads.problem = &kgread.QueryRefused{Reason: "budget", Message: "the graph function visited more nodes than its budget"}
	if sc, isErr, text = callTool(t, rg, "kg_reachable", map[string]any{"object_id": "x", "link_types": []string{"a"}}); !isErr || sc != nil || errorCode(t, text) != "invalid_input.query_failed" {
		t.Errorf("the budget: %v %s", isErr, text)
	}
	// without queries the tool says so
	if _, isErr, text = callTool(t, newRig(t), "kg_reachable", map[string]any{"object_id": "x", "link_types": []string{"a"}}); !isErr || errorCode(t, text) != "server.unavailable" {
		t.Errorf("no graph: %v %s", isErr, text)
	}
}

// fakeQueries keeps saved queries as tools.
type fakeQueries struct {
	tools []QueryTool
	runs  []QueryRun
	ans   QueryAnswer
	p     *kgread.Problem
}

func (f *fakeQueries) QueryTools(context.Context) ([]QueryTool, error) { return f.tools, nil }
func (f *fakeQueries) QueryTool(_ context.Context, name string) (QueryTool, bool, error) {
	for _, q := range f.tools {
		if q.Name == name {
			return q, true, nil
		}
	}
	return QueryTool{}, false, nil
}
func (f *fakeQueries) RunQuery(_ context.Context, _ access.Subject, c QueryRun) (QueryAnswer, *kgread.Problem) {
	f.runs = append(f.runs, c)
	return f.ans, f.p
}

func rackQuery() QueryTool {
	return QueryTool{ID: "servers-in-rack", Name: "q_servers_in_rack", Description: "Lists the servers in a rack. (written by a person)",
		Params: []QueryParam{
			{Name: "rack_name", Type: "string", Description: "Name of the rack, such as rack-a-01", Required: true},
			{Name: "state", Type: "string", Default: "down", Values: []any{"up", "down"}},
			{Name: "since", Type: "timestamp"}, {Name: "limit_count", Type: "integer", Required: true, Default: 10.0}},
		Columns: []QueryColumn{{Name: "name", Type: "text"}, {Name: "cores", Type: "int4"}}}
}

// [REQ-597] [REQ-598] A saved query offered to MCP is a tool: the name from the id, the description as it was written, the input from the params and the output
// from the columns. The list is the same, byte for byte, for every caller and every time, and with no saved query it is the tools of the contract file.
func TestSavedQueriesAreTools(t *testing.T) {
	fq := &fakeQueries{tools: []QueryTool{rackQuery()}, ans: QueryAnswer{Columns: []QueryColumn{{Name: "name", Type: "text"}, {Name: "cores", Type: "int4"}},
		Rows: [][]any{{"srv-1", 64.0}, {"srv-2", 32.0}}, Generation: 2, ChangeSeq: 9}}
	rg := newRig(t, func(c *Config) { c.Queries = fq })
	list := func(token string) string {
		r := rg.do(modernCall(t, token, "tools/list", nil))
		if r.status != 200 {
			t.Fatalf("%d %s", r.status, r.body)
		}
		return string(r.body)
	}
	first := list(tokViewer)
	if list(tokService) != first || list(tokViewer) != first {
		t.Error("the list differs between callers or between calls")
	}
	var tool map[string]any
	for _, x := range rg.do(modernCall(t, tokViewer, "tools/list", nil)).result(t)["tools"].([]any) {
		if x.(map[string]any)["name"] == "q_servers_in_rack" {
			tool = x.(map[string]any)
		}
	}
	if tool == nil || tool["description"] != "Lists the servers in a rack. (written by a person)" {
		t.Fatalf("tool %v", tool)
	}
	in := tool["inputSchema"].(map[string]any)
	props := in["properties"].(map[string]any)
	rack := props["rack_name"].(map[string]any)
	since := props["since"].(map[string]any)
	state := props["state"].(map[string]any)
	if rack["type"] != "string" || rack["description"] != "Name of the rack, such as rack-a-01" || since["format"] != "date-time" || state["default"] != "down" ||
		len(state["enum"].([]any)) != 2 || props["kg"] == nil || props["detail"] == nil || in["additionalProperties"] != false {
		t.Errorf("input %v", in)
	}
	if req := in["required"].([]any); len(req) != 1 || req[0] != "rack_name" {
		t.Errorf("required %v (a param with a default is not required)", req)
	}
	// ADR-0253 decision 5: the rows are the data (lists of cells), the columns are in meta
	outProps := tool["outputSchema"].(map[string]any)["properties"].(map[string]any)
	rows := outProps["data"].(map[string]any)
	cells := rows["items"].(map[string]any)["prefixItems"].([]any)
	if rows["type"] != "array" || len(cells) != 2 || cells[1].(map[string]any)["type"].([]any)[0] != "integer" {
		t.Errorf("output cells %v", cells)
	}
	if cols := outProps["meta"].(map[string]any)["properties"].(map[string]any)["columns"].(map[string]any)["prefixItems"].([]any); cols[0].(map[string]any)["properties"].(map[string]any)["name"].(map[string]any)["const"] != "name" {
		t.Errorf("output columns %v", cols)
	}
	if tool["annotations"].(map[string]any)["readOnlyHint"] != true {
		t.Errorf("annotations %v", tool["annotations"])
	}
	// the call: the values go to the port as written, and the answer is meta, next, data
	sc, isErr, text := callTool(t, rg, "q_servers_in_rack", map[string]any{"rack_name": "rack-a-01", "limit_count": 5, "detail": "full"})
	if isErr {
		t.Fatalf("%s", text)
	}
	if len(fq.runs) != 1 || fq.runs[0].ID != "servers-in-rack" || fq.runs[0].KG != "main" || fq.runs[0].Params["rack_name"] != "rack-a-01" || fq.runs[0].Params["limit_count"] != 5.0 {
		t.Errorf("runs %+v", fq.runs)
	}
	meta := sc["meta"].(map[string]any)
	if cols, _ := meta["columns"].([]any); len(dataItems(t, sc)) != 2 || len(cols) != 2 || meta["truncated"] != false || meta["result_complete"] != true || meta["next_cursor"] != nil ||
		meta["elapsed_ms"] == nil || meta["returned"] != float64(2) || meta["change_seq"] != float64(9) || meta["generation"] != float64(2) || sc["next"] != savedNextWhole {
		t.Errorf("answer %v", sc)
	}
	// a name that is no param is refused by name; a refusal of the port is its code
	if _, isErr, text = callTool(t, rg, "q_servers_in_rack", map[string]any{"rack_name": "x", "sql": "SELECT 1"}); !isErr || errorCode(t, text) != "invalid_input.field" {
		t.Errorf("an unknown argument: %v %s", isErr, text)
	} else if strings.Contains(text, `"message":"unknown_field"`) || !strings.Contains(text, "not accepted here") {
		t.Errorf("the message of an unknown argument is a sentence, not a bare code: %s", text)
	}
	fq.p = &kgread.Problem{Code: "conflict.state_not_allowed", Params: map[string]any{"reason": "saved_query_broken"}}
	if _, isErr, text = callTool(t, rg, "q_servers_in_rack", map[string]any{"rack_name": "x"}); !isErr || errorCode(t, text) != "conflict.state_not_allowed" {
		t.Errorf("a broken query: %v %s", isErr, text)
	}
	// a name of no tool names the tools there are, the saved ones too
	r := rg.do(modernCall(t, tokViewer, "tools/call", map[string]any{"name": "q_nothing"}))
	if names := r.rpc(t)["error"].(map[string]any)["data"].(map[string]any)["tools"].([]any); !strings.Contains(jsonOf(t, names), "q_servers_in_rack") {
		t.Errorf("names %v", names)
	}
	// with no saved query the list is the list of the tools of the registry
	fq.tools = nil
	if strings.Contains(list(tokViewer), "q_servers_in_rack") {
		t.Error("a saved query that is gone is still listed")
	}
}

// [REQ-598] [REQ-599] [REQ-543] No tool of the interface takes the text of a query, a token or a secret: not in the contract file, not in a tool made of a saved
// query. A saved query's own params are values, never text of SQL.
func TestNoToolTakesSQLOrATokenAsAnArgument(t *testing.T) {
	forbidden := []string{"sql", "statement", "token", "authorization", "password", "secret", "credential", "bearer", "api_key"}
	check := func(name string, schema json.RawMessage) {
		var s struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(schema, &s); err != nil {
			t.Fatal(err)
		}
		for prop := range s.Properties {
			for _, f := range forbidden {
				if strings.Contains(strings.ToLower(prop), f) {
					t.Errorf("tool %s takes %q", name, prop)
				}
			}
		}
	}
	for _, tool := range DefaultRegistry(ToolDeps{}).List(KindKGRead) {
		check(tool.Name, tool.Input)
	}
	check("a saved query", SavedTool(ToolDeps{}, rackQuery()).Input)
}

// [REQ-513] [REQ-519] The limits of an account: the calls at the same time, the calls in a minute, and the objects read in an hour. A call over a limit is
// answered at once with the code and the seconds to wait; the limit is of the account; kg_whoami says what the limits are.
func TestAccountLimitsAnswerAtOnce(t *testing.T) {
	w := newReadWorld(t)
	w.reads.reached, w.reads.gate = someReached(), make(chan struct{})
	g := w.reads
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	limits := kgread.NewAccountLimits(kgread.LimitSettings{Concurrent: 1, PerMinute: 3, ObjectsPerHour: 3}, clock)
	rg := readRig(t, w, func(c *Config) { c.Limits = limits })
	reach := map[string]any{"object_id": "x", "link_types": []string{"a"}}
	done := make(chan struct{})
	go func() { callTool(t, rg, "kg_reachable", reach); close(done) }()
	for i := 0; ; i++ {
		if g.asked() == 1 {
			break
		}
		if i > 1000 {
			t.Fatal("the first call did not start")
		}
		time.Sleep(time.Millisecond)
	}
	// a second call of the same account at the same time is not made to wait
	if _, isErr, text := callTool(t, rg, "kg_reachable", reach); !isErr || errorCode(t, text) != "rate_limited.concurrency" || !strings.Contains(text, "retry_after_seconds") {
		t.Errorf("concurrency: %v %s", isErr, text)
	}
	close(w.reads.gate)
	<-done
	// the first call read 2 objects; the second read 2 more, which is over 3: the account has read its share of the hour
	if _, isErr, _ := callTool(t, rg, "kg_reachable", reach); isErr {
		t.Error("the second call is within the limits")
	}
	if _, isErr, text := callTool(t, rg, "kg_reachable", reach); !isErr || errorCode(t, text) != "rate_limited.compute_budget" {
		t.Errorf("objects: %v %s", isErr, text)
	}
	clock.Advance(time.Hour + time.Second)
	if _, isErr, text := callTool(t, rg, "kg_reachable", reach); isErr {
		t.Errorf("after an hour: %s", text)
	}
	sc, _, _ := callTool(t, rg, "kg_whoami", nil)
	lim := sc["data"].(map[string]any)["limits"].(map[string]any)
	if lim["enforced"] != true || lim["concurrent_calls"] != float64(1) || lim["calls_per_minute"] != float64(3) || lim["objects_read_per_hour"] != float64(3) {
		t.Errorf("limits %v", lim)
	}
	// calls of the minute: after the hour the call of reach and the whoami above are two starts; one more is the third, and the fourth is over
	if _, isErr, text := callTool(t, rg, "kg_whoami", nil); isErr {
		t.Errorf("the third call of the minute: %s", text)
	}
	if _, isErr, text := callTool(t, rg, "kg_whoami", nil); !isErr || errorCode(t, text) != "rate_limited.requests" {
		t.Errorf("requests: %v %s", isErr, text)
	}
	// another account has its own share
	if r := rg.do(modernCall(t, tokViewer, "tools/call", map[string]any{"name": "kg_whoami"})); r.result(t)["isError"] == true {
		t.Error("the limit of one account is not the limit of another")
	}
}
