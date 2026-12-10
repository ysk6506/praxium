package queryexec

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// Config is what New needs.
type Config struct {
	Pool  *pgconn.Pool
	Audit Auditor
	// Switches is the list of the queries that are off (default an empty list the executor keeps).
	Switches *Switches
	// PerAccount is how many queries of one pool an account may run at once (default 2).
	PerAccount int
	// Grace is how much longer than the server's own time the database waits before it ends a statement (default 2 seconds): the two are a pair, and
	// the one that is first ends the query.
	Grace time.Duration
	// Clock is the time of the audit and of the elapsed time (default the system clock).
	Clock kernel.Clock
	// TempFileBytes is how much temporary file one query may write (default 2 GB); the database ends the query that writes more.
	TempFileBytes int64
	// PinnedReads is how many reads pinned to an older change number may run at once (default 2): they read the history as well, which costs more
	// than a read of the head (ADR-0198).
	PinnedReads int
	// Lanes are the places of the pool that the executors over it share (ADR-0220): give the places of the first executor to the next, so that a server
	// has the places of its read pool once. Default the places of a pool of its own.
	Lanes *Lanes
	// SkipHardenCheck leaves out the check that the dangerous functions have no right to run. Only a test of the check does.
	SkipHardenCheck bool

	// noServerCancel leaves the server's own cancel out so that a test can see the limits of the database alone.
	noServerCancel bool
}

// Executor runs the queries. Make one with New.
type Executor struct {
	pool    *pgconn.Pool
	cfg     Config
	audit   Auditor
	sw      *Switches
	clock   kernel.Clock
	lanes   *Lanes
	mu      sync.Mutex
	perAcct map[string]int
	tokenMu sync.Mutex
	token   string
}

