package queryexec

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// head is what the first statement of the transaction reads of the KG.
type head struct {
	generation, applied, readable, floor int64
	applyID, state                       string
	closed                               bool
}

// attempt is one run of a query: its context, its connection and its transaction. Whatever goes wrong after the query was sent marks the
// connection to be closed, so that it is never given back to the pool with a state that the query may have changed.
type attempt struct {
	e       *Executor
	parent  context.Context // the context of the caller
	ctx     context.Context // the parent with the time of the executor
	req     Request
	scr     *Screened
	pl      plan
	conn    *sql.Conn
	tx      *sql.Tx
	discard bool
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
	a := &attempt{e: e, parent: ctx, ctx: runCtx, req: req, scr: scr, pl: pl}
	defer a.close()
	if err := a.open(kind); err != nil {
		return nil, err
	}
	h, err := a.readHead()
	if err != nil {
		return nil, err
	}
	res := &Result{Generation: h.generation, ChangeSeq: h.readable}
	watermark, err := a.point(h, res)
	if err != nil {
		return nil, err
	}
	if err := a.scope(watermark); err != nil {
		return nil, err
	}
	if err := a.enterRole(token, watermark); err != nil {
		return nil, err
	}
	if err := a.readRows(res); err != nil {
		return nil, err
	}
	return res, nil
}

// point is the point of the KG the call reads: its generation must be the one asked for, and the schemas of the set for a large apply show the KG as of
// the read watermark while a large apply is under way (REQ-627) or when the read is pinned (ADR-0198). It says whether the set for a large apply is read.
func (a *attempt) point(h head, res *Result) (bool, error) {
	if a.req.Generation != 0 && a.req.Generation != h.generation {
		return false, newError(ReasonGeneration, nil)
	}
	// REQ-627: a large apply is under way when the KG has an apply open or has written past what can be read
	watermark := h.applyID != "" || h.applied > h.readable
	res.Watermark = watermark
	if at := a.req.ReadAt; at > 0 {
		if err := a.pin(at, h, res); err != nil {
			return false, err
		}
		watermark = true
	}
	return watermark, nil
}

// pin holds the transaction to a change number the history still holds (ADR-0198): the schemas of the set for a large apply show the KG as of the number
// the setting names. The setting is set here, before the role, and no query of a caller can set it.
func (a *attempt) pin(at int64, h head, res *Result) error {
	if at > h.readable {
		return newError(ReasonNotReady, nil)
	}
	if at < h.floor {
		gone := newError(ReasonGone, nil)
		gone.Floor = h.floor
		// when the floor was applied is told with the refusal; a failure to read it is not worth another refusal
		var floorAt sql.NullTime
		if err := a.tx.QueryRowContext(a.ctx, `SELECT m.history_floor_at FROM kg_maintenance m JOIN kg_catalog c ON c.kg_id = m.kg_id WHERE c.kg_no = $1`, a.req.KGNo).Scan(&floorAt); err == nil {
			gone.FloorAt = floorAt.Time
		}
		return gone
	}
	if _, err := a.tx.ExecContext(a.ctx, `SELECT set_config('`+pgschema.PinSetting+`', $1, true)`, strconv.FormatInt(at, 10)); err != nil {
		return a.fail(err)
	}
	res.ChangeSeq, res.Watermark, res.Pinned = at, true, true
	return nil
}

