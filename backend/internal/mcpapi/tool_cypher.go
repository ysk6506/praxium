package mcpapi

import (
	"context"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// kg_cypher (ADR-0207): a query of Cypher that only reads, on the copy of the KG in FalkorDB. The copy has no access control of the KG, so the caller must read
// the whole KG and have a grade at least the highest sensitivity the graph holds; the port judges that, runs the query through GRAPH.RO_QUERY with a time and
// a limit of rows, and writes the audit line (the hash of the query and the number of rows, never the text or a value). The description is a fixed text.

const cypherDescription = "Run a read-only Cypher query on the FalkorDB copy of the KG. Put values in params ($name), never in the query text. " +
	"The graph is a copy, as old as meta.applied_seq; its shape is a public contract (nodes by type name with praxium_id and praxium_name, links by link type name)."

const (
	cypherNextWhole = "This is the whole answer of the query."
	cypherNextCut   = "The answer was cut at the limit of rows. Narrow the query (RETURN fewer values, add LIMIT) or ask for fewer max_rows."
	// cypherMaxRows and cypherMaxMS are what an agent may ask: less than the REST route gives a person.
	cypherMaxRows = maxSavedRows
	cypherMaxMS   = 10000
)

const cypherInput = `{"type":"object","properties":{` + kgProps + `,` +
	`"query":{"type":"string","minLength":1,"maxLength":8192,"description":"One Cypher query that reads (MATCH ... RETURN ...). Not starting with CYPHER."},` +
	`"params":{"type":"object","description":"The values of $name in the query. A number with no point and no exponent is an integer, any other number a float."},` +
	`"max_rows":{"type":"integer","minimum":1,"maximum":200,"description":"The rows at most. Default 200."},` +
	`"timeout_ms":{"type":"integer","minimum":1,"maximum":10000,"description":"The time FalkorDB may work on the query. Default 5000."}` +
	`},"required":["query"],"additionalProperties":false}`

// The data of kg_cypher is the rows, as REST gives them (ADR-0253 decision 5): each row is a list of values in the order of meta.columns; whether the rows were
// cut, the copy they were read on and how long the query ran are in meta.
const cypherMetaSchema = `{"type":"object","properties":{"kg":{"type":"string"},"graph":{"type":"string"},"columns":{"type":"array","items":{"type":"string"}},` +
	`"elapsed_ms":{"type":"integer"},"next_cursor":{"type":["string","null"]},"kg_version_id":{"type":["string","null"]},"applied_seq":{"type":"integer"},` +
	`"generation":{"type":"integer"},"loaded_at":{"type":["string","null"]},"schema_version":{"type":"integer"},"max_sensitivity":{"type":"string"},` +
	`"result_complete":{"type":"boolean"},"truncated":{"type":"boolean"},"returned":{"type":"integer"},"values_truncated":{"type":"boolean"}},` +
	`"required":["kg","graph","columns","kg_version_id","applied_seq","generation","loaded_at","schema_version","max_sensitivity","result_complete","truncated","returned","next_cursor","values_truncated"],"additionalProperties":false}`

const cypherDataSchema = `{"type":"array","items":{"type":"array","items":{}}}`

const cypherOutput = `{"type":"object","properties":{"meta":` + cypherMetaSchema + `,"next":{"type":"string"},"data":` + cypherDataSchema + `},"required":["meta","next","data"],"additionalProperties":false}`

type cypherMeta struct {
	KG              string  `json:"kg"`
	Graph           string  `json:"graph"`
	Columns         any     `json:"columns"`
	ElapsedMS       *int64  `json:"elapsed_ms,omitempty"`
	NextCursor      *string `json:"next_cursor"`
	KGVersionID     *string `json:"kg_version_id"`
	AppliedSeq      int64   `json:"applied_seq"`
	Generation      int64   `json:"generation"`
	LoadedAt        *string `json:"loaded_at"`
	SchemaVersion   int64   `json:"schema_version"`
	MaxSensitivity  string  `json:"max_sensitivity"`
	ResultComplete  bool    `json:"result_complete"`
	Truncated       bool    `json:"truncated"`
	Returned        int     `json:"returned"`
	ValuesTruncated bool    `json:"values_truncated"`
}

// CypherTool is kg_cypher. It is always in the list: a server that keeps no copy answers server.feature_disabled.
func CypherTool(deps ToolDeps) Tool {
	return Tool{Name: "kg_cypher", Description: cypherDescription, Kind: KindKGRead, Input: json.RawMessage(cypherInput), Output: json.RawMessage(cypherOutput),
		Run: func(ctx context.Context, c Call) Result { return runCypher(ctx, deps, c) }}
}

func optionalText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func runCypher(ctx context.Context, deps ToolDeps, c Call) Result {
	obj, p := argsOf(c.Args, "query", "params", "max_rows", "timeout_ms")
	if p != nil {
		return Result{Problem: p}
	}
	kg, full, p := kgAndDetail(obj)
	if p != nil {
		return Result{Problem: p}
	}
	read := ReadNote{KG: kg}
	req, p := cypherRequest(c, obj, kg)
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	if deps.Cypher == nil {
		return Result{Problem: kgread.FeatureOff("graph_query", "", "postgres"), Read: read}
	}
	svc, p := deps.service()
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	grade, p := svc.CypherGrade(ctx, c.Subject, kg)
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	req.Grade = grade
	ans, p := deps.Cypher.Cypher(ctx, req)
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	return cypherResult(ans, kg, full, deps.maxBytes(), read)
}

// cypherRequest reads the arguments of the call into a request that is checked and within what an agent may ask.
func cypherRequest(c Call, obj map[string]json.RawMessage, kg string) (kgread.CypherRequest, *kgread.Problem) {
	var none kgread.CypherRequest
	if p := wholeNumbers(obj, "max_rows", "timeout_ms"); p != nil {
		return none, p
	}
	var in struct {
		Query     string `json:"query"`
		MaxRows   int    `json:"max_rows"`
		TimeoutMS int    `json:"timeout_ms"`
	}
	raw, _ := json.Marshal(obj)
	if err := json.Unmarshal(raw, &in); err != nil {
		return none, fieldProblem("", "invalid_input.field_format", map[string]any{"expected": "an object of the arguments of the tool"})
	}
	params, p := kgread.CypherParams(obj["params"])
	if p != nil {
		return none, p
	}
	req := kgread.CypherRequest{Subject: c.Subject, KG: kg, Query: in.Query, Params: params, MaxRows: in.MaxRows, TimeoutMS: in.TimeoutMS, Trace: c.Trace, Channel: kgread.CypherMCP}
	if p := req.Normalize(); p != nil {
		return none, p
	}
	if req.MaxRows > cypherMaxRows || req.TimeoutMS > cypherMaxMS {
		return none, fieldProblem("/max_rows", "invalid_input.field_format", map[string]any{"expected": "at most 200 rows and 10000 ms through MCP"})
	}
	return req, nil
}

// cypherResult is the answer of the tool: the rows within the limits, and the meta that says how old the copy is.
func cypherResult(ans kgread.CypherAnswer, kg string, full bool, maxBytes int, read ReadNote) Result {
	rows, cut := cypherRows(ans, maxBytes)
	cols := ans.Columns
	if cols == nil {
		cols = []string{}
	}
	safe, valuesCut, err := safeData(rows)
	var safeCols any
	if err == nil {
		var colsCut bool
		safeCols, colsCut, err = safeData(cols)
		valuesCut = valuesCut || colsCut
	}
	if err != nil {
		return Result{Problem: &kgread.Problem{Code: "server.internal"}, Read: read}
	}
	next := cypherNextWhole
	if cut {
		next = cypherNextCut
	}
	g := ans.Graph
	read.Count, read.Truncated = len(rows), cut
	meta := cypherMeta{KG: kg, Graph: g.Name, Columns: safeCols, KGVersionID: optionalText(g.KGVersionID), AppliedSeq: g.AppliedSeq, Generation: g.Generation,
		LoadedAt: optionalText(g.LoadedAt), SchemaVersion: g.SchemaVersion, MaxSensitivity: g.MaxSensitivity, ResultComplete: !cut, Truncated: cut, Returned: len(rows),
		ValuesTruncated: valuesCut}
	if full {
		ms := ans.ElapsedMS
		meta.ElapsedMS = &ms
	}
	return Result{Structured: envelope{Meta: meta, Next: next, Data: safe}, Read: read}
}

// cypherRows keeps the rows of the answer within the limits, the first rows first.
func cypherRows(ans kgread.CypherAnswer, maxBytes int) ([][]any, bool) {
	rows := ans.Rows
	if rows == nil {
		rows = [][]any{}
	}
	cut := ans.Truncated
	for len(rows) > 1 && (len(rows) > cypherMaxRows || sizeOf(rows) > maxBytes) {
		rows, cut = rows[:len(rows)/2], true
	}
	return rows, cut
}
