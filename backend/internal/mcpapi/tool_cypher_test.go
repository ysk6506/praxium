package mcpapi

import (
	"context"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// kg_cypher (ADR-0207): the tool takes the text of a query of Cypher, which is no SQL; the copy it reads has no access control of the KG, so the port is given the
// grade of the caller. Every name here starts with cyph.

type cyphDesk struct {
	calls []kgread.CypherRequest
	ans   kgread.CypherAnswer
	p     *kgread.Problem
}

func (d *cyphDesk) Cypher(_ context.Context, req kgread.CypherRequest) (kgread.CypherAnswer, *kgread.Problem) {
	d.calls = append(d.calls, req)
	return d.ans, d.p
}

func cyphAnswer(rows int) kgread.CypherAnswer {
	a := kgread.CypherAnswer{Columns: []string{"n.praxium_name"}, ElapsedMS: 4,
		Graph: kgread.CypherGraph{Name: "praxium_main", KGVersionID: "v-0123456789abcdef", AppliedSeq: 41, Generation: 2, LoadedAt: "2030-01-02T03:04:05Z", SchemaVersion: 1, MaxSensitivity: "open"}}
	for i := 0; i < rows; i++ {
		a.Rows = append(a.Rows, []any{"srv-" + itoa(i)})
	}
	return a
}

// The tool answers meta, next and data in that order; the meta says which graph, which sealed version and change number, when it was loaded; the desk is given the
// grade of the caller, the channel and the parameters typed; detail full adds the time.
//
// [REQ-1183]
func TestCyphAnswersWithTheGraphItWasReadFrom(t *testing.T) {
	desk := &cyphDesk{ans: cyphAnswer(2)}
	w := newReadWorld(t)
	rg := readRig(t, w, func(c *Config) { c.Cypher = desk })
	sc, isErr, text := callTool(t, rg, "kg_cypher", map[string]any{"query": "MATCH (n) WHERE n.v = $v AND n.f = $f RETURN n.praxium_name", "params": map[string]any{"v": 2, "f": 2.5}, "detail": "full"})
	if isErr {
		t.Fatalf("%s", text)
	}
	if i, j, k := strings.Index(text, `"meta"`), strings.Index(text, `"next"`), strings.Index(text, `"data"`); !(0 < i && i < j && j < k) {
		t.Errorf("the order of meta, next, data: %d %d %d", i, j, k)
	}
	meta, _ := sc["meta"].(map[string]any)
	// ADR-0253: the rows are the data, as REST gives them; the columns, the time and whether the rows were cut are in meta
	rows, _ := sc["data"].([]any)
	if meta["kg_version_id"] != "v-0123456789abcdef" || meta["applied_seq"] != 41.0 || meta["loaded_at"] != "2030-01-02T03:04:05Z" || meta["graph"] != "praxium_main" ||
		meta["returned"] != 2.0 || meta["result_complete"] != true || meta["max_sensitivity"] != "open" || meta["kg"] == "main" || meta["kg_alias"] != "main" {
		t.Errorf("meta %v", meta)
	}
	if cols, _ := meta["columns"].([]any); len(rows) != 2 || len(cols) != 1 || cols[0] != "n.praxium_name" || meta["elapsed_ms"] != 4.0 || meta["truncated"] != false ||
		meta["next_cursor"] != nil || sc["next"] != cypherNextWhole {
		t.Errorf("data %v meta %v next %v", rows, meta, sc["next"])
	}
	if len(desk.calls) != 1 {
		t.Fatalf("the desk was asked %d times", len(desk.calls))
	}
	c := desk.calls[0]
	if c.Channel != kgread.CypherMCP || c.Grade != model.SensitivityOpen || c.KG != "main" || c.Params["v"] != int64(2) || c.Params["f"] != 2.5 ||
		c.MaxRows != kgread.CypherDefaultRows || c.TimeoutMS != kgread.CypherDefaultTimeoutMS || c.Subject.ID == "" {
		t.Errorf("the call %+v", c)
	}
	_, _, brief := callTool(t, rg, "kg_cypher", map[string]any{"query": "RETURN 1"})
	// ADR-0253: the time of the query is in meta whatever the detail is, as REST gives it
	if !strings.Contains(brief, "elapsed_ms") {
		t.Error("meta has the time of the query in brief too")
	}
}

// A call is refused before the desk is asked when its arguments are wrong, and through MCP an agent asks for at most 200 rows and 10 seconds; the problems of the
// desk reach the caller as the codes of the catalogue; a server with no desk says so.
//
// [REQ-1183]
func TestCyphRefusesWhatIsWrongAndPassesTheRefusalsOfTheDesk(t *testing.T) {
	desk := &cyphDesk{ans: cyphAnswer(1)}
	w := newReadWorld(t)
	rg := readRig(t, w, func(c *Config) { c.Cypher = desk })
	for name, args := range map[string]map[string]any{
		"no query":        {},
		"empty query":     {"query": "  "},
		"sql":             {"query": "RETURN 1", "sql": "SELECT 1"},
		"too many rows":   {"query": "RETURN 1", "max_rows": 201},
		"too long":        {"query": "RETURN 1", "timeout_ms": 10001},
		"zero rows":       {"query": "RETURN 1", "max_rows": 0},
		"params a list":   {"query": "RETURN 1", "params": []any{1}},
		"a bad name":      {"query": "RETURN 1", "params": map[string]any{"Bad Name": 1}},
		"cypher prefixed": {"query": "CYPHER a=1 RETURN $a"},
	} {
		if _, isErr, text := callTool(t, rg, "kg_cypher", args); !isErr || !strings.HasPrefix(errorCode(t, text), "invalid_input.field") {
			t.Errorf("%s: %v %s", name, isErr, text)
		}
	}
	if len(desk.calls) != 0 {
		t.Errorf("the desk was asked for a call that is wrong: %d", len(desk.calls))
	}
	for _, code := range []string{"permission.not_in_scope", "conflict.state_not_allowed", "invalid_input.query_failed", "rate_limited.requests", "server.unavailable"} {
		desk.p = &kgread.Problem{Code: code, Params: map[string]any{"reason": "x"}}
		if sc, isErr, text := callTool(t, rg, "kg_cypher", map[string]any{"query": "RETURN 1"}); !isErr || sc != nil || errorCode(t, text) != code {
			t.Errorf("%s: %v %s", code, isErr, text)
		}
	}
	if _, isErr, text := callTool(t, readRig(t, w), "kg_cypher", map[string]any{"query": "RETURN 1"}); !isErr || errorCode(t, text) != "server.feature_disabled" {
		t.Errorf("no desk: %v %s", isErr, text)
	}
}

// An answer is cut at 200 rows and by size, and says so; the tool is in the list of every caller (a server with no desk lists it too).
//
// [REQ-1183]
func TestCyphCutsALongAnswerAndIsAlwaysListed(t *testing.T) {
	desk := &cyphDesk{ans: cyphAnswer(300)}
	w := newReadWorld(t)
	rg := readRig(t, w, func(c *Config) { c.Cypher = desk })
	sc, isErr, text := callTool(t, rg, "kg_cypher", map[string]any{"query": "MATCH (n) RETURN n.praxium_name", "max_rows": 200})
	if isErr {
		t.Fatal(text)
	}
	meta, rows := sc["meta"].(map[string]any), sc["data"].([]any)
	if len(rows) > 200 || meta["truncated"] != true || meta["result_complete"] != false || meta["returned"] != float64(len(rows)) || sc["next"] != cypherNextCut {
		t.Errorf("%d rows, meta %v", len(rows), meta)
	}
	names := toolNames(t, newRig(t).do(modernCall(t, tokViewer, "tools/list", nil)).result(t))
	if !strings.Contains(strings.Join(names, ","), "kg_cypher") {
		t.Errorf("the tool is not listed: %v", names)
	}
}

// The tool takes no SQL and no word of a secret: it is a query of Cypher, named so.
//
// [REQ-1183] [REQ-599]
func TestCyphTakesNoSQLAndNoSecret(t *testing.T) {
	in := strings.ToLower(cypherInput)
	for _, bad := range []string{`"sql"`, `"statement"`, `"token"`, `"password"`, `"secret"`, `"authorization"`} {
		if strings.Contains(in, bad) {
			t.Errorf("the tool takes %s", bad)
		}
	}
	if !strings.Contains(cypherDescription, "read-only Cypher") {
		t.Error("the description says what the tool runs")
	}
}
