package mcpapi

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The tools made of saved queries (REQ-597, saved-queries.md 6): one tool for each saved query that is offered to MCP. The name comes from the id, the
// description is what the person wrote, the input comes from the params and the output from the columns noted when the query was saved. The
// tools are not in the registry: the list is read from the saved queries at each tools/list, and it changes only when a definition does, with the
// same bytes every time the definitions are the same (REQ-598).

const (
	savedNextWhole = "This is the whole answer of the query."
	savedNextCut   = "The answer was cut at the limit of rows. Narrow the call with the arguments of the tool."
	maxSavedRows   = 200
)

// savedMeta is the meta of the answer of a saved query, with the keys the other tools of the interface have for the same things: where the rows were read (kg,
// generation, change_seq: REST's as_of made short), whether they are whole (result_complete, truncated, returned, next_cursor: none, as the rows of a tool are
// at most one page), and the columns of the rows (ADR-0253 decision 5: the rows are the data, the columns are in meta).
type savedMeta struct {
	kgName
	Generation      int64   `json:"generation"`
	ChangeSeq       int64   `json:"change_seq"`
	Columns         any     `json:"columns"`
	ElapsedMS       int64   `json:"elapsed_ms"`
	ResultComplete  bool    `json:"result_complete"`
	Truncated       bool    `json:"truncated"`
	Returned        int     `json:"returned"`
	NextCursor      *string `json:"next_cursor"`
	ValuesTruncated bool    `json:"values_truncated"`
}

// paramSchema is the schema of the value of a param.
func paramSchema(p QueryParam) map[string]any {
	s := map[string]any{}
	switch p.Type {
	case "string":
		s["type"] = "string"
	case "integer":
		s["type"] = "integer"
	case "number":
		s["type"] = "number"
	case "boolean":
		s["type"] = "boolean"
	case "timestamp":
		s["type"], s["format"] = "string", "date-time"
	}
	if p.Description != "" {
		s["description"] = p.Description
	}
	if p.Default != nil {
		s["default"] = p.Default
	}
	if len(p.Values) > 0 {
		s["enum"] = p.Values
	}
	return s
}

// columnSchema is the schema of one cell of a column by the type the database gave it. A cell may always be empty (null).
func columnSchema(t string) map[string]any {
	switch t {
	case "text", "varchar", "bpchar", "name", "uuid", "timestamptz", "timestamp", "date", "time", "timetz", "interval", "citext":
		return map[string]any{"type": []string{"string", "null"}}
	case "int2", "int4", "int8", "oid":
		return map[string]any{"type": []string{"integer", "null"}}
	case "float4", "float8":
		return map[string]any{"type": []string{"number", "null"}}
	case "numeric":
		return map[string]any{"type": []string{"number", "string", "null"}}
	case "bool":
		return map[string]any{"type": []string{"boolean", "null"}}
	}
	return map[string]any{}
}

// savedInput is the input schema a saved query makes: the KG, the detail and its params.
func savedInput(q QueryTool) json.RawMessage {
	props := map[string]any{
		"kg":     map[string]any{"type": "string", "description": "Name or id of the KG. Default main."},
		"detail": map[string]any{"type": "string", "enum": []string{"brief", "full"}, "description": "brief is the default; the elapsed time is always in meta.elapsed_ms, so full changes nothing here."},
	}
	required := []string{}
	for _, p := range q.Params {
		props[p.Name] = paramSchema(p)
		if p.Required && p.Default == nil {
			required = append(required, p.Name)
		}
	}
	sort.Strings(required)
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	b, _ := json.Marshal(schema)
	return b
}

