package httpapi

import (
	"strings"
)

// The routes that run a query or ask for its plan: a saved one, and the free-form query of a person.

// pinBody is the point of the KG a query reads, in the body of a call (ADR-0198): a sealed version or a change number, and the generation the caller expects.
type pinBody struct {
	KGVersionID string `json:"kg_version_id"`
	ChangeSeq   *int64 `json:"change_seq"`
	Generation  int64  `json:"generation"`
}

// pin checks the point and says it as the service takes it; false is a problem answered.
func (c *call) pin(b pinBody) (QueryPin, bool) {
	var bad []fieldError
	if b.KGVersionID != "" && b.ChangeSeq != nil {
		bad = append(bad, field("/kg_version_id", "invalid_input.field", map[string]any{"reason": "give kg_version_id or change_seq, not both"}))
	}
	if b.ChangeSeq != nil && *b.ChangeSeq < 1 {
		bad = append(bad, field("/change_seq", "invalid_input.field_format", map[string]any{"expected": "a change number, 1 or more"}))
	}
	if b.Generation < 0 {
		bad = append(bad, field("/generation", "invalid_input.field_format", map[string]any{"expected": "a generation, 1 or more"}))
	}
	if len(bad) > 0 {
		c.fail("invalid_input.field", nil, bad...)
		return QueryPin{}, false
	}
	p := QueryPin{KGVersionID: b.KGVersionID, Generation: b.Generation}
	if b.ChangeSeq != nil {
		p.ChangeSeq = *b.ChangeSeq
	}
	return p, true
}

type callBody struct {
	KG      string         `json:"kg"`
	Params  map[string]any `json:"params"`
	MaxRows int            `json:"max_rows"`
	pinBody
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
	pin, ok := c.pin(body.pinBody)
	if !ok {
		return nil, QueryCall{}, false
	}
	kg := body.KG
	if named := c.r.PathValue("kg"); named != "" {
		kg = named
	}
	who, ok := c.queryCaller(false, kg)
	if !ok {
		return nil, QueryCall{}, false
	}
	return svc, QueryCall{ID: id, KG: kg, Params: body.Params, MaxRows: body.MaxRows, Caller: who, Pin: pin}, true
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
	pinBody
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
	pin, ok := c.pin(body.pinBody)
	if !ok {
		return nil, AdHocCall{}, false
	}
	who, ok := c.queryCaller(true, c.r.PathValue("kg"))
	if !ok {
		return nil, AdHocCall{}, false
	}
	return svc, AdHocCall{KG: c.r.PathValue("kg"), SQL: body.SQL, Args: body.Args, MaxRows: body.MaxRows, TimeoutMS: body.TimeoutMS, Caller: who, Pin: pin}, true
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
	// as_of says the id of the KG, and not the name the caller wrote (REQ-231)
	if c.s.kgs != nil {
		if rec, err := c.s.kgs.GetKG(c.r.Context(), kg); err == nil {
			kg = rec.ID.String()
		}
	}
	rows := a.Rows
	if rows == nil {
		rows = [][]any{}
	}
	c.s.readLimits.Read(c.subject.ID, len(rows))
	data := map[string]any{"columns": queryColumnViews(a.Columns), "rows": rows, "truncated": a.Truncated, "hint": textOrNil(a.Hint), "elapsed_ms": a.ElapsedMS}
	meta := map[string]any{
		"as_of":           map[string]any{"kg": kg, "generation": a.Generation, "change_seq": a.ChangeSeq, "watermark": a.Watermark, "pinned": a.Pinned},
		"result_complete": map[string]any{"returned": len(rows), "truncated": a.Truncated, "reason": textOrNil(a.Hint), "next_cursor": nil},
	}
	c.ok(data, meta)
}
