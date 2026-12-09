package queryexec

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// Path is the way a query reaches the executor (query-execution.md 1): the three paths of reading.
type Path string

// The paths. Only a person may use PathAdHoc, and only through REST.
const (
	PathBuiltin Path = "builtin" // the SQL is made by the server
	PathSaved   Path = "saved"   // SQL that a person wrote and saved as a definition
	PathAdHoc   Path = "adhoc"   // SQL a person writes for each call
)

// Channel is the interface the answer goes to, which sets the limits of the answer.
type Channel string

// The channels.
const (
	ChannelREST Channel = "rest"
	ChannelMCP  Channel = "mcp"
)

// The limits of the answer and of the time (query-execution.md 5). They are the starting values and a Config may change them.
const (
	MCPMaxRows         = 200
	RESTMaxRows        = 10000
	MCPMaxBytes        = 32 << 10 // about 8000 tokens
	RESTMaxBytes       = 16 << 20
	MaxRowBytes        = 1 << 20
	MaxSQLBytes        = 64 << 10
	AdHocTimeout       = 10 * time.Second
	AdHocTimeoutMax    = 30 * time.Second
	RESTTimeout        = 30 * time.Second
	MCPTimeout         = 10 * time.Second
	TransactionTimeout = 60 * time.Second
	TempFileBytes      = 2 << 30
	// DefaultPerAccount is how many queries of the same pool one account may run at once.
	DefaultPerAccount = 2
)

// Reason is why a call did not give rows. It is stable: a caller sorts the answer by it.
type Reason string

// The reasons.
const (
	ReasonRejected   Reason = "rejected"    // the screen refused the text
	ReasonForbidden  Reason = "forbidden"   // the caller may not use this path
	ReasonKilled     Reason = "killed"      // an operator turned the query off
	ReasonBusy       Reason = "busy"        // no place in the pool, or the account has its share
	ReasonTimeout    Reason = "timeout"     // a time limit passed
	ReasonDenied     Reason = "denied"      // the database refused a right: a function, a schema, a write
	ReasonResource   Reason = "resource"    // the disk or the memory limit of the database
	ReasonBudget     Reason = "budget"      // a graph function spent its budget of nodes
	ReasonRowTooBig  Reason = "row_too_big" // a row is bigger than the limit of a row
	ReasonNotFound   Reason = "not_found"   // the KG is not there, or is closed
	ReasonNotReady   Reason = "not_ready"   // the change number cannot be read
	ReasonDatabase   Reason = "database"    // the database answered with an error of the query
	ReasonCancelled  Reason = "cancelled"   // the caller went away
	ReasonUnhardened Reason = "unhardened"  // the functions that can do harm still run for everyone (Harden)
	ReasonInternal   Reason = "internal"
)

var reasonMessages = map[Reason]string{
	ReasonRejected:   "the query is refused",
	ReasonForbidden:  "this caller may not run this kind of query",
	ReasonKilled:     "this query is turned off",
	ReasonBusy:       "the server is busy with other queries; try again",
	ReasonTimeout:    "the query took longer than its time limit",
	ReasonDenied:     "the database does not allow the query",
	ReasonResource:   "the query used more of the disk or the memory than it may",
	ReasonBudget:     "the graph function visited more nodes than its budget",
	ReasonRowTooBig:  "a row of the answer is bigger than the limit of a row",
	ReasonNotFound:   "the KG is not there",
	ReasonNotReady:   "that change number cannot be read",
	ReasonDatabase:   "the database refused the query",
	ReasonCancelled:  "the call was cancelled",
	ReasonUnhardened: "the database is not prepared for free-form queries (the functions that can do harm still run for everyone)",
	ReasonInternal:   "the executor failed",
}

// Error is the one error of the executor. Message is fixed text of the executor's own; Value is what the database said, cleaned and cut, which may
// hold values of the data and so is shown as a value and never as text of the product (kg-mcp.md 4.3).
type Error struct {
	Reason   Reason
	SQLState string
	Message  string
	Value    string
	// RetryAfter is, for a busy answer, when it is worth trying again.
	RetryAfter time.Duration
	cause      error
}

func (e *Error) Error() string {
	s := string(e.Reason) + ": " + e.Message
	if e.SQLState != "" {
		s += " (" + e.SQLState + ")"
	}
	return s
}

