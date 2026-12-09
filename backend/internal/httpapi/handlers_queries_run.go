package httpapi

import (
	"strings"
)

// The routes that run a query or ask for its plan: a saved one, and the free-form query of a person.

type callBody struct {
	KG      string         `json:"kg"`
	Params  map[string]any `json:"params"`
	MaxRows int            `json:"max_rows"`
}

func (c *call) savedCall(verb string) (QueryService, QueryCall, bool) {
	svc, ok := c.queryService()
	if !ok {
		return nil, QueryCall{}, false
	}
	id, ok := c.actionID("query_action", verb)
	if !ok {
		return nil, QueryCall{}, false
	}
	var body callBody
	if !c.readBody(&body) {
		return nil, QueryCall{}, false
	}
	if body.MaxRows < 0 {
		c.fail("invalid_input.field", nil, field("/max_rows", "invalid_input.field_format", map[string]any{"expected": "a whole number, 1 or more"}))
		return nil, QueryCall{}, false
	}
	who, ok := c.queryCaller(false, body.KG)
	if !ok {
		return nil, QueryCall{}, false
	}
	return svc, QueryCall{ID: id, KG: body.KG, Params: body.Params, MaxRows: body.MaxRows, Caller: who}, true
}

// runSavedQuery serves POST /v1/saved-queries/{query_id}:run. The query runs in the role of the grade of the caller.
func (c *call) runSavedQuery() {
	svc, q, ok := c.savedCall("run")
	if !ok {
		return
	}
	ans, err := svc.RunSavedQuery(c.r.Context(), q)
	if err != nil {
		c.queryError(err, "saved-query", q.ID)
		return
	}
	c.audit("saved_query_run", "query_id", q.ID, "rows", len(ans.Rows))
	c.answerQuery(ans, q.KG)
}

// explainSavedQuery serves POST /v1/saved-queries/{query_id}:explain: the plan of a call, which runs nothing.
func (c *call) explainSavedQuery() {
	svc, q, ok := c.savedCall("explain")
	if !ok {
		return
	}
	plan, err := svc.ExplainSavedQuery(c.r.Context(), q)
	if err != nil {
		c.queryError(err, "saved-query", q.ID)
		return
	}
	c.ok(map[string]any{"plan": plan}, nil)
}

type adHocBody struct {
	SQL       string `json:"sql"`
	Args      []any  `json:"args"`
	MaxRows   int    `json:"max_rows"`
	TimeoutMS int    `json:"timeout_ms"`
}

func (c *call) adHocCall() (QueryService, AdHocCall, bool) {
	svc, ok := c.queryService()
	if !ok {
		return nil, AdHocCall{}, false
	}
	var body adHocBody
	if !c.readBody(&body) {
		return nil, AdHocCall{}, false
	}
	var errs []fieldError
	if strings.TrimSpace(body.SQL) == "" {
		errs = append(errs, field("/sql", "invalid_input.field_required", map[string]any{}))
	}
	if body.MaxRows < 0 {
		errs = append(errs, field("/max_rows", "invalid_input.field_format", map[string]any{"expected": "a whole number, 1 or more"}))
	}
	if body.TimeoutMS < 0 {
		errs = append(errs, field("/timeout_ms", "invalid_input.field_format", map[string]any{"expected": "milliseconds, 1 or more"}))
	}
	if len(errs) > 0 {
		c.fail("invalid_input.field", nil, errs...)
		return nil, AdHocCall{}, false
	}
	who, ok := c.queryCaller(true, c.r.PathValue("kg"))
	if !ok {
		return nil, AdHocCall{}, false
	}
	return svc, AdHocCall{KG: c.r.PathValue("kg"), SQL: body.SQL, Args: body.Args, MaxRows: body.MaxRows, TimeoutMS: body.TimeoutMS, Caller: who}, true
}

// runQuery serves POST /v1/kgs/{kg}/queries:run: a free-form query of a person who has the ability. A service account is refused whatever role it has.
func (c *call) runQuery() {
	svc, q, ok := c.adHocCall()
	if !ok {
		return
	}
	ans, err := svc.RunQuery(c.r.Context(), q)
	if err != nil {
		c.queryError(err, "kg", q.KG)
		return
	}
	c.audit("query_run", "kg", q.KG, "rows", len(ans.Rows))
	c.answerQuery(ans, q.KG)
}

// explainQuery serves POST /v1/kgs/{kg}/queries:explain: the plan of a free-form query, which runs nothing.
func (c *call) explainQuery() {
	svc, q, ok := c.adHocCall()
	if !ok {
		return
	}
	plan, err := svc.ExplainQuery(c.r.Context(), q)
	if err != nil {
		c.queryError(err, "kg", q.KG)
		return
	}
	c.ok(map[string]any{"plan": plan}, nil)
}

// answerQuery writes the rows of a query: the columns, the rows and whether the answer was cut, and in meta the KG it was read from.
func (c *call) answerQuery(a QueryAnswer, kg string) {
	if kg == "" {
		kg = "main"
	}
	rows := a.Rows
	if rows == nil {
		rows = [][]any{}
	}
	data := map[string]any{"columns": queryColumnViews(a.Columns), "rows": rows, "truncated": a.Truncated, "hint": textOrNil(a.Hint), "elapsed_ms": a.ElapsedMS}
	meta := map[string]any{
		"as_of":           map[string]any{"kg": kg, "generation": a.Generation, "change_seq": a.ChangeSeq, "watermark": a.Watermark},
		"result_complete": map[string]any{"returned": len(rows), "truncated": a.Truncated, "reason": textOrNil(a.Hint), "next_cursor": nil},
	}
	c.ok(data, meta)
}
