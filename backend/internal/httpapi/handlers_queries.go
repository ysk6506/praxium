package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The routes of the queries that people write (query-execution.md 1, saved-queries.md 6, ADR-0186): a free-form query and its plan, and the
// saved queries (saved with their check, listed, changed, checked again, called and asked for their plan). They are the transport of the
// service over the query executor: they judge the role and the grade of the caller, read the request, ask the service and say its answer or
// its refusal in the words of the contract. A query runs in the role of the grade of the caller; the grade comes from the server's rule
// (Config.QueryGrade), and the roles of a free-form query are those who edit definitions and who run the server.

// QueryService is what the routes need of the saved queries and of the executor.
type QueryService interface {
	SavedQueries(ctx context.Context) ([]SavedQueryInfo, error)
	SavedQuery(ctx context.Context, id string) (SavedQueryInfo, error)
	// CheckSavedQuery judges a definition and keeps nothing.
	CheckSavedQuery(ctx context.Context, in SavedQueryInput) (SavedQueryVerdict, error)
	// SaveSavedQuery keeps a new query (IfRevision 0) or a new revision of one (the revision read), when its check finds nothing wrong.
	SaveSavedQuery(ctx context.Context, id string, in SavedQueryInput) (SavedQueryInfo, error)
	DeleteSavedQuery(ctx context.Context, id string) error
	// RecheckSavedQueries prepares every saved query again with the model the KG has now.
	RecheckSavedQueries(ctx context.Context, actor string) (RecheckSummary, error)
	RunSavedQuery(ctx context.Context, c QueryCall) (QueryAnswer, error)
	ExplainSavedQuery(ctx context.Context, c QueryCall) (json.RawMessage, error)
	RunQuery(ctx context.Context, c AdHocCall) (QueryAnswer, error)
	ExplainQuery(ctx context.Context, c AdHocCall) (json.RawMessage, error)
}

// SavedQueryInput is a definition as a caller wrote it: the document as it came (the service reads it) and the KG the check prepares it against.
// For a change, IfRevision is the revision the caller read.
type SavedQueryInput struct {
	Doc        json.RawMessage
	CheckKG    string
	Actor      string
	IfRevision int64
}

// SavedQueryInfo is a saved query with what the server worked out of it.
type SavedQueryInfo struct {
	Doc       json.RawMessage
	ID        string
	ToolName  string
	Revision  int64
	Columns   []QueryColumn
	MinGrade  string
	Status    string
	Problems  []QueryProblem
	CostEst   float64
	RowsEst   float64
	CheckedKG string
	CheckedAt time.Time
	CreatedBy string
	CreatedAt time.Time
	UpdatedBy string
	UpdatedAt time.Time
}

// ETag is the tag a caller sends back as if_match: the revision it read.
func (s SavedQueryInfo) ETag() string { return ItemETag(s.Revision) }

// SavedQueryVerdict is what a check says: the problems, and the columns and the lowest grade when there are none.
type SavedQueryVerdict struct {
	Problems []QueryProblem
	Columns  []QueryColumn
	MinGrade string
}

// QueryColumn is a column of an answer.
type QueryColumn struct{ Name, Type string }

// QueryProblem is one thing wrong in a definition: where it is, the stable code and the sentence.
type QueryProblem struct {
	Pointer, Code, Message, Severity, SQLState string
	Line, Column                               int
}

// RecheckSummary is what a check of all the saved queries found.
type RecheckSummary struct {
	Checked, Skipped int
	Broken, Mended   []string
}

// QueryCall is a call of a saved query: which, on which KG, the values, and who calls in which grade.
type QueryCall struct {
	ID      string
	KG      string
	Params  map[string]any
	MaxRows int
	Caller  QueryCaller
}

// QueryCaller is who asks, as the executor judges: the account the audit and the share of the pool are kept by, whether it is a person, and
// whether the role may write free-form queries; and the grade of the role the query runs in.
type QueryCaller struct {
	Account string
	Human   bool
	AdHoc   bool
	Grade   model.Sensitivity
}

