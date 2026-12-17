package httpapi

import (
	"encoding/json"
	"strconv"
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
	Params  map[string]any `json:"params"`
	MaxRows int            `json:"max_rows"`
	pinBody
	pageBody
}

func (c *call) savedCall(verb string) (QueryService, QueryCall, pageBody, bool) {
	svc, ok := c.queryService()
	if !ok {
		return nil, QueryCall{}, pageBody{}, false
	}
	id, ok := c.actionID("query_action", verb)
	if !ok {
		return nil, QueryCall{}, pageBody{}, false
	}
	var body callBody
	if !c.readBody(&body) {
		return nil, QueryCall{}, pageBody{}, false
	}
	if body.MaxRows < 0 {
		c.fail("invalid_input.field", nil, field("/max_rows", "invalid_input.field_format", map[string]any{"expected": "a whole number, 1 or more"}))
		return nil, QueryCall{}, pageBody{}, false
	}
	pin, ok := c.pin(body.pinBody)
	if !ok {
		return nil, QueryCall{}, pageBody{}, false
	}
	kg := c.r.PathValue("kg")
	who, ok := c.queryCaller(false, kg)
	if !ok {
		return nil, QueryCall{}, pageBody{}, false
	}
	return svc, QueryCall{ID: id, KG: kg, Params: body.Params, MaxRows: body.MaxRows, Caller: who, Pin: pin}, body.pageBody, true
}

// runSavedQuery serves POST /v1/kgs/{kg}/saved-queries/{query_id}:run. The query runs in the role of the grade of the caller; its rows come in pages.
func (c *call) runSavedQuery() {
	svc, q, pb, ok := c.savedCall("run")
	if !ok {
		return
	}
	params, _ := json.Marshal(q.Params)
	page, ok := c.startPage(pb, fingerprint("saved", q.KG, q.ID, string(params), q.Pin.KGVersionID, strconv.FormatInt(q.Pin.ChangeSeq, 10)), q.Pin, q.MaxRows)
	if !ok {
		return
	}
	q.Pin, q.MaxRows = page.pin, page.maxRows
	ans, err := svc.RunSavedQuery(c.r.Context(), q)
	if err != nil {
		c.queryError(err, "saved-query", q.ID)
		return
	}
	rows, next, truncated := page.cut(ans)
	c.audit("saved_query_run", "query_id", q.ID, "rows", len(rows))
	c.answerRows(ans, q.KG, page, rows, next, truncated)
}

// explainSavedQuery serves POST /v1/kgs/{kg}/saved-queries/{query_id}:explain: the plan of a call, which runs nothing.
func (c *call) explainSavedQuery() {
	svc, q, _, ok := c.savedCall("explain")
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
	pageBody
}

func (c *call) adHocCall() (QueryService, AdHocCall, pageBody, bool) {
	svc, ok := c.queryService()
	if !ok {
		return nil, AdHocCall{}, pageBody{}, false
	}
	var body adHocBody
	if !c.readBody(&body) {
		return nil, AdHocCall{}, pageBody{}, false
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
		return nil, AdHocCall{}, pageBody{}, false
	}
	pin, ok := c.pin(body.pinBody)
	if !ok {
		return nil, AdHocCall{}, pageBody{}, false
	}
	who, ok := c.queryCaller(true, c.r.PathValue("kg"))
	if !ok {
		return nil, AdHocCall{}, pageBody{}, false
	}
	return svc, AdHocCall{KG: c.r.PathValue("kg"), SQL: body.SQL, Args: body.Args, MaxRows: body.MaxRows, TimeoutMS: body.TimeoutMS, Caller: who, Pin: pin}, body.pageBody, true
}

// runQuery serves POST /v1/kgs/{kg}/queries:run: a free-form query of a person who has the ability. A service account is refused whatever role it has. The rows
// come in pages, as those of a saved query do.
func (c *call) runQuery() {
	svc, q, pb, ok := c.adHocCall()
	if !ok {
		return
	}
	args, _ := json.Marshal(q.Args)
	page, ok := c.startPage(pb, fingerprint("sql", q.KG, q.SQL, string(args), q.Pin.KGVersionID, strconv.FormatInt(q.Pin.ChangeSeq, 10)), q.Pin, q.MaxRows)
	if !ok {
		return
	}
	q.Pin, q.MaxRows = page.pin, page.maxRows
	ans, err := svc.RunQuery(c.r.Context(), q)
	if err != nil {
		c.queryError(err, "kg", q.KG)
		return
	}
	rows, next, truncated := page.cut(ans)
	c.audit("query_run", "kg", q.KG, "rows", len(rows))
	c.answerRows(ans, q.KG, page, rows, next, truncated)
}

// explainQuery serves POST /v1/kgs/{kg}/queries:explain: the plan of a free-form query, which runs nothing.
func (c *call) explainQuery() {
	svc, q, _, ok := c.adHocCall()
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