// scope sets the row scope of a caller whose rows are cut (ADR-0204), before the role, as the pin is: no query of a caller can set it. A KG that has no
// scoped set (its model has no scope key) cannot serve such a caller, and the call is refused: a caller whose rows are cut never reads the usual set.
func (a *attempt) scope(watermark bool) error {
	if a.req.Scope == nil {
		return nil
	}
	var have bool
	if err := a.tx.QueryRowContext(a.ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname = $1)`,
		pgschema.ScopedSchemaName(a.req.KGNo, a.req.Grade, watermark)).Scan(&have); err != nil {
		return a.fail(err)
	}
	if !have {
		x := newError(ReasonForbidden, nil)
		x.Message += ": the KG has no scope key, so a read cut by conditions on scope keys has no schema to read"
		return x
	}
	if _, err := a.tx.ExecContext(a.ctx, `SELECT set_config('`+pgschema.RowScopeSetting+`', $1, true)`, a.req.Scope.Setting()); err != nil {
		return a.fail(err)
	}
	return nil
}

// fail marks the connection to be closed and turns the error of the driver or of a context into the error of the executor.
func (a *attempt) fail(err error) error {
	a.discard = true
	return a.e.failed(a.parent, a.ctx, err)
}

// open takes the connection and starts the read-only transaction. The connection of a free-form query is closed after it, never given back.
func (a *attempt) open(kind pgconn.PoolKind) error {
	conn, err := a.e.pool.Handle(kind).Conn(a.ctx)
	if err != nil {
		return a.e.failed(a.parent, a.ctx, err)
	}
	a.conn = conn
	a.discard = a.req.Path == PathAdHoc
	tx, err := conn.BeginTx(a.ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return a.fail(err)
	}
	a.tx = tx
	return nil
}

func (a *attempt) close() {
	if a.tx != nil {
		_ = a.tx.Rollback()
	}
	if a.conn == nil {
		return
	}
	if a.discard {
		_ = a.conn.Raw(func(any) error { return driver.ErrBadConn })
	}
	_ = a.conn.Close()
}

// readHead is the first statement of the transaction: it reads the head of the KG, and in the same statement the limits of the transaction are
// set. The role is not the grade's yet, because the head is in the storage schema that the role cannot read, and the limits that only the
// executor may set (the temporary files) need the account of the executor.
func (a *attempt) readHead() (head, error) {
	dbTime := a.pl.timeout + a.e.cfg.Grace
	if a.e.cfg.noServerCancel {
		dbTime = a.pl.timeout
	}
	var h head
	err := a.tx.QueryRowContext(a.ctx, `SELECT h.generation, h.applied_seq, h.readable_through, h.history_floor, h.apply_id, h.state,
		EXISTS (SELECT 1 FROM kg_catalog c WHERE c.kg_no = $1 AND (c.kg_id IN (SELECT kg_id FROM kg_deleting) OR c.kg_id IN (SELECT kg_id FROM kg_making))),
		set_config('statement_timeout', $2, true), set_config('transaction_timeout', $3, true),
		set_config('idle_in_transaction_session_timeout', $3, true), set_config('lock_timeout', '2000', true),
		set_config('temp_file_limit', $4, true)
		FROM `+pgschema.Qualified(pgschema.SchemaName(a.req.KGNo), pgschema.TableHead)+` h WHERE h.id = 1`,
		a.req.KGNo, millis(dbTime), millis(TransactionTimeout), strconv.FormatInt(a.e.cfg.TempFileBytes/1024, 10)).
		Scan(&h.generation, &h.applied, &h.readable, &h.floor, &h.applyID, &h.state, &h.closed, new(string), new(string), new(string), new(string), new(string))
	if err != nil {
		return h, a.headFailed(err)
	}
	if h.closed {
		return h, newError(ReasonNotFound, nil)
	}
	return h, nil
}

// headFailed says that the KG is not there when its schema or its head is not, and otherwise fails as any statement does.
func (a *attempt) headFailed(err error) error {
	a.discard = true
	if errors.Is(err, sql.ErrNoRows) {
		return newError(ReasonNotFound, err)
	}
	if state, _, _, ok := pgconn.ServerError(err); ok && (state == "3F000" || state == "42P01") {
		return newError(ReasonNotFound, err)
	}
	return a.e.failed(a.parent, a.ctx, err)
}

// enterRole checks the schemas the query names against the current set, then takes the role of the grade and its search path.
func (a *attempt) enterRole(token string, watermark bool) error {
	req := a.req
	if a.scr != nil {
		if xe := a.scr.CheckSchemas(req.KGNo, req.Grade, watermark, req.Scope != nil); xe != nil {
			return xe
		}
	}
	role := pgschema.QuoteIdent(pgschema.QueryRoleName(token, req.KGNo, req.Grade))
	path := pgschema.SearchPath(req.KGNo, req.Grade, watermark)
	if req.Scope != nil {
		path = pgschema.ScopedSearchPath(req.KGNo, req.Grade, watermark)
	}
	if _, err := a.tx.ExecContext(a.ctx, "SET LOCAL ROLE "+role+"; SET LOCAL search_path = "+path+
		"; SET LOCAL work_mem = '"+strconv.Itoa(workMem(req))+"MB'; SET LOCAL max_parallel_workers_per_gather = "+strconv.Itoa(parallel(req))); err != nil {
		return a.fail(err)
	}
	return nil
}

// readRows sends the wrapped query and reads its rows into the result, up to the limits of the plan.
func (a *attempt) readRows(res *Result) error {
	limit := int64(a.pl.rows + 1)
	if a.req.Mode == ModeDescribe {
		limit = 0
	}
	args := append(append([]any(nil), a.req.Args...), limit)
	text := Wrap(a.scr.Text, len(a.req.Args)+1)
	if a.req.Mode == ModeExplain {
		text = "EXPLAIN (FORMAT JSON) " + text
	}
	rows, err := a.tx.QueryContext(a.ctx, text, args...)
	if err != nil {
		return a.fail(err)
	}
	defer rows.Close()
	if res.Columns, err = rows.Columns(); err != nil {
		return a.fail(err)
	}
	if res.Types, err = typeNames(rows); err != nil {
		return a.fail(err)
	}
	if err := a.collect(rows, res); err != nil {
		return err
	}
	if res.Truncated {
		res.Hint = cutHint(len(res.Rows))
	}
	return nil
}

// collect reads rows until the limit of rows or of bytes: the rest of the rows is not read, and the connection is closed.
func (a *attempt) collect(rows *sql.Rows, res *Result) error {
	total := 0
	for rows.Next() {
		if len(res.Rows) >= a.pl.rows {
			a.cut(res)
			return nil
		}
		vals, size, err := scanRow(rows, len(res.Columns))
		if err != nil {
			return a.fail(err)
		}
		if size > MaxRowBytes {
			a.discard = true
			return newError(ReasonRowTooBig, nil)
		}
		if total+size > a.pl.bytes && len(res.Rows) > 0 {
			a.cut(res)
			return nil
		}
		total += size
		res.Rows = append(res.Rows, vals)
	}
	if err := rows.Err(); err != nil {
		return a.fail(err)
	}
	return nil
}

// typeNames are the names the database gives the types of the columns of the rows.
func typeNames(rows *sql.Rows) ([]string, error) {
	cts, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	out := make([]string, len(cts))
	for i, ct := range cts {
		out[i] = strings.ToLower(ct.DatabaseTypeName())
	}
	return out, nil
}

func (a *attempt) cut(res *Result) {
	res.Truncated, a.discard = true, true
}

func scanRow(rows *sql.Rows, n int) ([]any, int, error) {
	vals := make([]any, n)
	ptrs := make([]any, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, 0, err
	}
	size := 0
	for i, v := range vals {
		vals[i], size = plain(v, size)
	}
	return vals, size, nil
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

// workMem is the memory of one sort or hash for the call: the number the request asks for inside the bounds, else the default.
func workMem(r Request) int {
	if r.WorkMemMB < 1 {
		return DefaultWorkMemMB
	}
	return min(r.WorkMemMB, MaxWorkMemMB)
}

// parallel is the workers one node may start for the call: the number the request asks for inside the bounds, else none.
func parallel(r Request) int {
	return max(0, min(r.ParallelWorkers, MaxParallelWorkers))
}

// cutHint says that the answer was cut at n rows, and what to do about it, in the singular for one row (a max_rows of 1 is allowed).
func cutHint(n int) string {
	rows := strconv.Itoa(n) + " rows"
	if n == 1 {
		rows = "1 row"
	}
	return "The answer was cut at " + rows + "; narrow the query with WHERE, or take fewer columns, or add a LIMIT."
}