// AdHocCall is a free-form query: on which KG, the text, the values by position ($1), and the limits it asks for.
type AdHocCall struct {
	KG        string
	SQL       string
	Args      []any
	MaxRows   int
	TimeoutMS int
	Caller    QueryCaller
}

// QueryAnswer is what a query gave: the columns, the rows, whether the answer was cut and how to narrow the query, and what the KG was.
type QueryAnswer struct {
	Columns    []QueryColumn
	Rows       [][]any
	Truncated  bool
	Hint       string
	Generation int64
	ChangeSeq  int64
	Watermark  bool
	ElapsedMS  int64
}

// The refusals of the service, which the routes turn into the codes of the contract.
type (
	// QueryInvalid is a definition or a call that is wrong: every problem of it.
	QueryInvalid struct{ Problems []QueryProblem }
	// QueryBroken is a call of a saved query that does not work with the model now.
	QueryBroken struct {
		ID       string
		Problems []QueryProblem
	}
	// QueryStale is a change of a query that another change came before.
	QueryStale struct{ ID string }
	// QueryRefused is a query the executor did not answer: Reason is its stable reason, Message its fixed sentence, Value what the database said.
	QueryRefused struct {
		Reason, Message, SQLState, Value string
		RetryAfter                       time.Duration
	}
)

func (e *QueryInvalid) Error() string {
	lines := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		lines[i] = p.Pointer + ": " + p.Message
	}
	return strings.Join(lines, "; ")
}
func (e *QueryBroken) Error() string { return "the saved query " + e.ID + " does not work now" }
func (e *QueryStale) Error() string {
	return "the saved query " + e.ID + " was changed after it was read"
}
func (e *QueryRefused) Error() string { return e.Reason + ": " + e.Message }

var (
	// queryWriters are the roles of a free-form query: who edit definitions, who run the server, and the admin.
	queryWriters = []string{string(access.RoleEditor), string(access.RoleOperator), string(access.RoleAdmin)}
	// queryOperators are the roles that may ask for the check of all the saved queries.
	queryOperators = []string{string(access.RoleOperator), string(access.RoleAdmin)}
)

func queryRoutes() []routeSpec {
	action := func(path string, h func(*call)) routeSpec {
		return routeSpec{method: http.MethodPost, path: path, roles: reader, handle: h, mux: "/v1/saved-queries/{query_action}"}
	}
	return []routeSpec{
		get("/v1/saved-queries", reader, (*call).listSavedQueries),
		post("/v1/saved-queries", editors, (*call).createSavedQuery),
		post("/v1/saved-queries:check", editors, (*call).checkSavedQuery),
		post("/v1/saved-queries:recheck", queryOperators, (*call).recheckSavedQueries),
		get("/v1/saved-queries/{query_id}", reader, (*call).getSavedQuery),
		{method: http.MethodPut, path: "/v1/saved-queries/{query_id}", roles: editors, handle: (*call).replaceSavedQuery},
		{method: http.MethodDelete, path: "/v1/saved-queries/{query_id}", roles: editors, handle: (*call).deleteSavedQuery},
		action("/v1/saved-queries/{query_id}:run", (*call).runSavedQuery),
		action("/v1/saved-queries/{query_id}:explain", (*call).explainSavedQuery),
		post("/v1/kgs/{kg}/queries:run", queryWriters, (*call).runQuery),
		post("/v1/kgs/{kg}/queries:explain", queryWriters, (*call).explainQuery),
	}
}

