package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/identity"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgsql"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/query"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
	"github.com/ysk6506/praxium/backend/internal/savedquery"
)

// The queries that people write (ADR-0186): the free-form query and the saved queries, over the query executor (ADR-0181). The desk is what the routes
// are the transport of. It holds a pool of its own, opened by the rules of the other pools of the server, so that its queries never take a connection
// of the store of the KGs; the executor answers on the query pool of it, in the role of the grade of the caller.

// queriesOptions are the flags of the queries.
type queriesOptions struct {
	// enabled is -queries: the server answers the routes of the queries.
	enabled bool
	// harden is -queries-harden: the server takes back, from the public, the right to run the functions that can do harm, as the start of the executor
	// asks (queryexec.Harden). It needs the account of the store to be one that owns the functions of the catalog.
	harden bool
}

// builtinReadsPerAccount is how many built-in reads one account may run at once: a screen asks for a list, an object and its
// neighbors together.
const builtinReadsPerAccount = 8

func addQueryFlags(fs *flag.FlagSet, o *queriesOptions) {
	fs.BoolVar(&o.enabled, "queries", false, "-store postgres: answer the routes of the free-form query and the saved queries (they run as the grade of the caller, in a read-only transaction); "+
		"the database has to be hardened first (-queries-harden or praxium's guide to the operation of the server)")
	fs.BoolVar(&o.harden, "queries-harden", false, "-queries: at the start, take back from the public the right to run the functions of PostgreSQL that can do harm "+
		"(needs a database account that owns the functions of the catalog); without it the start refuses a database that is not hardened")
}

// checkQueryFlags refuses the flags that cannot work together before anything is opened.
func checkQueryFlags(o serveOptions) error {
	q := o.queries
	switch {
	case q.harden && !q.enabled:
		return kernel.Errorf(kernel.CodeInvalidValue, "-queries-harden belongs to -queries, which is off")
	case q.enabled && o.store != storePostgres:
		return kernel.Errorf(kernel.CodeInvalidValue, "-queries needs -store postgres: the queries run on the tables of the KGs in PostgreSQL")
	}
	return nil
}

// queryDesk implements httpapi.QueryService.
type queryDesk struct {
	// book is the list of the queries an operator turned off, over the switches of the executor (controlbook.go).
	book *switchBook
	pool *pgconn.Pool
	exec *queryexec.Executor
	// reads makes the built-in reads (find, get, neighbors, the reachable set) over the same executor (ADR-0198).
	reads *kgsql.Reader
	svc   *savedquery.Service
	log   *slog.Logger
	base  context.Context
}

var (
	_ httpapi.QueryService         = (*queryDesk)(nil)
	_ httpapi.EdgeDefinitionReader = (*queryDesk)(nil)
	_ httpapi.SavedQueryProposer   = (*queryDesk)(nil)
)

// slogAudit writes each line of the audit of the executor to the log of the server: the hash of the statement and never its text.
type slogAudit struct{ log *slog.Logger }

func (a slogAudit) Record(ctx context.Context, e queryexec.Event) {
	level := slog.LevelInfo
	if e.Outcome != queryexec.OutcomeOK {
		level = slog.LevelWarn
	}
	a.log.Log(ctx, level, "praxium query", slog.String("event", "query_audit"), slog.String("account", e.Account), slog.String("path", string(e.Path)),
		slog.String("channel", string(e.Channel)), slog.Int64("kg_no", e.KGNo), slog.String("grade", e.Grade), slog.String("sql_hash", e.SQLHash),
		slog.String("saved_id", e.SavedID), slog.String("mode", string(e.Mode)), slog.Int("rows", e.Rows), slog.Duration("elapsed", e.Elapsed),
		slog.String("outcome", string(e.Outcome)), slog.String("reason", string(e.Reason)), slog.String("sqlstate", e.SQLState), slog.Bool("truncated", e.Truncated))
}

// queryAudit writes each line of the audit of the executor to the log and to the durable audit record (REQ-586, ADR-0194 9): the hash of the statement and
// never its text, who asked, how it went. A failure to write the record is logged; the call that was audited has been answered already.
type queryAudit struct {
	slogAudit
	audit access.AuditLog
	clock kernel.Clock
}

