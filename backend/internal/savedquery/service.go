package savedquery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// Runner is the query executor as this package uses it: the one way a query reaches the data.
type Runner interface {
	Run(ctx context.Context, req queryexec.Request) (*queryexec.Result, error)
}

// Config is what New needs.
type Config struct {
	Pool   *pgconn.Pool
	Runner Runner
	Clock  kernel.Clock
	Log    *slog.Logger
	// Defs is the definition store the saved queries live in (ADR-0195); nil keeps them in the table alone, as a server without a data folder does.
	Defs Definitions
}

// Service keeps the saved queries and runs them.
type Service struct {
	pool   *pgconn.Pool
	runner Runner
	clock  kernel.Clock
	log    *slog.Logger
	defs   Definitions
}

// New makes the service.
func New(cfg Config) (*Service, error) {
	if cfg.Pool == nil || cfg.Runner == nil || cfg.Clock == nil || cfg.Log == nil {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the saved queries need a pool, an executor, a clock and a log")
	}
	return &Service{pool: cfg.Pool, runner: cfg.Runner, clock: cfg.Clock, log: cfg.Log, defs: cfg.Defs}, nil
}

// InvalidError is a definition or a call that is wrong: every problem of it, with the place of each.
type InvalidError struct{ Problems []Problem }

func (e *InvalidError) Error() string {
	lines := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		lines[i] = p.Pointer + ": " + p.Message
	}
	return strings.Join(lines, "; ")
}

// BrokenError is a call of a saved query that does not work now (the check found why).
type BrokenError struct {
	ID       string
	Problems []Problem
}

func (e *BrokenError) Error() string {
	return "the saved query " + e.ID + " does not work with the model now"
}

// List gives the saved queries by id.
func (s *Service) List(ctx context.Context) ([]Record, error) { return s.list(ctx) }

// Get gives one saved query.
func (s *Service) Get(ctx context.Context, id string) (Record, error) { return s.read(ctx, id) }

// Delete takes a saved query away: its item is removed from the definition store, and its row with it.
func (s *Service) Delete(ctx context.Context, id, actor string) error {
	if s.defs != nil {
		return s.deleteItem(ctx, id, actor)
	}
	return s.remove(ctx, id)
}

// CodeKGNotFound is the code a KG that is not there carries. It is the value of graph.CodeKGNotFound (an adapter may not import the graph; a test
// keeps the two equal), which the answer of every KG route reads as "the KG does not exist".
const CodeKGNotFound kernel.Code = "graph_kg_not_found"