// queryService is the service, or the answer of a server that has none: it was not started with -queries.
func (c *call) queryService() (QueryService, bool) {
	if c.s.qsvc == nil {
		c.fail("server.unavailable", map[string]any{"reason": "queries_not_served"})
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.qsvc, true
}

// queryCaller is who asks, with the grade the server gives the caller (the default grant: open, until the grants of a caller say more).
func (c *call) queryCaller(adhoc bool) QueryCaller {
	grade := model.SensitivityOpen
	if c.s.queryGrade != nil {
		grade = c.s.queryGrade(c.subject)
	}
	return QueryCaller{Account: c.subject.ID, Human: c.subject.Kind == access.SubjectPerson, AdHoc: adhoc, Grade: grade}
}

// queryError answers an error of the service as a problem. What the database said travels as a value in params, never in the sentence.
func (c *call) queryError(err error, resource, id string) {
	var (
		invalid *QueryInvalid
		broken  *QueryBroken
		stale   *QueryStale
		refused *QueryRefused
	)
	switch {
	case errors.As(err, &invalid):
		c.fail("invalid_input.field", nil, queryFieldErrors(invalid.Problems)...)
	case errors.As(err, &broken):
		c.fail("conflict.state_not_allowed", map[string]any{"resource": resource, "id": id, "reason": "saved_query_broken", "problems": queryProblemViews(broken.Problems)})
	case errors.As(err, &stale):
		c.fail("conflict.version_mismatch", map[string]any{"id": stale.ID})
	case errors.As(err, &refused):
		c.refusedQuery(refused)
	default:
		c.queryKernelError(err, resource, id)
	}
}

func (c *call) queryKernelError(err error, resource, id string) {
	switch kernel.CodeOf(err) {
	case kernel.CodeNotFound:
		c.notFound(resource, id)
	case kernel.CodeConflict:
		c.fail("conflict.state_not_allowed", map[string]any{"resource": resource, "id": id, "message": kgread.PlainMessage(err)})
	default:
		c.s.log.Error("the query service failed", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
	}
}

// refusedQuery says what the executor refused in the code of the contract: who may not, the busy pool, a query that is off, a server that cannot
// answer now, and for the rest (the text, the database, a limit) the one code of a query that failed, with the stable reason in params.
func (c *call) refusedQuery(r *QueryRefused) {
	switch r.Reason {
	case "forbidden":
		c.fail("permission.role_missing", map[string]any{"reason": r.Reason, "message": r.Message})
	case "busy":
		if r.RetryAfter > 0 {
			c.w.Header().Set("Retry-After", strconv.Itoa(int((r.RetryAfter+time.Second-1)/time.Second)))
		}
		c.fail("rate_limited.concurrency", map[string]any{"reason": r.Reason, "message": r.Message})
	case "killed":
		c.fail("conflict.state_not_allowed", map[string]any{"reason": r.Reason, "message": r.Message})
	case "not_found":
		c.notFound("kg", c.r.PathValue("kg"))
	case "unhardened", "internal", "not_ready", "cancelled":
		c.fail("server.unavailable", map[string]any{"reason": r.Reason, "message": r.Message})
	default:
		params := map[string]any{"reason": r.Reason, "message": r.Message}
		if r.SQLState != "" {
			params["sqlstate"] = r.SQLState
		}
		if r.Value != "" {
			params["value"] = r.Value
		}
		c.fail("invalid_input.query_failed", params)
	}
}

func queryFieldErrors(ps []QueryProblem) []fieldError {
	out := make([]fieldError, len(ps))
	for i, p := range ps {
		out[i] = field(p.Pointer, p.Code, queryProblemParams(p))
	}
	return out
}

func queryProblemParams(p QueryProblem) map[string]any {
	m := map[string]any{"message": p.Message}
	if p.Line > 0 {
		m["line"], m["column"] = p.Line, p.Column
	}
	if p.SQLState != "" {
		m["sqlstate"] = p.SQLState
	}
	return m
}

func queryProblemViews(ps []QueryProblem) []map[string]any {
	out := make([]map[string]any, 0, len(ps))
	for _, p := range ps {
		v := map[string]any{"pointer": p.Pointer, "code": p.Code, "message": p.Message, "severity": p.Severity}
		if p.Line > 0 {
			v["line"], v["column"] = p.Line, p.Column
		}
		if p.SQLState != "" {
			v["sqlstate"] = p.SQLState
		}
		out = append(out, v)
	}
	return out
}

func queryColumnViews(cs []QueryColumn) []map[string]any {
	out := make([]map[string]any, 0, len(cs))
	for _, c := range cs {
		out = append(out, map[string]any{"name": c.Name, "type": c.Type})
	}
	return out
}

// savedQueryView is a saved query as an answer shows it: the definition as it was written, then what the server worked out.
func savedQueryView(s SavedQueryInfo) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(s.Doc, &out)
	out["tool_name"], out["revision"], out["columns"], out["min_grade"] = s.ToolName, s.Revision, queryColumnViews(s.Columns), textOrNil(s.MinGrade)
	out["status"], out["problems"] = s.Status, queryProblemViews(s.Problems)
	out["estimate"] = map[string]any{"cost": s.CostEst, "rows": s.RowsEst}
	out["checked_kg"], out["checked_at"] = s.CheckedKG, s.CheckedAt.UTC().Format(time.RFC3339)
	out["created_by"], out["created_at"] = s.CreatedBy, s.CreatedAt.UTC().Format(time.RFC3339)
	out["updated_by"], out["updated_at"] = s.UpdatedBy, s.UpdatedAt.UTC().Format(time.RFC3339)
	return out
}

func savedQueryList(items []SavedQueryInfo) *listDef {
	d := &listDef{
		filters: map[string][]string{"id": opsText, "status": opsEqIn, "min_grade": opsEqIn},
		sorts:   []string{"id", "updated_at"}, defSort: []string{"id"},
	}
	for _, s := range items {
		d.rows = append(d.rows, row{id: s.ID, out: savedQueryView(s), vals: map[string]any{"id": s.ID, "status": s.Status, "min_grade": s.MinGrade,
			"updated_at": s.UpdatedAt.UTC().Format(time.RFC3339)}})
	}
	return finishFields(d, "id", "title", "description", "sql", "params", "limits", "expose", "engine", "tool_name", "revision", "columns", "min_grade", "status",
		"problems", "estimate", "checked_kg", "checked_at", "created_by", "created_at", "updated_by", "updated_at")
}

// listSavedQueries serves GET /v1/saved-queries.
func (c *call) listSavedQueries() {
	svc, ok := c.queryService()
	if !ok {
		return
	}
	items, err := svc.SavedQueries(c.r.Context())
	if err != nil {
		c.queryError(err, "saved-query", "")
		return
	}
	c.serveList(savedQueryList(items), "saved-queries", "", nil)
}

// getSavedQuery serves GET /v1/saved-queries/{query_id}.
func (c *call) getSavedQuery() {
	svc, ok := c.queryService()
	if !ok {
		return
	}
	id := c.r.PathValue("query_id")
	s, err := svc.SavedQuery(c.r.Context(), id)
	if err != nil {
		c.queryError(err, "saved-query", id)
		return
	}
	c.w.Header().Set("ETag", s.ETag())
	c.ok(savedQueryView(s), nil)
}

// definitionBody reads the body of a definition: the document as it came and the KG to check against (check_kg, a name the document has not).
func (c *call) definitionBody(create bool) (SavedQueryInput, bool) {
	var raw json.RawMessage
	read := c.readBody
	if create {
		read = c.readIdempotent
	}
	if !read(&raw) {
		return SavedQueryInput{}, false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage("{}") // an empty body is a definition with nothing in it: the check says which fields it lacks
	}
	var head struct {
		CheckKG string `json:"check_kg"`
	}
	if err := json.Unmarshal(raw, &head); err != nil || !isObject(raw) {
		c.fail("invalid_input.field", nil, field("", "invalid_input.field_format", map[string]any{"expected": "a JSON object"}))
		return SavedQueryInput{}, false
	}
	return SavedQueryInput{Doc: raw, CheckKG: head.CheckKG, Actor: c.subject.ID}, true
}

func isObject(raw json.RawMessage) bool {
	t := strings.TrimSpace(string(raw))
	return strings.HasPrefix(t, "{") && strings.HasSuffix(t, "}")
}

// createSavedQuery serves POST /v1/saved-queries.
func (c *call) createSavedQuery() {
	svc, ok := c.queryService()
	if !ok {
		return
	}
	in, ok := c.definitionBody(true)
	if !ok {
		return
	}
	s, err := svc.SaveSavedQuery(c.r.Context(), "", in)
	if err != nil {
		c.queryError(err, "saved-query", "")
		return
	}
	c.audit("saved_query_saved", "query_id", s.ID, "revision", s.Revision)
	c.w.Header().Set("Location", "/v1/saved-queries/"+s.ID)
	c.w.Header().Set("ETag", s.ETag())
	c.created(savedQueryView(s))
}

// replaceSavedQuery serves PUT /v1/saved-queries/{query_id}: the whole definition, with the revision that was read as If-Match.
func (c *call) replaceSavedQuery() {
	svc, ok := c.queryService()
	if !ok {
		return
	}
	id := c.r.PathValue("query_id")
	in, ok := c.definitionBody(false)
	if !ok {
		return
	}
	cur, err := svc.SavedQuery(c.r.Context(), id)
	if err != nil {
		c.queryError(err, "saved-query", id)
		return
	}
	if !c.ifMatch(cur.ETag()) {
		return
	}
	in.IfRevision = cur.Revision
	s, err := svc.SaveSavedQuery(c.r.Context(), id, in)
	if err != nil {
		c.queryError(err, "saved-query", id)
		return
	}
	c.audit("saved_query_saved", "query_id", s.ID, "revision", s.Revision)
	c.w.Header().Set("ETag", s.ETag())
	c.ok(savedQueryView(s), nil)
}

// deleteSavedQuery serves DELETE /v1/saved-queries/{query_id}.
func (c *call) deleteSavedQuery() {
	svc, ok := c.queryService()
	if !ok {
		return
	}
	id := c.r.PathValue("query_id")
	cur, err := svc.SavedQuery(c.r.Context(), id)
	if err != nil {
		c.queryError(err, "saved-query", id)
		return
	}
	if !c.ifMatch(cur.ETag()) {
		return
	}
	if err := svc.DeleteSavedQuery(c.r.Context(), id); err != nil {
		c.queryError(err, "saved-query", id)
		return
	}
	c.audit("saved_query_deleted", "query_id", id)
	c.ok(map[string]any{"id": id, "deleted": true}, nil)
}

// checkSavedQuery serves POST /v1/saved-queries:check: the check of a definition, whose problems are the answer and not a failure of the call.
func (c *call) checkSavedQuery() {
	svc, ok := c.queryService()
	if !ok {
		return
	}
	in, ok := c.definitionBody(false)
	if !ok {
		return
	}
	v, err := svc.CheckSavedQuery(c.r.Context(), in)
	if err != nil {
		c.queryError(err, "saved-query", "")
		return
	}
	c.ok(map[string]any{"valid": len(v.Problems) == 0 || onlyWarnings(v.Problems), "problems": queryProblemViews(v.Problems), "columns": queryColumnViews(v.Columns),
		"min_grade": textOrNil(v.MinGrade)}, nil)
}

func onlyWarnings(ps []QueryProblem) bool {
	for _, p := range ps {
		if p.Severity != "warning" {
			return false
		}
	}
	return true
}

// recheckSavedQueries serves POST /v1/saved-queries:recheck.
func (c *call) recheckSavedQueries() {
	svc, ok := c.queryService()
	if !ok {
		return
	}
	if !c.readBody(&struct{}{}) {
		return
	}
	sum, err := svc.RecheckSavedQueries(c.r.Context(), c.subject.ID)
	if err != nil {
		c.queryError(err, "saved-query", "")
		return
	}
	c.audit("saved_queries_rechecked", "checked", sum.Checked, "broken", len(sum.Broken))
	c.ok(map[string]any{"checked": sum.Checked, "skipped": sum.Skipped, "broken": nonNilStrings(sum.Broken), "mended": nonNilStrings(sum.Mended)}, nil)
}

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
	return svc, QueryCall{ID: id, KG: body.KG, Params: body.Params, MaxRows: body.MaxRows, Caller: c.queryCaller(false)}, true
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
	return svc, AdHocCall{KG: c.r.PathValue("kg"), SQL: body.SQL, Args: body.Args, MaxRows: body.MaxRows, TimeoutMS: body.TimeoutMS, Caller: c.queryCaller(true)}, true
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