// Unwrap is the error of the driver or the context that caused this one.
func (e *Error) Unwrap() error { return e.cause }

func newError(r Reason, cause error) *Error {
	return &Error{Reason: r, Message: reasonMessages[r], cause: cause}
}

// Request is one call.
type Request struct {
	Caller  Caller
	Path    Path
	Channel Channel
	KGNo    int64
	Grade   model.Sensitivity
	SQL     string
	Args    []any
	// SavedID is the id of the saved query, for its switch and the audit.
	SavedID string
	// MaxRows asks for fewer rows than the channel gives; Timeout asks for a shorter time (or, for a free-form query, a longer one up to its largest).
	MaxRows int
	Timeout time.Duration
}

// Caller is who asks. Account is the id the audit and the share of the pool are kept by; a free-form query needs a person (Human) who has the
// ability (AdHoc): the token of a service account never does, whatever role it has (query-execution.md 1).
type Caller struct {
	Account string
	Human   bool
	AdHoc   bool
}

// Result is what a query gave. Truncated says that the answer was cut at a limit and Hint how to narrow the query.
type Result struct {
	Columns   []string
	Rows      [][]any
	Truncated bool
	Hint      string
	// Generation and ChangeSeq are what the KG was when the query ran: the head row was read by the first statement of the same transaction. Watermark says
	// that the set of the query schema for a large apply was the one read, and ChangeSeq is then the change number the KG can be read to.
	Generation int64
	ChangeSeq  int64
	Watermark  bool
	Elapsed    time.Duration
}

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
	slots   map[pgconn.PoolKind]chan struct{}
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
	if cfg.Grace <= 0 {
		cfg.Grace = 2 * time.Second
	}
	if cfg.Clock == nil {
		cfg.Clock = kernel.SystemClock{}
	}
	e := &Executor{pool: cfg.Pool, cfg: cfg, audit: cfg.Audit, sw: cfg.Switches, clock: cfg.Clock,
		slots: map[pgconn.PoolKind]chan struct{}{}, perAcct: map[string]int{}}
	for _, k := range []pgconn.PoolKind{pgconn.ReadPool, pgconn.QueryPool} {
		e.slots[k] = make(chan struct{}, max(cfg.Pool.Size(k), 1))
	}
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
	return p
}

// Run runs one query and writes it to the audit, whatever came of it.
func (e *Executor) Run(ctx context.Context, req Request) (*Result, error) {
	start := e.clock.Now()
	hash := HashSQL(req.SQL)
	ev := Event{At: start, Account: req.Caller.Account, Path: req.Path, Channel: req.Channel, KGNo: req.KGNo, Grade: string(req.Grade),
		SQLHash: hash, SavedID: req.SavedID}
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
	switch r.Path {
	case PathBuiltin, PathSaved:
	case PathAdHoc:
		if !r.Caller.Human || !r.Caller.AdHoc {
			return forbid("a free-form query needs a person with that ability; a service account never has it")
		}
		if r.Channel == ChannelMCP {
			return forbid("an agent has no free-form query")
		}
	default:
		return forbid("the path is unknown")
	}
	if r.Channel != ChannelREST && r.Channel != ChannelMCP {
		return forbid("the channel is unknown")
	}
	return nil
}

// admit takes a place in the pool without waiting, and a share of the account. Both are given back by the function it returns. A pool that is
// full does not make a caller wait behind it: the answer is "busy" (REQ-584).
func (e *Executor) admit(kind pgconn.PoolKind, r Request) (func(), *Error) {
	busy := func(why string) *Error {
		x := newError(ReasonBusy, nil)
		x.Message += " (" + why + ")"
		x.RetryAfter = time.Second
		return x
	}
	key := string(kind) + "/" + r.Caller.Account
	e.mu.Lock()
	if e.perAcct[key] >= e.cfg.PerAccount {
		e.mu.Unlock()
		return nil, busy("the account has its share of queries running")
	}
	e.perAcct[key]++
	e.mu.Unlock()
	undo := func() {
		e.mu.Lock()
		if e.perAcct[key]--; e.perAcct[key] <= 0 {
			delete(e.perAcct, key)
		}
		e.mu.Unlock()
	}
	select {
	case e.slots[kind] <- struct{}{}:
	default:
		undo()
		return nil, busy("the pool is full")
	}
	return func() { <-e.slots[kind]; undo() }, nil
}

