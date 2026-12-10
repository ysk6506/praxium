package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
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
	// DeleteSavedQuery removes a saved query; actor is who removes it, for the change of the definition store.
	DeleteSavedQuery(ctx context.Context, id, actor string) error
	// RecheckSavedQueries prepares every saved query again with the model the KG has now.
	RecheckSavedQueries(ctx context.Context, actor string) (RecheckSummary, error)
	RunSavedQuery(ctx context.Context, c QueryCall) (QueryAnswer, error)
	ExplainSavedQuery(ctx context.Context, c QueryCall) (json.RawMessage, error)
	RunQuery(ctx context.Context, c AdHocCall) (QueryAnswer, error)
	ExplainQuery(ctx context.Context, c AdHocCall) (json.RawMessage, error)
}

// EdgeDefinitionReader is what a QueryService may also offer: the edge definitions of the definition store and what became of each in every KG (REQ-600). A service
// that does not have it leaves the routes to say so.
type EdgeDefinitionReader interface {
	EdgeDefinitions(ctx context.Context) ([]EdgeDefinitionInfo, error)
	EdgeDefinition(ctx context.Context, id string) (EdgeDefinitionInfo, error)
}

// EdgeDefinitionInfo is an edge definition with its view and its state in each KG.
type EdgeDefinitionInfo struct {
	ID, Title, Description, SQL string
	ItemID, ContentHash, View   string
	Revision                    int64
	KGs                         []EdgeKGInfo
}

// EdgeKGInfo is what became of an edge definition in one KG: ok (with the lowest grade that reads it) or unusable (with the reason).
type EdgeKGInfo struct {
	KG        string
	State     string
	MinGrade  string
	Reason    string
	CheckedAt time.Time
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

// QueryProblem is one thing wrong in a definition (the type of core.kgread, which says the refusals of the queries).
type QueryProblem = kgread.QueryProblem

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
	// Pin holds the call to a point of the KG (ADR-0198).
	Pin QueryPin
}

// QueryPin is the point of a KG a query is read at: a sealed version or a change number (not both), and the generation the caller expects. The zero value reads the head
// and takes any generation.
type QueryPin struct {
	KGVersionID string
	ChangeSeq   int64
	Generation  int64
}

// QueryCaller is who asks, as the executor judges: the account the audit and the share of the pool are kept by, whether it is a person, and
// whether the role may write free-form queries; and the grade of the role the query runs in.
type QueryCaller struct {
	Account string
	Human   bool
	AdHoc   bool
	Grade   model.Sensitivity
	// Scope is the row scope of a caller whose grants cut its rows by conditions on scope keys (ADR-0204); nil reads every row of the grade.
	Scope *model.RowScope
}

// AdHocCall is a free-form query: on which KG, the text, the values by position ($1), and the limits it asks for.
type AdHocCall struct {
	KG        string
	SQL       string
	Args      []any
	MaxRows   int
	TimeoutMS int
	Caller    QueryCaller
	Pin       QueryPin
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
	// Pinned says the query was read at the point of the call and not at the head.
	Pinned    bool
	ElapsedMS int64
}