// KGNo is the number of the KG a name, an id or "main" stands for; a KG that is not there is CodeKGNotFound (the answer then says the KG does not exist, not
// that the saved query does not).
func (s *Service) KGNo(ctx context.Context, ref string) (int64, error) {
	var no int64
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT kg_no FROM kg_catalog WHERE kg_id = $1 OR name = $1 OR ($1 = 'main' AND role = 'production')
			ORDER BY kg_no LIMIT 1`, ref).Scan(&no)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, kernel.Errorf(CodeKGNotFound, "no KG %q", ref)
	}
	return no, err
}

// Verdict is what a check found of a definition.
type Verdict struct {
	Problems []Problem
	Columns  []Column
	MinGrade string
	Estimate Estimate
	// Named is the text with its placeholders, for the call that follows.
	named *queryexec.Named
}

var grades = []model.Sensitivity{model.SensitivityOpen, model.SensitivityRestricted, model.SensitivityConfidential}

// Check judges a definition without keeping it (saved-queries.md 3): the fields and the text, then the preparation by the database at each
// grade, the first that works being the lowest grade that can call the query, whose columns the query then has. kg is the KG it is prepared
// against ("" is main). The error is for a check that could not be made (the executor was busy, the database was lost); a definition that is
// wrong is a Verdict with problems.
func (s *Service) Check(ctx context.Context, doc Doc, kg, actor string) (*Verdict, error) {
	doc = doc.Normalize()
	named, ps := doc.Validate()
	v := &Verdict{Problems: ps, named: named}
	if len(Errors(ps)) > 0 {
		return v, nil
	}
	if kg == "" {
		kg = DefaultKG
	}
	no, err := s.KGNo(ctx, kg)
	if code := kernel.CodeOf(err); code == kernel.CodeNotFound || code == CodeKGNotFound {
		v.Problems = append(v.Problems, problem("/sql", CodeNoKG, "there is no KG %q to prepare the query against", kg))
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	return v, s.prepare(ctx, doc, v, no, actor)
}

// prepare asks the database about the query at each grade and keeps the first answer that is good.
func (s *Service) prepare(ctx context.Context, doc Doc, v *Verdict, kgNo int64, actor string) error {
	args := sampleArgs(doc, v.named.Names)
	var last *queryexec.Error
	for _, g := range grades {
		at := target{kgNo: kgNo, grade: g, actor: actor, args: args}
		res, err := s.runner.Run(ctx, saved(doc, v.named, at, queryexec.ModeDescribe))
		if err == nil {
			v.MinGrade, v.Columns = string(g), columnsOf(res)
			return s.estimate(ctx, doc, v, at)
		}
		var xe *queryexec.Error
		if !errors.As(err, &xe) || transient(xe.Reason) {
			return err
		}
		last = xe
	}
	p := problem("/sql", CodeSQLPrepare, "the database cannot prepare the query: %s", last.Value)
	p.SQLState = last.SQLState
	v.Problems = append(v.Problems, p)
	return nil
}

// transient says that a refusal of the executor is about the moment and not about the query.
func transient(r queryexec.Reason) bool {
	switch r {
	case queryexec.ReasonBusy, queryexec.ReasonTimeout, queryexec.ReasonCancelled, queryexec.ReasonInternal, queryexec.ReasonNotReady,
		queryexec.ReasonNotFound, queryexec.ReasonUnhardened, queryexec.ReasonKilled, queryexec.ReasonForbidden, queryexec.ReasonResource:
		return true
	}
	return false
}

func sampleArgs(doc Doc, names []string) []any {
	by := map[string]Param{}
	for _, p := range doc.Params {
		by[p.Name] = p
	}
	out := make([]any, len(names))
	for i, n := range names {
		out[i] = by[n].sample()
	}
	return out
}

// target is where and for whom a query is asked of the executor: the KG, the grade, the account and the values.
type target struct {
	kgNo  int64
	grade model.Sensitivity
	actor string
	args  []any
	scope *model.RowScope
}

func saved(doc Doc, named *queryexec.Named, at target, mode queryexec.Mode) queryexec.Request {
	req := queryexec.Request{Mode: mode, Caller: queryexec.Caller{Account: at.actor}, Path: queryexec.PathSaved, Channel: queryexec.ChannelREST, KGNo: at.kgNo, Grade: at.grade, Scope: at.scope,
		SQL: named.SQL, Args: at.args, MaxRows: doc.Limits.MaxRows, Timeout: time.Duration(doc.Limits.TimeoutMS) * time.Millisecond}
	if p := doc.Plan; p != nil {
		req.WorkMemMB, req.ParallelWorkers = p.WorkMemMB, p.ParallelWorkers
	}
	return req
}

func columnsOf(res *queryexec.Result) []Column {
	out := make([]Column, len(res.Columns))
	for i, c := range res.Columns {
		out[i] = Column{Name: c}
		if i < len(res.Types) {
			out[i].Type = res.Types[i]
		}
	}
	return out
}

// estimate asks for the plan at the grade that works and keeps the cost and the rows the database expects.
func (s *Service) estimate(ctx context.Context, doc Doc, v *Verdict, at target) error {
	est, err := s.plan(ctx, saved(doc, v.named, at, queryexec.ModeExplain))
	if err != nil {
		return nil // the estimate is a help; a plan that could not be asked for does not stop a save
	}
	v.Estimate = est.estimate()
	return nil
}

// Plan is the plan the database would run, as it gave it (EXPLAIN in JSON, with no ANALYZE: nothing was run).
type Plan struct {
	JSON json.RawMessage
}

func (p Plan) estimate() Estimate {
	var doc []struct {
		Plan struct {
			Cost float64 `json:"Total Cost"`
			Rows float64 `json:"Plan Rows"`
		} `json:"Plan"`
	}
	if json.Unmarshal(p.JSON, &doc) != nil || len(doc) == 0 {
		return Estimate{}
	}
	return Estimate{Cost: doc[0].Plan.Cost, Rows: doc[0].Plan.Rows}
}

func (s *Service) plan(ctx context.Context, req queryexec.Request) (Plan, error) {
	res, err := s.runner.Run(ctx, req)
	if err != nil {
		return Plan{}, err
	}
	if len(res.Rows) == 0 || len(res.Rows[0]) == 0 {
		return Plan{}, kernel.Errorf(kernel.CodeInternal, "the database gave no plan")
	}
	text, _ := res.Rows[0][0].(string)
	return Plan{JSON: json.RawMessage(text)}, nil
}

// SaveInput is a change that saves a query: who, the KG it is prepared against, and for a replace the revision the caller read.
type SaveInput struct {
	Doc     Doc
	CheckKG string
	Actor   string
	// IfRevision is, for Replace, the revision the caller read.
	IfRevision int64
}

// Create saves a new query when its check finds nothing wrong. A query with that id is a conflict.
func (s *Service) Create(ctx context.Context, in SaveInput) (Record, error) {
	return s.save(ctx, in, nil)
}

// Replace saves a new revision of a query when the revision the caller read is the one kept and the check finds nothing wrong.
func (s *Service) Replace(ctx context.Context, id string, in SaveInput) (Record, error) {
	old, err := s.read(ctx, id)
	if err != nil {
		return Record{}, err
	}
	if in.Doc.ID != id {
		return Record{}, &InvalidError{Problems: []Problem{problem("/id", CodeValue, "the id of a saved query is not changed: save a new query")}}
	}
	if in.IfRevision != old.Revision {
		return Record{}, &Stale{ID: id}
	}
	return s.save(ctx, in, &old)
}

func (s *Service) save(ctx context.Context, in SaveInput, old *Record) (Record, error) {
	doc := in.Doc.Normalize()
	v, err := s.Check(ctx, doc, in.CheckKG, in.Actor)
	if err != nil {
		return Record{}, err
	}
	if errs := Errors(v.Problems); len(errs) > 0 {
		return Record{}, &InvalidError{Problems: errs}
	}
	kg := in.CheckKG
	if kg == "" {
		kg = DefaultKG
	}
	now := s.clock.Now().UTC()
	rec := Record{Doc: doc, Revision: 1, Columns: nonNilColumns(v.Columns), MinGrade: v.MinGrade, Status: StatusOK, Problems: nonNilProblems(v.Problems),
		Estimate: v.Estimate, CheckedKG: kg, CheckedAt: now, CreatedBy: in.Actor, CreatedAt: now, UpdatedBy: in.Actor, UpdatedAt: now}
	if s.defs != nil {
		return s.saveItem(ctx, in, doc, rec, old)
	}
	if old == nil {
		return rec, s.refuse(s.insert(ctx, rec))
	}
	rec.Revision, rec.CreatedBy, rec.CreatedAt = old.Revision+1, old.CreatedBy, old.CreatedAt
	return rec, s.refuse(s.replace(ctx, rec, old.Revision))
}

// refuse turns the refusal of the store about the tool name into the problem of the definition.
func (s *Service) refuse(err error) error {
	var taken *ToolNameTaken
	if errors.As(err, &taken) {
		return &InvalidError{Problems: []Problem{problem("/id", CodeToolName, "%s", taken.Error())}}
	}
	return err
}

func nonNilColumns(c []Column) []Column {
	if c == nil {
		return []Column{}
	}
	return c
}

func nonNilProblems(p []Problem) []Problem {
	if p == nil {
		return []Problem{}
	}
	return p
}

// Summary is what a check of all the saved queries found.
type Summary struct {
	Checked int
	Broken  []string
	Mended  []string
	Skipped int
}

// Recheck prepares every saved query again against the model the KG has now (saved-queries.md 5): when the server starts and when the
// definitions change. A query that does not work any more is marked broken with the reason and answers a call with a fixed error; one that
// works again is mended. A check that could not be made leaves the query as it was.
func (s *Service) Recheck(ctx context.Context, actor string) (Summary, error) {
	var sum Summary
	recs, err := s.list(ctx)
	if err != nil {
		return sum, err
	}
	for _, rec := range recs {
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		if err := s.recheckOne(ctx, rec, actor, &sum); err != nil {
			sum.Skipped++
			s.log.Warn("a saved query could not be checked", slog.String("id", rec.Doc.ID), slog.String("error", err.Error()))
		}
	}
	return sum, nil
}

func (s *Service) recheckOne(ctx context.Context, rec Record, actor string, sum *Summary) error {
	v, err := s.Check(ctx, rec.Doc, rec.CheckedKG, actor)
	if err != nil {
		return err
	}
	for _, p := range v.Problems {
		if p.Code == CodeNoKG {
			return kernel.Errorf(kernel.CodeNotFound, "%s", p.Message) // the KG is not there now: that says nothing of the query
		}
	}
	sum.Checked++
	next := rec
	next.CheckedAt = s.clock.Now().UTC()
	next.Problems = nonNilProblems(v.Problems)
	if errs := Errors(v.Problems); len(errs) > 0 {
		next.Status = StatusBroken
		sum.Broken = append(sum.Broken, rec.Doc.ID)
	} else {
		next.Status, next.MinGrade, next.Columns = StatusOK, v.MinGrade, nonNilColumns(v.Columns)
		if rec.Status == StatusBroken {
			sum.Mended = append(sum.Mended, rec.Doc.ID)
		}
		next.Problems = append(next.Problems, drift(rec.Estimate, v.Estimate)...)
	}
	return s.keepCheck(ctx, next)
}

// driftFactor is how many times the rows or the cost of a plan may differ from what was written down when the query was saved before it is said.
const driftFactor = 10

// drift says a plan that is far from the estimate kept when the query was saved: the model, the data or the statistics changed enough that the
// cost or the rows are a different order of size (REQ-624).
func drift(was, now Estimate) []Problem {
	if was.Cost <= 0 || now.Cost <= 0 {
		return nil
	}
	if far(was.Cost, now.Cost) || (was.Rows >= 1 && now.Rows >= 1 && far(was.Rows, now.Rows)) {
		return []Problem{{Pointer: "/sql", Code: CodePlanDrift, Severity: SeverityWarning,
			Message: "the plan is far from what it was when the query was saved: look at the plan again"}}
	}
	return nil
}

func far(a, b float64) bool { return math.Max(a, b)/math.Min(a, b) >= driftFactor }