// installToken is the token of the installation that the names of the roles carry.
func (e *Executor) installToken(ctx context.Context) (string, error) {
	e.tokenMu.Lock()
	defer e.tokenMu.Unlock()
	if e.token != "" {
		return e.token, nil
	}
	var token string
	if err := e.pool.Handle(pgconn.ReadPool).QueryRowContext(ctx, `SELECT token FROM install_token WHERE id = 1`).Scan(&token); err != nil {
		return "", newError(ReasonInternal, err)
	}
	if err := pgschema.CheckInstallToken(token); err != nil {
		return "", newError(ReasonInternal, err)
	}
	e.token = token
	return token, nil
}

// head is what the first statement of the transaction reads of the KG.
type head struct {
	generation, applied, readable int64
	applyID, state                string
	closed                        bool
}

// execute is steps 3 to 9 of the executor.
func (e *Executor) execute(ctx context.Context, req Request, scr *Screened, kind pgconn.PoolKind, pl plan) (*Result, error) {
	runCtx := ctx
	if !e.cfg.noServerCancel {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, pl.timeout)
		defer cancel()
	}
	token, err := e.installToken(runCtx)
	if err != nil {
		return nil, e.failed(ctx, runCtx, err)
	}
	conn, err := e.pool.Handle(kind).Conn(runCtx)
	if err != nil {
		return nil, e.failed(ctx, runCtx, err)
	}
	discard := req.Path == PathAdHoc // the connection of a free-form query is closed after it, never given back
	defer func() {
		if discard {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
	}()
	tx, err := conn.BeginTx(runCtx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		discard = true
		return nil, e.failed(ctx, runCtx, err)
	}
	defer func() { _ = tx.Rollback() }()

	// The first statement reads the head of the KG, and in the same statement the limits of the transaction are set; the role is not the
	// grade's yet, because the head is in the storage schema that the role cannot read, and the limits that only the executor may set (the
	// temporary files) need the account of the executor.
	dbTime := pl.timeout + e.cfg.Grace
	if e.cfg.noServerCancel {
		dbTime = pl.timeout
	}
	var h head
	err = tx.QueryRowContext(runCtx, `SELECT h.generation, h.applied_seq, h.readable_through, h.apply_id, h.state,
		EXISTS (SELECT 1 FROM kg_catalog c WHERE c.kg_no = $1 AND (c.kg_id IN (SELECT kg_id FROM kg_deleting) OR c.kg_id IN (SELECT kg_id FROM kg_making))),
		set_config('statement_timeout', $2, true), set_config('transaction_timeout', $3, true),
		set_config('idle_in_transaction_session_timeout', $3, true), set_config('lock_timeout', '2000', true),
		set_config('temp_file_limit', $4, true)
		FROM `+pgschema.Qualified(pgschema.SchemaName(req.KGNo), pgschema.TableHead)+` h WHERE h.id = 1`,
		req.KGNo, millis(dbTime), millis(TransactionTimeout), strconv.FormatInt(e.cfg.TempFileBytes/1024, 10)).
		Scan(&h.generation, &h.applied, &h.readable, &h.applyID, &h.state, &h.closed, new(string), new(string), new(string), new(string), new(string))
	if err != nil {
		discard = true
		if errors.Is(err, sql.ErrNoRows) {
			return nil, newError(ReasonNotFound, err)
		}
		if state, _, _, ok := pgconn.ServerError(err); ok && (state == "3F000" || state == "42P01") {
			return nil, newError(ReasonNotFound, err)
		}
		return nil, e.failed(ctx, runCtx, err)
	}
	if h.closed {
		return nil, newError(ReasonNotFound, nil)
	}

	// REQ-627: a large apply is under way when the KG has an apply open or has written past what can be read; then the schemas of the set for a large apply
	// show the KG as of the read watermark.
	watermark := h.applyID != "" || h.applied > h.readable
	if scr != nil {
		if xe := scr.CheckSchemas(req.KGNo, req.Grade, watermark); xe != nil {
			return nil, xe
		}
	}
	role := pgschema.QuoteIdent(pgschema.QueryRoleName(token, req.KGNo, req.Grade))
	if _, err := tx.ExecContext(runCtx, "SET LOCAL ROLE "+role+"; SET LOCAL search_path = "+pgschema.SearchPath(req.KGNo, req.Grade, watermark)+
		"; SET LOCAL work_mem = '16MB'; SET LOCAL max_parallel_workers_per_gather = 0"); err != nil {
		discard = true
		return nil, e.failed(ctx, runCtx, err)
	}

	args := append(append([]any(nil), req.Args...), int64(pl.rows+1))
	rows, err := tx.QueryContext(runCtx, Wrap(scr.Text, len(req.Args)+1), args...)
	if err != nil {
		discard = true
		return nil, e.failed(ctx, runCtx, err)
	}
	defer rows.Close()
	res := &Result{Generation: h.generation, ChangeSeq: h.readable, Watermark: watermark}
	if res.Columns, err = rows.Columns(); err != nil {
		discard = true
		return nil, e.failed(ctx, runCtx, err)
	}
	total := 0
	for rows.Next() {
		if len(res.Rows) >= pl.rows {
			res.Truncated, discard = true, true
			break
		}
		vals := make([]any, len(res.Columns))
		ptrs := make([]any, len(vals))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			discard = true
			return nil, e.failed(ctx, runCtx, err)
		}
		size := 0
		for i, v := range vals {
			vals[i], size = plain(v, size)
		}
		if size > MaxRowBytes {
			discard = true
			return nil, newError(ReasonRowTooBig, nil)
		}
		if total+size > pl.bytes && len(res.Rows) > 0 {
			res.Truncated, discard = true, true
			break
		}
		total += size
		res.Rows = append(res.Rows, vals)
	}
	if !res.Truncated {
		if err := rows.Err(); err != nil {
			discard = true
			return nil, e.failed(ctx, runCtx, err)
		}
	}
	if res.Truncated {
		res.Hint = "the answer was cut at " + strconv.Itoa(len(res.Rows)) + " rows; narrow the query with WHERE, or take fewer columns, or add a LIMIT"
	}
	return res, nil
}

