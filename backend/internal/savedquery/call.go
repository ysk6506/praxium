package savedquery

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// Call is one call of a saved query: which, on which KG, the values, and who calls in which grade. The query runs in the role of that grade,
// whoever saved it (REQ-595).
type Call struct {
	ID      string
	KG      string
	Params  map[string]any
	MaxRows int
	Grade   model.Sensitivity
	Caller  queryexec.Caller
	Channel queryexec.Channel
}

// Run runs a saved query for a caller. A query that does not work now answers with a BrokenError; a value that is wrong is an InvalidError that
// names the param; a refusal of the executor is its own error, and one that the grade of the caller causes says so.
func (s *Service) Run(ctx context.Context, c Call) (*queryexec.Result, Record, error) {
	rec, named, args, kgNo, err := s.prepareCall(ctx, c)
	if err != nil {
		return nil, rec, err
	}
	req := saved(rec.Doc, named, target{kgNo, c.Grade, c.Caller.Account, args}, queryexec.ModeRun)
	req.Caller, req.SavedID = c.Caller, rec.Doc.ID
	if c.Channel != "" {
		req.Channel = c.Channel
	}
	if c.MaxRows > 0 {
		req.MaxRows = min(c.MaxRows, rec.Doc.Limits.MaxRows)
	}
	res, err := s.runner.Run(ctx, req)
	return res, rec, s.byGrade(err, rec, c.Grade)
}

// Explain gives the plan of a call and runs nothing (REQ-624).
func (s *Service) Explain(ctx context.Context, c Call) (Plan, error) {
	rec, named, args, kgNo, err := s.prepareCall(ctx, c)
	if err != nil {
		return Plan{}, err
	}
	req := saved(rec.Doc, named, target{kgNo, c.Grade, c.Caller.Account, args}, queryexec.ModeExplain)
	req.Caller, req.SavedID = c.Caller, rec.Doc.ID
	p, err := s.plan(ctx, req)
	return p, s.byGrade(err, rec, c.Grade)
}

func (s *Service) prepareCall(ctx context.Context, c Call) (Record, *queryexec.Named, []any, int64, error) {
	rec, err := s.read(ctx, c.ID)
	if err != nil {
		return rec, nil, nil, 0, err
	}
	if rec.Status == StatusBroken {
		return rec, nil, nil, 0, &BrokenError{ID: rec.ID(), Problems: Errors(rec.Problems)}
	}
	named, ps := rec.Doc.Validate()
	if errs := Errors(ps); len(errs) > 0 {
		return rec, nil, nil, 0, &BrokenError{ID: rec.ID(), Problems: errs}
	}
	args, ps := rec.Doc.Args(named.Names, c.Params)
	if len(ps) > 0 {
		return rec, nil, nil, 0, &InvalidError{Problems: ps}
	}
	kg := c.KG
	if kg == "" {
		kg = DefaultKG
	}
	no, err := s.KGNo(ctx, kg)
	return rec, named, args, no, err
}

// ID is the id of the saved query.
func (r Record) ID() string { return r.Doc.ID }

// byGrade says what a refusal of the database means when the caller has a lower grade than the query was saved to need: the columns it reads
// are not in the schema of that grade (REQ-595).
func (s *Service) byGrade(err error, rec Record, grade model.Sensitivity) error {
	xe, ok := err.(*queryexec.Error)
	if !ok || rec.MinGrade == "" || rank(grade) >= rank(model.Sensitivity(rec.MinGrade)) {
		return err
	}
	if xe.Reason != queryexec.ReasonDatabase && xe.Reason != queryexec.ReasonDenied {
		return err
	}
	out := *xe
	out.Reason = queryexec.ReasonDenied
	out.Message = "the query reads what only a caller of the grade " + rec.MinGrade + " may read, and this call has the grade " + string(grade)
	return &out
}

func rank(g model.Sensitivity) int {
	for i, x := range grades {
		if x == g {
			return i
		}
	}
	return -1
}

// AdHoc is a query a person writes for one call: the path of the free-form query (query-execution.md 1).
type AdHoc struct {
	KG      string
	SQL     string
	Args    []any
	MaxRows int
	Timeout time.Duration
	Grade   model.Sensitivity
	Caller  queryexec.Caller
}

// RunAdHoc runs a free-form query.
func (s *Service) RunAdHoc(ctx context.Context, a AdHoc) (*queryexec.Result, error) {
	return s.adhoc(ctx, a, queryexec.ModeRun)
}

// ExplainAdHoc gives the plan of a free-form query and runs nothing.
func (s *Service) ExplainAdHoc(ctx context.Context, a AdHoc) (Plan, error) {
	res, err := s.adhoc(ctx, a, queryexec.ModeExplain)
	if err != nil {
		return Plan{}, err
	}
	if len(res.Rows) == 0 || len(res.Rows[0]) == 0 {
		return Plan{}, kernel.Errorf(kernel.CodeInternal, "the database gave no plan")
	}
	text, _ := res.Rows[0][0].(string)
	return Plan{JSON: []byte(text)}, nil
}

func (s *Service) adhoc(ctx context.Context, a AdHoc, mode queryexec.Mode) (*queryexec.Result, error) {
	kg := a.KG
	if kg == "" {
		kg = DefaultKG
	}
	no, err := s.KGNo(ctx, kg)
	if err != nil {
		return nil, err
	}
	return s.runner.Run(ctx, queryexec.Request{Mode: mode, Caller: a.Caller, Path: queryexec.PathAdHoc, Channel: queryexec.ChannelREST, KGNo: no, Grade: a.Grade,
		SQL: a.SQL, Args: a.Args, MaxRows: a.MaxRows, Timeout: a.Timeout})
}