// savedOutput is the output schema a saved query makes: the rows as the data (lists of cells in the order of the columns), and the columns, by name and type, in
// meta.
func savedOutput(q QueryTool) json.RawMessage {
	cols, cells := []any{}, []any{}
	for _, c := range q.Columns {
		cols = append(cols, map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"const": c.Name}, "type": map[string]any{"const": c.Type}},
			"required": []string{"name", "type"}})
		cells = append(cells, columnSchema(c.Type))
	}
	n := len(q.Columns)
	data := map[string]any{"type": "array", "items": map[string]any{"type": "array", "prefixItems": cells, "minItems": n, "maxItems": n}}
	meta := map[string]any{"type": "object", "properties": map[string]any{
		"kg": map[string]any{"type": "string"}, "kg_alias": map[string]any{"type": []string{"string", "null"}}, "generation": map[string]any{"type": "integer"}, "change_seq": map[string]any{"type": "integer"},
		"columns":    map[string]any{"type": "array", "prefixItems": cols, "minItems": n, "maxItems": n},
		"elapsed_ms": map[string]any{"type": "integer"}, "result_complete": map[string]any{"type": "boolean"}, "truncated": map[string]any{"type": "boolean"},
		"returned": map[string]any{"type": "integer"}, "next_cursor": map[string]any{"type": []string{"string", "null"}}, "values_truncated": map[string]any{"type": "boolean"},
	}, "required": []string{"kg", "kg_alias", "generation", "change_seq", "columns", "elapsed_ms", "result_complete", "truncated", "returned", "next_cursor", "values_truncated"}, "additionalProperties": false}
	out := map[string]any{"type": "object", "properties": map[string]any{"meta": meta, "next": map[string]any{"type": "string"}, "data": data},
		"required": []string{"meta", "next", "data"}, "additionalProperties": false}
	b, _ := json.Marshal(out)
	return b
}

// SavedTool makes the tool of a saved query.
func SavedTool(deps ToolDeps, q QueryTool) Tool {
	return Tool{Name: q.Name, Description: q.Description, Kind: KindKGRead, Input: savedInput(q), Output: savedOutput(q),
		Run: func(ctx context.Context, c Call) Result { return runSaved(ctx, deps, q, c) }}
}

// savedParams reads the arguments of a saved query tool: the KG, whether the detail is full, and the values of the params.
func savedParams(q QueryTool, c Call) (kg string, full bool, params map[string]any, p *kgread.Problem) {
	names := make([]string, len(q.Params))
	for i, param := range q.Params {
		names[i] = param.Name
	}
	obj, p := argsOf(c.Args, names...)
	if p != nil {
		return "", false, nil, p
	}
	kg, full, p = kgAndDetail(obj)
	if p != nil {
		return "", false, nil, p
	}
	params = make(map[string]any, len(obj))
	for k, raw := range obj {
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return kg, full, nil, fieldProblem("/"+cleanShort(k), "invalid_input.field_format", nil)
		}
		params[k] = v
	}
	return kg, full, params, nil
}

// savedRows keeps the rows of the answer within the limits, the first rows first.
func savedRows(ans QueryAnswer, maxBytes int) ([][]any, bool) {
	rows := ans.Rows
	if rows == nil {
		rows = [][]any{}
	}
	cut := ans.Truncated
	for len(rows) > 1 && (len(rows) > maxSavedRows || sizeOf(rows) > maxBytes) {
		rows, cut = rows[:len(rows)/2], true
	}
	return rows, cut
}

func runSaved(ctx context.Context, deps ToolDeps, q QueryTool, c Call) Result {
	kg, _, params, p := savedParams(q, c)
	read := ReadNote{KG: kg}
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	if deps.Queries == nil {
		return Result{Problem: kgread.FeatureOff("queries", "-queries", "postgres"), Read: read}
	}
	ans, p := deps.Queries.RunQuery(ctx, c.Subject, QueryRun{ID: q.ID, KG: kg, Params: params})
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	rows, cut := savedRows(ans, deps.maxBytes())
	cols := ans.Columns
	if cols == nil {
		cols = []QueryColumn{}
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
	next := savedNextWhole
	if cut {
		next = savedNextCut
	}
	read.Count, read.Truncated = len(rows), cut
	meta := savedMeta{kgName: deps.kgName(ctx, kg), Generation: ans.Generation, ChangeSeq: ans.ChangeSeq, Columns: safeCols, ResultComplete: !cut, Truncated: cut, Returned: len(rows), ValuesTruncated: valuesCut, ElapsedMS: int64(ans.ElapsedMS)}
	return Result{Structured: envelope{Meta: meta, Next: next, Data: safe}, Read: read}
}