func millis(d time.Duration) string { return strconv.FormatInt(d.Milliseconds(), 10) }

// plain turns a value of the driver into one that a response can hold, and adds its size to the sum.
func plain(v any, size int) (any, int) {
	switch x := v.(type) {
	case nil:
		return nil, size + 1
	case string:
		return x, size + len(x)
	case []byte:
		if utf8.Valid(x) {
			return string(x), size + len(x)
		}
		return "\\x" + hex.EncodeToString(x), size + 2*len(x) + 2
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano), size + 32
	}
	return v, size + 16
}

// failed turns an error of the driver or of a context into the error of the executor.
func (e *Executor) failed(parent, run context.Context, err error) *Error {
	var xe *Error
	if errors.As(err, &xe) {
		return xe
	}
	if parent.Err() != nil {
		return newError(ReasonCancelled, err)
	}
	if run.Err() != nil && errors.Is(run.Err(), context.DeadlineExceeded) {
		return newError(ReasonTimeout, err)
	}
	state, msg, detail, ok := pgconn.ServerError(err)
	if !ok {
		if errors.Is(err, context.DeadlineExceeded) {
			return newError(ReasonTimeout, err)
		}
		return newError(ReasonInternal, err)
	}
	x := newError(reasonOf(state), err)
	x.SQLState = state
	x.Value = cleanValue(msg + " " + detail)
	return x
}

func reasonOf(state string) Reason {
	switch state {
	case "42501", "25006":
		return ReasonDenied
	case "57014", "25P03", "25P04", "57P01":
		return ReasonTimeout
	case "53400", "53100", "53200", "54000", "54001":
		return ReasonResource
	case pgschema.CodeBudgetSpent:
		return ReasonBudget
	case pgschema.CodeNotReadable:
		return ReasonNotReady
	}
	return ReasonDatabase
}

// cleanValue cuts what the database said to 200 characters of text that can be shown: a control character is a question mark.
func cleanValue(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == 200 {
			b.WriteString("...")
			break
		}
		if unicode.IsControl(r) || r == utf8.RuneError {
			r = '?'
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}