func (a queryAudit) Record(ctx context.Context, e queryexec.Event) {
	a.slogAudit.Record(ctx, e)
	if a.audit == nil {
		return
	}
	targetKind, targetID := "statement", e.SQLHash
	if e.SavedID != "" {
		targetKind, targetID = "saved_query", e.SavedID
	}
	outcome := access.OutcomeFailed
	switch e.Outcome {
	case queryexec.OutcomeOK:
		outcome = access.OutcomeOK
	case queryexec.OutcomeRefused, queryexec.OutcomeKilled, queryexec.OutcomeBusy, queryexec.OutcomeLimit, queryexec.OutcomeTimeout:
		outcome = access.OutcomeRefused
	case queryexec.OutcomeDenied:
		outcome = access.OutcomeDenied
	}
	at := e.At
	if at.IsZero() {
		at = a.clock.Now()
	}
	detail := map[string]any{"path": string(e.Path), "channel": string(e.Channel), "kg_no": e.KGNo, "grade": e.Grade, "mode": string(e.Mode), "rows": e.Rows,
		"elapsed_ms": e.Elapsed.Milliseconds(), "result": string(e.Outcome), "reason": string(e.Reason), "sqlstate": e.SQLState, "truncated": e.Truncated}
	if e.SQLHash != "" {
		detail["sql_hash"] = e.SQLHash
	}
	if err := a.audit.Append(ctx, access.AuditEntry{At: at, Actor: e.Account, Action: access.ActionQueryAudit, TargetKind: targetKind, TargetID: targetID,
		Outcome: outcome, Detail: detail}); err != nil {
		a.log.Error("praxium could not write a query to the audit record", slog.String("error", err.Error()))
	}
}

// serveQueries makes the desk of a PostgreSQL server started with -queries; any other server gets none. The function it gives closes the pool; it is
// called after the service of the runs is closed. The saved queries are checked again in the background once the desk is made, and every time the
// definitions the server holds change (saved-queries.md 5).
func serveQueries(ctx context.Context, p serverPlan, d wiring, on servedStore) (*queryDesk, func(), error) {
	if !p.opts.queries.enabled {
		return nil, func() {}, nil
	}
	pool, err := openPool(ctx, p.opts.pgLink(), d)
	if err != nil {
		return nil, func() {}, err
	}
	if err = hardenIf(ctx, p, pool); err != nil {
		_ = pool.Close()
		return nil, func() {}, err
	}
	switches := queryexec.NewSwitches()
	book, err := newSwitchBook(ctx, switches, switchStore(on, d), d.clock)
	if err != nil {
		_ = pool.Close()
		return nil, func() {}, kernel.Wrap(kernel.CodeInternal, err, "the list of the queries that are off cannot be read")
	}
	exec, err := queryexec.New(ctx, queryexec.Config{Pool: pool, Audit: queryAudit{slogAudit: slogAudit{on.log}, audit: on.audit, clock: d.clock}, Clock: d.clock, Switches: switches})
	if err != nil {
		_ = pool.Close()
		return nil, func() {}, kernel.Wrap(kernel.CodeInvalidValue, err, "the database is not ready for the queries: start with -queries-harden, or harden it once (see the guide to the operation of the server)")
	}
	cfg := savedquery.Config{Pool: pool, Runner: exec, Clock: d.clock, Log: on.log}
	if dir := modelFolder(p.opts); dir != "" && definitionsExist(dir) {
		// with a data folder the saved queries and the edge definitions are items of its definition store (ADR-0195)
		cfg.Defs = newQueryDefs(dir, d, on.follow)
	}
	svc, err := savedquery.New(cfg)
	if err != nil {
		_ = pool.Close()
		return nil, func() {}, err
	}
	reads, err := builtinReads(ctx, pool, on, d, switches)
	if err != nil {
		_ = pool.Close()
		return nil, func() {}, err
	}
	q := &queryDesk{book: book, pool: pool, exec: exec, reads: reads, svc: svc, log: on.log, base: ctx}
	q.recheckLater()
	if cfg.Defs != nil {
		go q.followEvery(time.Minute)
	}
	if on.follow != nil {
		on.follow.afterSwap = q.recheckLater
	}
	on.log.Info("praxium answers the queries", slog.Bool("harden", p.opts.queries.harden))
	return q, func() { closeLogged(pool.Close, on.log) }, nil
}