// New makes an executor. It refuses a database that is not hardened (Harden): free-form queries never run where a call to pg_sleep or to a
// function of the large objects is allowed to everyone.
func New(ctx context.Context, cfg Config) (*Executor, error) {
	if cfg.Pool == nil || cfg.Audit == nil {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the executor needs a pool and an audit")
	}
	if cfg.Switches == nil {
		cfg.Switches = NewSwitches()
	}
	if cfg.PerAccount <= 0 {
		cfg.PerAccount = DefaultPerAccount
	}
	if cfg.TempFileBytes <= 0 {
		cfg.TempFileBytes = TempFileBytes
	}
	if cfg.PinnedReads <= 0 {
		cfg.PinnedReads = DefaultPinnedReads
	}
	if cfg.Grace <= 0 {
		cfg.Grace = 2 * time.Second
	}
	if cfg.Clock == nil {
		cfg.Clock = kernel.SystemClock{}
	}
	if cfg.Lanes == nil {
		cfg.Lanes = NewLanes(cfg.Pool, cfg.PinnedReads, 0)
	}
	e := &Executor{pool: cfg.Pool, cfg: cfg, audit: cfg.Audit, sw: cfg.Switches, clock: cfg.Clock, lanes: cfg.Lanes, perAcct: map[string]int{}}
	if !cfg.SkipHardenCheck {
		if err := CheckHardened(ctx, cfg.Pool.Handle(pgconn.QueryPool)); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// poolOf is the pool a path takes its connection from: the free-form queries have a pool of their own (REQ-584).
func poolOf(p Path) pgconn.PoolKind {
	if p == PathAdHoc {
		return pgconn.QueryPool
	}
	return pgconn.ReadPool
}

// plan is what a request is limited by.
type plan struct {
	timeout time.Duration
	rows    int
	bytes   int
}

func (e *Executor) planOf(r Request) plan {
	var p plan
	switch r.Channel {
	case ChannelMCP:
		p = plan{timeout: MCPTimeout, rows: MCPMaxRows, bytes: MCPMaxBytes}
	default:
		p = plan{timeout: RESTTimeout, rows: RESTMaxRows, bytes: RESTMaxBytes}
	}
	longest := p.timeout
	if r.Path == PathAdHoc {
		p.timeout, longest = AdHocTimeout, AdHocTimeoutMax
	}
	if r.Timeout > 0 {
		p.timeout = min(r.Timeout, longest)
	}
	if r.MaxRows > 0 {
		p.rows = min(r.MaxRows, p.rows)
	}
	if r.ReadAt > 0 {
		p.timeout = max(p.timeout/2, time.Second)
	}
	return p
}

// Run runs one query and writes it to the audit, whatever came of it.
func (e *Executor) Run(ctx context.Context, req Request) (*Result, error) {
	start := e.clock.Now()
	hash := HashSQL(req.SQL)
	ev := Event{At: start, Account: req.Caller.Account, Path: req.Path, Channel: req.Channel, KGNo: req.KGNo, Grade: string(req.Grade),
		SQLHash: hash, SavedID: req.SavedID, Mode: req.Mode, Scoped: req.Scope != nil}
	res, err := e.run(ctx, req, hash)
	ev.Elapsed = e.clock.Now().Sub(start)
	if err == nil {
		ev.Outcome, ev.Rows, ev.Truncated = OutcomeOK, len(res.Rows), res.Truncated
		res.Elapsed = ev.Elapsed
	} else {
		var xe *Error
		if errors.As(err, &xe) {
			ev.Reason, ev.SQLState, ev.Outcome = xe.Reason, xe.SQLState, outcomeOf(xe.Reason)
		} else {
			ev.Outcome = OutcomeError
		}
	}
	e.audit.Record(context.WithoutCancel(ctx), ev)
	if err != nil {
		return nil, err
	}
	return res, nil
}

func outcomeOf(r Reason) Outcome {
	switch r {
	case ReasonRejected, ReasonForbidden:
		return OutcomeRefused
	case ReasonKilled:
		return OutcomeKilled
	case ReasonBusy:
		return OutcomeBusy
	case ReasonTimeout:
		return OutcomeTimeout
	case ReasonDenied:
		return OutcomeDenied
	case ReasonResource, ReasonBudget, ReasonRowTooBig:
		return OutcomeLimit
	case ReasonCancelled:
		return OutcomeCancelled
	}
	return OutcomeError
}

func (e *Executor) run(ctx context.Context, req Request, hash string) (*Result, error) {
	if err := e.check(req); err != nil {
		return nil, err
	}
	if e.sw.Killed(req.SavedID, hash) {
		return nil, newError(ReasonKilled, nil)
	}
	ctx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	defer e.sw.track(req.SavedID, hash, cancelRun)()
	res, err := e.serve(ctx, req, hash)
	if err != nil && e.sw.Killed(req.SavedID, hash) {
		// an operator turned the query off while it ran: that is what ended it, whatever the driver said of the cancel
		return nil, newError(ReasonKilled, err)
	}
	return res, err
}

func (e *Executor) serve(ctx context.Context, req Request, hash string) (*Result, error) {
	var scr *Screened
	if req.Path == PathBuiltin {
		scr = &Screened{Text: strings.TrimRight(strings.TrimSpace(req.SQL), "; \t\r\n")}
	} else {
		var xe *Error
		if scr, xe = Screen(req.SQL, len(req.Args), MaxSQLBytes); xe != nil {
			return nil, xe
		}
	}
	kind := poolOf(req.Path)
	release, err := e.admit(kind, req)
	if err != nil {
		return nil, err
	}
	defer release()
	return e.execute(ctx, req, scr, kind, e.planOf(req))
}

// check is the first step: who may use which path (query-execution.md 1).
func (e *Executor) check(r Request) *Error {
	forbid := func(why string) *Error {
		x := newError(ReasonForbidden, nil)
		x.Message += ": " + why
		return x
	}
	if r.Caller.Account == "" {
		return forbid("the call has no account")
	}
	if r.KGNo < 1 {
		return newError(ReasonNotFound, nil)
	}
	if gradeRank(r.Grade) < 0 {
		return forbid("the grade is not one of the sensitivity grades")
	}
	if why := pathRefusal(r); why != "" {
		return forbid(why)
	}
	return nil
}

// pathRefusal says why the path, the channel and the mode of a call are not allowed, or "" when they are.
func pathRefusal(r Request) string {
	switch r.Path {
	case PathBuiltin, PathSaved:
	case PathAdHoc:
		if !r.Caller.Human || !r.Caller.AdHoc {
			return "a free-form query needs a person with that ability; a service account never has it"
		}
		if r.Channel == ChannelMCP {
			return "an agent has no free-form query"
		}
	default:
		return "the path is unknown"
	}
	if r.Channel != ChannelREST && r.Channel != ChannelMCP {
		return "the channel is unknown"
	}
	if r.Scope != nil && r.Mode == ModeExplain {
		// the plan of the database holds how many rows it expects of each table, before the scope cuts them: a count of what the caller may not read
		return "a caller whose rows are cut by conditions gets no plan"
	}
	return ""
}