// The refusals of the service, which the routes turn into the codes of the contract (core.kgread does, for the MCP tools as well).
type (
	QueryInvalid = kgread.QueryInvalid
	QueryBroken  = kgread.QueryBroken
	QueryStale   = kgread.QueryStale
	QueryRefused = kgread.QueryRefused
	// QueryVersionMissing is a pin that names a version the KG does not have.
	QueryVersionMissing = kgread.QueryVersionMissing
)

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
	onKG := func(path string, h func(*call)) routeSpec {
		return routeSpec{method: http.MethodPost, path: path, roles: reader, handle: h, mux: "/v1/kgs/{kg}/saved-queries/{query_action}"}
	}
	return []routeSpec{
		get("/v1/saved-queries", reader, (*call).listSavedQueries),
		post("/v1/saved-queries", editors, (*call).createSavedQuery),
		post("/v1/saved-queries:check", editors, (*call).checkSavedQuery),
		post("/v1/saved-queries:recheck", queryOperators, (*call).recheckSavedQueries),
		get("/v1/saved-queries/{query_id}", reader, (*call).getSavedQuery),
		get("/v1/edge-definitions", reader, (*call).listEdgeDefinitions),
		get("/v1/edge-definitions/{edge_id}", reader, (*call).getEdgeDefinition),
		{method: http.MethodPut, path: "/v1/saved-queries/{query_id}", roles: editors, handle: (*call).replaceSavedQuery},
		{method: http.MethodDelete, path: "/v1/saved-queries/{query_id}", roles: editors, handle: (*call).deleteSavedQuery},
		action("/v1/saved-queries/{query_id}:run", budgeted((*call).runSavedQuery)),
		action("/v1/saved-queries/{query_id}:explain", (*call).explainSavedQuery),
		onKG("/v1/kgs/{kg}/saved-queries/{query_id}:run", budgeted((*call).runSavedQuery)),
		onKG("/v1/kgs/{kg}/saved-queries/{query_id}:explain", (*call).explainSavedQuery),
		post("/v1/kgs/{kg}/queries:run", queryWriters, budgeted((*call).runQuery)),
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

// queryCaller is who asks, with the grade the server gives the caller in the KG: the highest grade its grants let it read of every type there (the
// default grant is open). A caller that reads no type whole in the KG has no grade a query could run in, and is refused (ADR-0194 6). The rule
// Config.QueryGrade, when the server was given one, decides instead of the grants.
func (c *call) queryCaller(adhoc bool, kg string) (QueryCaller, bool) {
	who := QueryCaller{Account: c.subject.ID, Human: c.subject.Kind == access.SubjectPerson, AdHoc: adhoc, Grade: model.SensitivityOpen}
	if c.s.queryGrade != nil {
		who.Grade = c.s.queryGrade(c.subject)
		return who, true
	}
	if kg == "" {
		kg = "main"
	}
	st, ok, p := c.s.view().read.QueryStanding(c.r.Context(), c.subject, kg)
	if p != nil {
		c.failProblem(p)
		return who, false
	}
	if !ok {
		c.fail("permission.not_in_scope", map[string]any{"reason": "no_whole_read", "kg": kg})
		return who, false
	}
	who.Grade, who.Scope = st.Grade, st.Scope
	return who, true
}

// queryError answers an error of the service as a problem. What the database said travels as a value in params, never in the sentence.
func (c *call) queryError(err error, resource, id string) {
	p, known := kgread.QueryProblemOf(err, resource, id, c.r.PathValue("kg"))
	if !known {
		c.s.log.Error("the query service failed", "error", err.Error(), "trace_id", c.trace)
	}
	c.failProblem(p)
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

// createSavedQuery serves POST /v1/saved-queries. A server that keeps the saved queries as items of the definitions saves one by a proposal (ADR-0208): the
// answer says whether it was merged or waits in review.
func (c *call) createSavedQuery() {
	svc, ok := c.queryService()
	if !ok {
		return
	}
	in, ok := c.definitionBody(true)
	if !ok {
		return
	}
	if c.proposeSavedQuery(svc, "", &in) {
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
	c.created(proposedChange{state: changeMerged}.view(savedQueryView(s)))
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
	if c.proposeSavedQuery(svc, id, &in) {
		return
	}
	s, err := svc.SaveSavedQuery(c.r.Context(), id, in)
	if err != nil {
		c.queryError(err, "saved-query", id)
		return
	}
	c.audit("saved_query_saved", "query_id", s.ID, "revision", s.Revision)
	c.w.Header().Set("ETag", s.ETag())
	c.ok(proposedChange{state: changeMerged}.view(savedQueryView(s)), nil)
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
	if c.proposeSavedQuery(svc, id, nil) {
		return
	}
	if err := svc.DeleteSavedQuery(c.r.Context(), id, c.subject.ID); err != nil {
		c.queryError(err, "saved-query", id)
		return
	}
	c.audit("saved_query_deleted", "query_id", id)
	c.ok(proposedChange{state: changeMerged}.view(nil), nil)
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
	if !c.readIdempotent(&struct{}{}) {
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

func (c *call) edgeReader() (EdgeDefinitionReader, bool) {
	svc, ok := c.queryService()
	if !ok {
		return nil, false
	}
	r, ok := svc.(EdgeDefinitionReader)
	if !ok {
		c.fail("server.unavailable", map[string]any{"reason": "edge_definitions_not_served"})
		return nil, false
	}
	return r, true
}

// listEdgeDefinitions serves GET /v1/edge-definitions.
func (c *call) listEdgeDefinitions() {
	r, ok := c.edgeReader()
	if !ok {
		return
	}
	items, err := r.EdgeDefinitions(c.r.Context())
	if err != nil {
		c.queryError(err, "edge-definition", "")
		return
	}
	c.serveList(edgeDefinitionList(items), "edge-definitions", "", nil)
}

// getEdgeDefinition serves GET /v1/edge-definitions/{edge_id}.
func (c *call) getEdgeDefinition() {
	r, ok := c.edgeReader()
	if !ok {
		return
	}
	id := c.r.PathValue("edge_id")
	e, err := r.EdgeDefinition(c.r.Context(), id)
	if err != nil {
		c.queryError(err, "edge-definition", id)
		return
	}
	c.w.Header().Set("ETag", `"`+strconv.FormatInt(e.Revision, 10)+`"`)
	c.ok(edgeDefinitionView(e), nil)
}