// hardenIf takes the rights of the catalog back when the server was started with -queries-harden.
func hardenIf(ctx context.Context, p serverPlan, pool *pgconn.Pool) error {
	if !p.opts.queries.harden {
		return nil
	}
	if err := queryexec.Harden(ctx, pool.DB()); err != nil {
		return kernel.Wrap(kernel.CodeInvalidValue, err, "-queries-harden could not take the rights back: the database account has to own the functions of the catalog (a superuser)")
	}
	return nil
}

// builtinReads makes the built-in reads (find, get, neighbors, reach): what a screen asks several of at once, so they run on an executor of their own over
// the same pool, with a larger share per account than the free-form queries, which keep the small share of ADR-0181.
func builtinReads(ctx context.Context, pool *pgconn.Pool, on servedStore, d wiring, switches *queryexec.Switches) (*kgsql.Reader, error) {
	readExec, err := queryexec.New(ctx, queryexec.Config{Pool: pool, Audit: queryAudit{slogAudit: slogAudit{on.log}, audit: on.audit, clock: d.clock},
		Clock: d.clock, Switches: switches, PerAccount: builtinReadsPerAccount})
	if err != nil {
		return nil, err
	}
	return kgsql.New(kgsql.Config{Exec: readExec, Registry: on.reg, Resolve: kgsql.Catalog(pool), Clock: d.clock})
}

// switchStore is where the switches are kept: the store of the control records of the server, or the memory.
func switchStore(on servedStore, _ wiring) identity.Store {
	if on.control != nil {
		return on.control
	}
	return identity.NewMemoryStore()
}

// offer gives the routes of the queries the desk; a server that has none (a nil desk) leaves them to say so.
func (q *queryDesk) offer(cfg *httpapi.Config) {
	if q != nil {
		cfg.SavedQueries = q
		cfg.Reads = q.reads
		cfg.QuerySwitches = q.book
	}
}

// observe gives the built-in reads the last full read of each source, which the freshness of a value is told from; a nil desk has none to give it to.
func (q *queryDesk) observe(o query.Observer) {
	if q != nil {
		q.reads = q.reads.WithObserver(o)
	}
}

// recheckLater follows the definitions and prepares the saved queries again in the background: the items of the main line may have changed, and so may the
// model the queries were checked against. The edge definitions are made views of every KG after (ADR-0195).
func (q *queryDesk) recheckLater() {
	go q.refresh()
}

// followEvery makes the table follow the definition store once in a while: a merge made by another process (a command, a merge of the queue) is seen
// within the period without the server having followed a head.
func (q *queryDesk) followEvery(period time.Duration) {
	t := time.NewTicker(period)
	defer t.Stop()
	for {
		select {
		case <-q.base.Done():
			return
		case <-t.C:
			q.refresh()
		}
	}
}

// refresh is the work of recheckLater, done now: the table follows the items, every query is checked against the model of the KG, and the views of the edge
// definitions follow the items.
func (q *queryDesk) refresh() {
	ctx, cancel := context.WithTimeout(q.base, 5*time.Minute)
	defer cancel()
	fail := func(what string, err error) {
		if err != nil && q.base.Err() == nil {
			q.log.Warn("praxium could not "+what, slog.String("error", err.Error()))
		}
	}
	fail("follow the saved queries of the definitions", q.svc.Sync(ctx, "system"))
	sum, err := q.svc.Recheck(ctx, "system")
	fail("check the saved queries", err)
	if err == nil && (len(sum.Broken) > 0 || len(sum.Mended) > 0) {
		q.log.Warn("praxium checked the saved queries", slog.Int("checked", sum.Checked), slog.Any("broken", sum.Broken), slog.Any("mended", sum.Mended))
	}
	fail("make the views of the edge definitions", q.svc.ReconcileEdges(ctx))
}

// serverFields are what a saved query has that the server works out: a caller that sends a definition back as it read it may leave them in.
var serverFields = []string{"check_kg", "tool_name", "revision", "columns", "min_grade", "status", "problems", "estimate", "checked_kg", "checked_at",
	"created_by", "created_at", "updated_by", "updated_at"}

// readDoc reads the document of a definition strictly: a field it does not know is a problem of the caller, not a field that is dropped.
func readDoc(raw json.RawMessage) (savedquery.Doc, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return savedquery.Doc{}, &httpapi.QueryInvalid{Problems: []httpapi.QueryProblem{{Pointer: "", Code: "invalid_input.field_format", Message: "the definition is not a JSON object", Severity: "error"}}}
	}
	for _, name := range serverFields {
		delete(fields, name)
	}
	clean, _ := json.Marshal(fields)
	dec := json.NewDecoder(bytes.NewReader(clean))
	dec.DisallowUnknownFields()
	var doc savedquery.Doc
	if err := dec.Decode(&doc); err != nil {
		return doc, &httpapi.QueryInvalid{Problems: []httpapi.QueryProblem{{Pointer: "", Code: "invalid_input.field_format", Message: errText(err), Severity: "error"}}}
	}
	return doc, nil
}

func queryProblems(ps []savedquery.Problem) []httpapi.QueryProblem {
	out := make([]httpapi.QueryProblem, len(ps))
	for i, p := range ps {
		out[i] = httpapi.QueryProblem{Pointer: p.Pointer, Code: p.Code, Message: p.Message, Severity: p.Severity, SQLState: p.SQLState, Line: p.Line, Column: p.Column}
	}
	return out
}

func queryColumns(cs []savedquery.Column) []httpapi.QueryColumn {
	out := make([]httpapi.QueryColumn, len(cs))
	for i, c := range cs {
		out[i] = httpapi.QueryColumn{Name: c.Name, Type: c.Type}
	}
	return out
}

func savedInfo(r savedquery.Record) httpapi.SavedQueryInfo {
	doc, _ := json.Marshal(r.Doc)
	return httpapi.SavedQueryInfo{Doc: doc, ID: r.Doc.ID, ToolName: savedquery.ToolName(r.Doc.ID), Revision: r.Revision, Columns: queryColumns(r.Columns), MinGrade: r.MinGrade,
		Status: r.Status, Problems: queryProblems(r.Problems), CostEst: r.Estimate.Cost, RowsEst: r.Estimate.Rows, CheckedKG: r.CheckedKG, CheckedAt: r.CheckedAt,
		CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt}
}

// refused turns what the services refused into the refusals the routes know. What is not one of them is returned as it is.
func queryRefusal(err error) error {
	var (
		invalid *savedquery.InvalidError
		broken  *savedquery.BrokenError
		stale   *savedquery.Stale
		version *savedquery.VersionError
		qe      *queryexec.Error
	)
	switch {
	case err == nil:
		return nil
	case errors.As(err, &invalid):
		return &httpapi.QueryInvalid{Problems: queryProblems(invalid.Problems)}
	case errors.As(err, &broken):
		return &httpapi.QueryBroken{ID: broken.ID, Problems: queryProblems(broken.Problems)}
	case errors.As(err, &stale):
		return &httpapi.QueryStale{ID: stale.ID}
	case errors.As(err, &version):
		return &httpapi.QueryVersionMissing{ID: version.ID}
	case errors.As(err, &qe):
		return &httpapi.QueryRefused{Reason: string(qe.Reason), Message: qe.Message, SQLState: qe.SQLState, Value: qe.Value, RetryAfter: qe.RetryAfter}
	}
	return err
}

func (q *queryDesk) SavedQueries(ctx context.Context) ([]httpapi.SavedQueryInfo, error) {
	recs, err := q.svc.List(ctx)
	out := make([]httpapi.SavedQueryInfo, 0, len(recs))
	for _, r := range recs {
		out = append(out, savedInfo(r))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, queryRefusal(err)
}

func (q *queryDesk) SavedQuery(ctx context.Context, id string) (httpapi.SavedQueryInfo, error) {
	r, err := q.svc.Get(ctx, id)
	if err != nil {
		return httpapi.SavedQueryInfo{}, queryRefusal(err)
	}
	return savedInfo(r), nil
}

func (q *queryDesk) CheckSavedQuery(ctx context.Context, in httpapi.SavedQueryInput) (httpapi.SavedQueryVerdict, error) {
	doc, err := readDoc(in.Doc)
	if err != nil {
		return httpapi.SavedQueryVerdict{}, err
	}
	v, err := q.svc.Check(ctx, doc, in.CheckKG, in.Actor)
	if err != nil {
		return httpapi.SavedQueryVerdict{}, queryRefusal(err)
	}
	return httpapi.SavedQueryVerdict{Problems: queryProblems(v.Problems), Columns: queryColumns(v.Columns), MinGrade: v.MinGrade}, nil
}

// errSavedQueryByProposal is what a direct save is refused with when the saved queries are items of the definitions: a save is a proposal then (ADR-0208).
var errSavedQueryByProposal = kernel.Errorf(kernel.CodeConflict, "a saved query is changed by a proposal of the definitions, not saved directly")

// PlanSavedQuery implements httpapi.SavedQueryProposer.
func (q *queryDesk) PlanSavedQuery(ctx context.Context, id string, in httpapi.SavedQueryInput) (httpapi.SavedQueryPlan, error) {
	doc, err := readDoc(in.Doc)
	if err != nil {
		return httpapi.SavedQueryPlan{}, err
	}
	planned, err := q.svc.PlanSave(ctx, id, savedquery.SaveInput{Doc: doc, CheckKG: in.CheckKG, Actor: in.Actor, IfRevision: in.IfRevision})
	if errors.Is(err, savedquery.ErrNoDefinitions) {
		return httpapi.SavedQueryPlan{}, httpapi.ErrSavedQueryNotProposed
	}
	if err != nil {
		return httpapi.SavedQueryPlan{}, queryRefusal(err)
	}
	return httpapi.SavedQueryPlan{Name: planned.Change.Name, Body: planned.Change.Body, Title: planned.Title, New: planned.Change.MustBeNew, Unchanged: planned.Unchanged}, nil
}

// PlanDeleteSavedQuery implements httpapi.SavedQueryProposer.
func (q *queryDesk) PlanDeleteSavedQuery(ctx context.Context, id string) (httpapi.SavedQueryPlan, error) {
	planned, direct, err := q.svc.PlanDelete(ctx, id)
	if errors.Is(err, savedquery.ErrNoDefinitions) {
		return httpapi.SavedQueryPlan{}, httpapi.ErrSavedQueryNotProposed
	}
	if err != nil {
		return httpapi.SavedQueryPlan{}, queryRefusal(err)
	}
	return httpapi.SavedQueryPlan{Name: id, Remove: true, Title: planned.Title, Direct: direct}, nil
}

// FollowSavedQueries implements httpapi.SavedQueryProposer: the table follows the items of the main line.
func (q *queryDesk) FollowSavedQueries(ctx context.Context) error {
	return q.svc.Sync(ctx, "system")
}

func (q *queryDesk) SaveSavedQuery(ctx context.Context, id string, in httpapi.SavedQueryInput) (httpapi.SavedQueryInfo, error) {
	if q.svc.HasDefinitions() {
		return httpapi.SavedQueryInfo{}, errSavedQueryByProposal
	}
	doc, err := readDoc(in.Doc)
	if err != nil {
		return httpapi.SavedQueryInfo{}, err
	}
	save := savedquery.SaveInput{Doc: doc, CheckKG: in.CheckKG, Actor: in.Actor, IfRevision: in.IfRevision}
	var rec savedquery.Record
	if id == "" {
		rec, err = q.svc.Create(ctx, save)
	} else {
		rec, err = q.svc.Replace(ctx, id, save)
	}
	if err != nil {
		return httpapi.SavedQueryInfo{}, queryRefusal(err)
	}
	return savedInfo(rec), nil
}

func (q *queryDesk) DeleteSavedQuery(ctx context.Context, id, actor string) error {
	if q.svc.HasDefinitions() {
		if _, direct, err := q.svc.PlanDelete(ctx, id); err != nil || !direct {
			return errors.Join(queryRefusal(err), errSavedQueryByProposal)
		}
	}
	return queryRefusal(q.svc.Delete(ctx, id, actor))
}

func (q *queryDesk) RecheckSavedQueries(ctx context.Context, actor string) (httpapi.RecheckSummary, error) {
	if err := q.svc.Sync(ctx, actor); err != nil {
		return httpapi.RecheckSummary{}, queryRefusal(err)
	}
	sum, err := q.svc.Recheck(ctx, actor)
	if err == nil {
		err = q.svc.ReconcileEdges(ctx)
	}
	return httpapi.RecheckSummary{Checked: sum.Checked, Skipped: sum.Skipped, Broken: sum.Broken, Mended: sum.Mended}, queryRefusal(err)
}

func queryCallerOf(c httpapi.QueryCaller) queryexec.Caller {
	return queryexec.Caller{Account: c.Account, Human: c.Human, AdHoc: c.AdHoc}
}

func queryAnswerOf(res *queryexec.Result) httpapi.QueryAnswer {
	cols := make([]httpapi.QueryColumn, len(res.Columns))
	for i, name := range res.Columns {
		cols[i].Name = name
		if i < len(res.Types) {
			cols[i].Type = res.Types[i]
		}
	}
	return httpapi.QueryAnswer{Columns: cols, Rows: res.Rows, Truncated: res.Truncated, Hint: res.Hint, Generation: res.Generation, ChangeSeq: res.ChangeSeq,
		Watermark: res.Watermark, Pinned: res.Pinned, ElapsedMS: res.Elapsed.Milliseconds()}
}

func (q *queryDesk) RunSavedQuery(ctx context.Context, c httpapi.QueryCall) (httpapi.QueryAnswer, error) {
	res, _, err := q.svc.Run(ctx, savedquery.Call{ID: c.ID, KG: c.KG, Params: c.Params, MaxRows: c.MaxRows, Grade: c.Caller.Grade, Caller: queryCallerOf(c.Caller),
		Channel: queryexec.ChannelREST, Pin: pinOf(c.Pin)})
	if err != nil {
		return httpapi.QueryAnswer{}, queryRefusal(err)
	}
	return queryAnswerOf(res), nil
}

func (q *queryDesk) ExplainSavedQuery(ctx context.Context, c httpapi.QueryCall) (json.RawMessage, error) {
	plan, err := q.svc.Explain(ctx, savedquery.Call{ID: c.ID, KG: c.KG, Params: c.Params, MaxRows: c.MaxRows, Grade: c.Caller.Grade, Caller: queryCallerOf(c.Caller),
		Channel: queryexec.ChannelREST, Pin: pinOf(c.Pin)})
	if err != nil {
		return nil, queryRefusal(err)
	}
	return plan.JSON, nil
}

func adHocCallOf(c httpapi.AdHocCall) savedquery.AdHoc {
	return savedquery.AdHoc{KG: c.KG, SQL: c.SQL, Args: c.Args, MaxRows: c.MaxRows, Timeout: time.Duration(c.TimeoutMS) * time.Millisecond, Grade: c.Caller.Grade,
		Caller: queryCallerOf(c.Caller), Pin: pinOf(c.Pin)}
}

func pinOf(p httpapi.QueryPin) savedquery.Pin {
	return savedquery.Pin{VersionID: p.KGVersionID, ChangeSeq: p.ChangeSeq, Generation: p.Generation}
}

func (q *queryDesk) RunQuery(ctx context.Context, c httpapi.AdHocCall) (httpapi.QueryAnswer, error) {
	res, err := q.svc.RunAdHoc(ctx, adHocCallOf(c))
	if err != nil {
		return httpapi.QueryAnswer{}, queryRefusal(err)
	}
	return queryAnswerOf(res), nil
}

func (q *queryDesk) ExplainQuery(ctx context.Context, c httpapi.AdHocCall) (json.RawMessage, error) {
	plan, err := q.svc.ExplainAdHoc(ctx, adHocCallOf(c))
	if err != nil {
		return nil, queryRefusal(err)
	}
	return plan.JSON, nil
}

func edgeInfo(e savedquery.EdgeRecord) httpapi.EdgeDefinitionInfo {
	out := httpapi.EdgeDefinitionInfo{ID: e.Doc.ID, Title: e.Doc.Title, Description: e.Doc.Description, SQL: e.Doc.SQL, ItemID: e.ItemID, ContentHash: e.ContentHash, View: e.View, Revision: e.Revision}
	for _, k := range e.KGs {
		out.KGs = append(out.KGs, httpapi.EdgeKGInfo{KG: k.KG, State: k.State, MinGrade: k.MinGrade, Reason: k.Reason, CheckedAt: k.CheckedAt})
	}
	return out
}

// EdgeDefinitions implements httpapi.EdgeDefinitionReader: the edge definitions of the definition store with their state in every KG (REQ-600).
func (q *queryDesk) EdgeDefinitions(ctx context.Context) ([]httpapi.EdgeDefinitionInfo, error) {
	recs, err := q.svc.Edges(ctx)
	out := make([]httpapi.EdgeDefinitionInfo, 0, len(recs))
	for _, r := range recs {
		out = append(out, edgeInfo(r))
	}
	return out, queryRefusal(err)
}

// EdgeDefinition implements httpapi.EdgeDefinitionReader.
func (q *queryDesk) EdgeDefinition(ctx context.Context, id string) (httpapi.EdgeDefinitionInfo, error) {
	r, err := q.svc.Edge(ctx, id)
	if err != nil {
		return httpapi.EdgeDefinitionInfo{}, queryRefusal(err)
	}
	return edgeInfo(r), nil
}
