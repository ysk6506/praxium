package queryexec

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// clk is the clock of the tests: the code of this repository reads the time only through a kernel.Clock.
var clk kernel.Clock = kernel.SystemClock{}

var grades = []model.Sensitivity{model.SensitivityOpen, model.SensitivityRestricted, model.SensitivityConfidential}

// [REQ-581] [REQ-582] A query runs in the role of the grade, in a read-only repeatable-read transaction, with the search path of the grade, and
// the answer says what the KG was.
func TestExecARunIsAReadOnlyTransactionAsTheRoleOfTheGrade(t *testing.T) {
	w := newWorld(t)
	for _, g := range grades {
		r, err := w.raw(g, `SELECT current_user, current_setting('transaction_read_only'), current_setting('transaction_isolation'), current_setting('search_path')`)
		if err != nil {
			t.Fatalf("%s: %v", g, err)
		}
		row := r.Rows[0]
		if want := fmt.Sprintf("pq_%s_1_%s", w.token, g); row[0] != want {
			t.Errorf("%s: runs as %v, want %s", g, row[0], want)
		}
		if row[1] != "on" || row[2] != "repeatable read" {
			t.Errorf("%s: read only %v, isolation %v", g, row[1], row[2])
		}
		if !strings.HasPrefix(fmt.Sprint(row[3]), "q_1_"+string(g)) {
			t.Errorf("%s: the search path is %v", g, row[3])
		}
		if r.Generation != 1 || r.ChangeSeq != 5 || r.Watermark {
			t.Errorf("%s: the answer says generation %d, change %d, watermark %v", g, r.Generation, r.ChangeSeq, r.Watermark)
		}
	}
	r, err := w.ask(model.SensitivityOpen, `SELECT serial FROM machine WHERE id = $1`, int64(2))
	if err != nil || len(r.Rows) != 1 || r.Rows[0][0] != "SN-OPEN" {
		t.Fatalf("a query with an argument: %v %v", r, err)
	}
}

// [REQ-581] The limit and the end of the text: a closing semicolon is cut, and the rows never pass the limit.
func TestExecTheWrapperKeepsTheAnswerToTheLimitOfRows(t *testing.T) {
	w := newWorld(t)
	r, err := w.ask(model.SensitivityOpen, "SELECT n FROM generate_series(1, 100000) n;")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Rows) != RESTMaxRows || !r.Truncated || r.Hint == "" {
		t.Errorf("%d rows, truncated %v, hint %q", len(r.Rows), r.Truncated, r.Hint)
	}
	r, err = w.exec.Run(context.Background(), Request{Caller: person("alice"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen,
		SQL: "SELECT n FROM generate_series(1, 100) n", MaxRows: 7})
	if err != nil || len(r.Rows) != 7 || !r.Truncated {
		t.Errorf("a smaller limit: %v %v", r, err)
	}
	r, err = w.ask(model.SensitivityOpen, "SELECT n FROM generate_series(1, 3) n -- a comment at the end")
	if err != nil || len(r.Rows) != 3 || r.Truncated {
		t.Errorf("a comment at the end: %v %v", r, err)
	}
}

// [REQ-585] The answer of the channel of an agent has at most 200 rows and about 8000 tokens, a row has a limit of bytes, and a cut answer says so.
func TestExecTheAnswerIsCutByRowsAndByBytes(t *testing.T) {
	w := newWorld(t)
	r, err := w.saved(ChannelMCP, model.SensitivityOpen, "SELECT n FROM generate_series(1, 5000) n")
	if err != nil || len(r.Rows) != MCPMaxRows || !r.Truncated || !strings.Contains(r.Hint, "narrow") {
		t.Fatalf("rows on MCP: %d, %v, %v", len(r.Rows), r, err)
	}
	r, err = w.saved(ChannelMCP, model.SensitivityOpen, "SELECT n, repeat('x', 1000) FROM generate_series(1, 150) n")
	if err != nil || !r.Truncated || len(r.Rows) >= 40 || len(r.Rows) == 0 {
		t.Fatalf("bytes on MCP: %d rows, %v", len(r.Rows), err)
	}
	r, err = w.saved(ChannelREST, model.SensitivityOpen, "SELECT n FROM generate_series(1, 20000) n")
	if err != nil || len(r.Rows) != RESTMaxRows || !r.Truncated {
		t.Fatalf("rows on REST: %d, %v", len(r.Rows), err)
	}
	_, err = w.ask(model.SensitivityOpen, "SELECT repeat('x', 5000000)")
	if reasonOf2(err) != ReasonRowTooBig {
		t.Errorf("a row of 5 MB: %v", err)
	}
	// the one that follows runs: the connection that got the big row was closed, the pool gives a new one
	if r, err := w.ask(model.SensitivityOpen, "SELECT 1"); err != nil || len(r.Rows) != 1 {
		t.Errorf("the query after the big row: %v", err)
	}
}

// [REQ-583] A query that runs past its time is ended by the server's own cancel, and the next query gets a new connection.
func TestExecAQueryPastItsTimeIsCutAndThePoolGivesANewConnection(t *testing.T) {
	w := newWorld(t)
	spin := "SELECT count(*) FROM generate_series(1, 100000000000::bigint)"
	start := clk.Now()
	_, err := w.exec.Run(context.Background(), Request{Caller: person("alice"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, SQL: spin, Timeout: 600 * time.Millisecond})
	if reasonOf2(err) != ReasonTimeout {
		t.Fatalf("the spin: %v", err)
	}
	if d := clk.Now().Sub(start); d > 5*time.Second {
		t.Errorf("the query was ended after %v", d)
	}
	for i := 0; i < 3; i++ {
		if r, err := w.ask(model.SensitivityOpen, "SELECT 1"); err != nil || len(r.Rows) != 1 {
			t.Fatalf("the query after the cut: %v", err)
		}
	}
	if n := w.count(`SELECT count(*) FROM pg_stat_activity WHERE state = 'active' AND query LIKE '%generate_series(1, 100000000000%' AND pid <> pg_backend_pid()`); n != 0 {
		t.Errorf("%d sessions still run the spin", n)
	}
}

// [REQ-583] The database's own limits (statement_timeout and transaction_timeout) end a query when the server's cancel does not.
func TestExecTheTimeLimitsOfTheDatabaseEndAQueryWithoutTheServersCancel(t *testing.T) {
	w := newWorld(t, worldOpts{config: func(c *Config) { c.noServerCancel = true; c.Grace = time.Millisecond }})
	start := clk.Now()
	_, err := w.exec.Run(context.Background(), Request{Caller: person("alice"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen,
		SQL: "SELECT count(*) FROM generate_series(1, 100000000000::bigint)", Timeout: 700 * time.Millisecond})
	if reasonOf2(err) != ReasonTimeout || !strings.Contains(fmt.Sprint(err), "57014") {
		t.Fatalf("the spin: %v", err)
	}
	if d := clk.Now().Sub(start); d > 6*time.Second {
		t.Errorf("the query was ended after %v", d)
	}
	if r, err := w.ask(model.SensitivityOpen, "SELECT 1"); err != nil || len(r.Rows) != 1 {
		t.Fatalf("the query after the cut: %v", err)
	}
	// the transaction limit of the database is set to a minute, whatever the time of the query
	r, err := w.raw(model.SensitivityOpen, `SELECT current_setting('transaction_timeout'), current_setting('idle_in_transaction_session_timeout'), current_setting('temp_file_limit')`)
	if err != nil || r.Rows[0][0] != "1min" || r.Rows[0][1] != "1min" || r.Rows[0][2] != "2GB" {
		t.Errorf("the limits of the transaction: %v %v", r, err)
	}
}

// [REQ-583] [REQ-588] A query that fills the temporary files is ended at their limit of the database.
func TestExecAQueryThatFillsTheTemporaryFilesIsEnded(t *testing.T) {
	w := newWorld(t, worldOpts{config: func(c *Config) { c.TempFileBytes = 4 << 20 }})
	_, err := w.ask(model.SensitivityOpen, "SELECT n FROM generate_series(1, 5000000) n ORDER BY random() LIMIT 5")
	if reasonOf2(err) != ReasonResource || !strings.Contains(fmt.Sprint(err), "53400") {
		t.Fatalf("the sort: %v", err)
	}
	// an exploding recursion fills the files of the result of the outer query
	start := clk.Now()
	_, err = w.exec.Run(context.Background(), Request{Caller: person("alice"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, Timeout: 3 * time.Second,
		SQL: "WITH RECURSIVE r(n, s) AS (SELECT 1, ''::text UNION ALL SELECT n + 1, s || 'xxxxxxxxxxxxxxxxxxxx' FROM r) SELECT max(n) FROM r"})
	if rs := reasonOf2(err); rs != ReasonResource && rs != ReasonTimeout {
		t.Fatalf("the recursion: %v", err)
	}
	if d := clk.Now().Sub(start); d > 8*time.Second {
		t.Errorf("the recursion was ended after %v", d)
	}
	if r, err := w.ask(model.SensitivityOpen, "SELECT 1"); err != nil || len(r.Rows) != 1 {
		t.Fatalf("the query after the cut: %v", err)
	}
}

// [REQ-584] A free-form query's connection is closed after it; a saved query's goes back to the pool.
func TestExecTheConnectionOfAFreeFormQueryIsClosedAfterIt(t *testing.T) {
	w := newWorld(t)
	pid := func(ask func() (*Result, error)) string {
		r, err := ask()
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(r.Rows[0][0])
	}
	adhoc := func() (*Result, error) { return w.raw(model.SensitivityOpen, "SELECT pg_backend_pid()") }
	saved := func() (*Result, error) {
		// the screen refuses the name of the system function: what is looked at is the pool, so the statement goes to the executor as the screen would have passed it
		req := Request{Caller: Caller{Account: "svc"}, Path: PathSaved, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, SQL: "SELECT pg_backend_pid()", SavedID: "saved-1"}
		release, err := w.exec.admit(poolOf(req.Path), req)
		if err != nil {
			return nil, err
		}
		defer release()
		return w.exec.execute(context.Background(), req, &Screened{Text: req.SQL}, poolOf(req.Path), w.exec.planOf(req))
	}
	if a, b := pid(adhoc), pid(adhoc); a == b {
		t.Errorf("two free-form queries used the connection %s", a)
	}
	if a, b := pid(saved), pid(saved); a != b {
		t.Errorf("two saved queries used the connections %s and %s", a, b)
	}
}

// [REQ-584] A pool that is full answers busy at once and does not make the caller wait; an account has a share of its own; each kind of query has its
// own pool.
func TestExecAFullPoolAnswersBusyAtOnce(t *testing.T) {
	w := newWorld(t, worldOpts{pool: pgconn.Config{QueryConns: 2}, config: func(c *Config) { c.PerAccount = 1 }})
	spin := "SELECT count(*) FROM generate_series(1, 100000000000::bigint)"
	var wg sync.WaitGroup
	for _, who := range []string{"a", "b"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = w.exec.Run(context.Background(), Request{Caller: person(who), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, SQL: spin, Timeout: 2500 * time.Millisecond})
		}()
	}
	deadline := clk.Now().Add(5 * time.Second)
	for w.count(`SELECT count(*) FROM pg_stat_activity WHERE state = 'active' AND query LIKE '%generate_series(1, 100000000000%' AND pid <> pg_backend_pid()`) < 2 {
		if clk.Now().After(deadline) {
			t.Fatal("the two spins did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	start := clk.Now()
	_, err := w.exec.Run(context.Background(), Request{Caller: person("c"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, SQL: "SELECT 1"})
	if reasonOf2(err) != ReasonBusy {
		t.Fatalf("a third free-form query: %v", err)
	}
	if x := err.(*Error); x.RetryAfter <= 0 {
		t.Errorf("a busy answer has no hint of when to try again")
	}
	if d := clk.Now().Sub(start); d > time.Second {
		t.Errorf("the busy answer took %v", d)
	}
	// the account of a running query has its share: one at a time
	_, err = w.exec.Run(context.Background(), Request{Caller: person("a"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, SQL: "SELECT 1"})
	if reasonOf2(err) != ReasonBusy {
		t.Errorf("a second query of an account: %v", err)
	}
	// the saved queries have their own pool, and are not held by the free-form ones
	if r, err := w.saved(ChannelREST, model.SensitivityOpen, "SELECT 1"); err != nil || len(r.Rows) != 1 {
		t.Errorf("a saved query while the free-form pool is full: %v", err)
	}
	wg.Wait()
	if r, err := w.ask(model.SensitivityOpen, "SELECT 1"); err != nil || len(r.Rows) != 1 {
		t.Errorf("a query after the spins ended: %v", err)
	}
}

// [REQ-588] Another query runs while a query that is cut runs, and a query that is cut does not leave a session behind.
func TestExecOtherQueriesRunWhileAHeavyOneIsCut(t *testing.T) {
	w := newWorld(t)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = w.exec.Run(context.Background(), Request{Caller: person("heavy"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen,
			SQL: "SELECT count(*) FROM generate_series(1, 100000000000::bigint)", Timeout: time.Second})
	}()
	time.Sleep(200 * time.Millisecond)
	start := clk.Now()
	for i := 0; i < 5; i++ {
		if r, err := w.saved(ChannelREST, model.SensitivityOpen, "SELECT count(*) FROM machine"); err != nil || r.Rows[0][0] != int64(3) {
			t.Fatalf("a saved query during the spin: %v %v", r, err)
		}
	}
	if d := clk.Now().Sub(start); d > time.Second {
		t.Errorf("the saved queries were held %v by the spin", d)
	}
	wg.Wait()
}

// [REQ-586] Every call is in the audit with the caller, the path, the hash of the statement, the rows and the time; what an operator turned off is refused and
// the refusal is in the audit too.
func TestExecEveryCallIsAuditedAndAQueryThatIsOffIsRefused(t *testing.T) {
	w := newWorld(t)
	q := "SELECT id FROM machine ORDER BY id"
	if _, err := w.ask(model.SensitivityOpen, q); err != nil {
		t.Fatal(err)
	}
	if _, err := w.ask(model.SensitivityOpen, "SELECT set_config('role', 'x', false)"); reasonOf2(err) != ReasonRejected {
		t.Fatalf("a refused text: %v", err)
	}
	ev := w.audit.Events()
	if len(ev) != 2 {
		t.Fatalf("%d lines in the audit", len(ev))
	}
	if e := ev[0]; e.Account != "alice" || e.Path != PathAdHoc || e.SQLHash != HashSQL(q) || e.Rows != 3 || e.Outcome != OutcomeOK || e.KGNo != 1 || e.Elapsed < 0 || e.At.IsZero() {
		t.Errorf("the line of the run: %+v", e)
	}
	if e := ev[1]; e.Outcome != OutcomeRefused || e.Reason != ReasonRejected || e.SQLHash != HashSQL("SELECT set_config('role', 'x', false)") {
		t.Errorf("the line of the refusal: %+v", e)
	}
	// a saved query is turned off by its id
	w.exec.sw.KillSaved("saved-1")
	if _, err := w.saved(ChannelREST, model.SensitivityOpen, q); reasonOf2(err) != ReasonKilled {
		t.Fatalf("a saved query that is off: %v", err)
	}
	w.exec.sw.RestoreSaved("saved-1")
	if _, err := w.saved(ChannelREST, model.SensitivityOpen, q); err != nil {
		t.Fatalf("a saved query that is on again: %v", err)
	}
	// a free-form query is turned off by the hash of its statement, whatever the space around it
	w.exec.sw.KillHash(HashSQL(q))
	if _, err := w.ask(model.SensitivityOpen, "  "+q+" \n"); reasonOf2(err) != ReasonKilled {
		t.Fatalf("a statement that is off: %v", err)
	}
	if _, err := w.ask(model.SensitivityOpen, q+" DESC"); err != nil {
		t.Fatalf("another statement: %v", err)
	}
	killed := 0
	for _, e := range w.audit.Events() {
		if e.Outcome == OutcomeKilled {
			killed++
			if e.Reason != ReasonKilled {
				t.Errorf("a killed line has the reason %q", e.Reason)
			}
		}
	}
	if killed != 2 {
		t.Errorf("%d killed lines in the audit, want 2", killed)
	}
}

// A person with the ability may run a free-form query, a service account may not whatever it holds, and an agent has none.
func TestExecOnlyAPersonWithTheAbilityRunsAFreeFormQuery(t *testing.T) {
	w := newWorld(t)
	for name, c := range map[string]Caller{
		"a person without the ability": {Account: "p", Human: true},
		"a service account":            {Account: "s", Human: false, AdHoc: true},
		"no account":                   {Human: true, AdHoc: true},
	} {
		_, err := w.exec.Run(context.Background(), Request{Caller: c, Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, SQL: "SELECT 1"})
		if reasonOf2(err) != ReasonForbidden {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := w.exec.Run(context.Background(), Request{Caller: person("alice"), Path: PathAdHoc, Channel: ChannelMCP, KGNo: 1, Grade: model.SensitivityOpen, SQL: "SELECT 1"})
	if reasonOf2(err) != ReasonForbidden {
		t.Errorf("an agent: %v", err)
	}
	if _, err := w.exec.Run(context.Background(), Request{Caller: person("alice"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 9, Grade: model.SensitivityOpen, SQL: "SELECT 1"}); reasonOf2(err) != ReasonNotFound {
		t.Errorf("a KG that is not there: %v", err)
	}
}

// [REQ-627] The executor reads the head of the KG and takes the set of the query schema for a large apply while one is under way: the KG as of the read
// watermark, and a query that names the other set is refused.
func TestExecAQueryDuringALargeApplySeesTheKGAsOfTheReadWatermark(t *testing.T) {
	w := newWorld(t)
	count := "SELECT count(*) FROM machine"
	r, err := w.ask(model.SensitivityOpen, count)
	if err != nil || r.Rows[0][0] != int64(3) || r.Watermark {
		t.Fatalf("in rest: %v %v", r, err)
	}
	// the apply writes past what can be read
	w.head(1, 7, 3)
	r, err = w.ask(model.SensitivityOpen, count)
	if err != nil || r.Rows[0][0] != int64(2) || !r.Watermark || r.ChangeSeq != 3 {
		t.Fatalf("during the apply: %v %v", r, err)
	}
	if r, err = w.raw(model.SensitivityOpen, "SELECT current_setting('search_path')"); err != nil || !strings.Contains(fmt.Sprint(r.Rows[0][0]), "q_1_open_w") {
		t.Errorf("the search path of the apply: %v %v", r, err)
	}
	if r, err = w.ask(model.SensitivityConfidential, "SELECT count(*) FROM q_1_open_w.machine"); err != nil || r.Rows[0][0] != int64(2) {
		t.Errorf("the schema of the set for the apply: %v %v", r, err)
	}
	if _, err = w.ask(model.SensitivityOpen, "SELECT count(*) FROM q_1_open.machine"); reasonOf2(err) != ReasonRejected {
		t.Errorf("the schema of the other set during the apply: %v", err)
	}
	// an apply that is open but has written nothing past the readable number counts as under way too
	w.head(1, 3, 3)
	w.run(fmt.Sprintf(`UPDATE %s SET apply_id = 'a-1'`, w.tbl(1, "head")))
	if r, err = w.ask(model.SensitivityOpen, count); err != nil || !r.Watermark {
		t.Errorf("an open apply: %v %v", r, err)
	}
	w.run(fmt.Sprintf(`UPDATE %s SET apply_id = ''`, w.tbl(1, "head")))
	w.head(1, 5, 5)
	if r, err = w.ask(model.SensitivityOpen, count); err != nil || r.Rows[0][0] != int64(3) || r.Watermark {
		t.Errorf("after the apply: %v %v", r, err)
	}
	if _, err = w.ask(model.SensitivityOpen, "SELECT count(*) FROM q_1_open_w.machine"); reasonOf2(err) != ReasonRejected {
		t.Errorf("the schema of the set for the apply when none is under way: %v", err)
	}
}

// [REQ-129] [REQ-237] A read pinned to a change number sees the KG as of it, in the set for a large apply, and says so; a change number the KG has not reached or the
// history no longer holds is refused, and so is a generation that is not the one the caller expects.
func TestExecAReadPinnedToAChangeNumberSeesTheKGAsOfItAndNoCallerCanMoveThePin(t *testing.T) {
	w := newWorld(t)
	count := "SELECT count(*) FROM machine"
	pin := func(at, gen int64, q string) (*Result, error) {
		return w.exec.Run(context.Background(), Request{Caller: Caller{Account: "svc"}, Path: PathBuiltin, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen,
			SQL: q, ReadAt: at, Generation: gen})
	}
	for at, want := range map[int64]int64{1: 1, 3: 2, 4: 2, 5: 3} {
		r, err := pin(at, 1, count)
		if err != nil || r.Rows[0][0] != want || !r.Pinned || !r.Watermark || r.ChangeSeq != at {
			t.Errorf("pinned to %d: %v %v, want %d machines", at, r, err, want)
		}
	}
	if r, err := pin(0, 0, count); err != nil || r.Pinned || r.Rows[0][0] != int64(3) {
		t.Errorf("not pinned: %v %v", r, err)
	}
	if _, err := pin(6, 0, count); reasonOf2(err) != ReasonNotReady {
		t.Errorf("a change number the KG has not reached: %v", err)
	}
	w.run(fmt.Sprintf(`UPDATE %s SET history_floor = 2`, w.tbl(1, "head")))
	if _, err := pin(1, 0, count); reasonOf2(err) != ReasonGone {
		t.Errorf("a change number under the floor of the history: %v", err)
	}
	if _, err := pin(3, 7, count); reasonOf2(err) != ReasonGeneration {
		t.Errorf("another generation: %v", err)
	}
	// a free-form query cannot move the pin, by the text or by the database alone
	for _, q := range []string{"SELECT set_config('praxium.read_at', '1', true)", "SELECT current_setting('praxium.read_at')"} {
		r, err := w.ask(model.SensitivityOpen, q)
		if err == nil && q[7] == 's' {
			t.Errorf("%s was let through: %v", q, r)
		}
	}
	if _, err := w.raw(model.SensitivityOpen, "SELECT set_config('praxium.read_at', '1', true)"); reasonOf2(err) != ReasonDenied {
		t.Errorf("the database lets a query move the pin: %v", err)
	}
	// only so many pinned reads run at once
	w.exec.lanes.pins <- struct{}{}
	w.exec.lanes.pins <- struct{}{}
	if _, err := pin(3, 0, count); reasonOf2(err) != ReasonBusy {
		t.Errorf("more pinned reads than may run: %v", err)
	}
	if r, err := pin(0, 0, count); err != nil || r.Rows[0][0] != int64(3) {
		t.Errorf("a read of the head while the pinned reads are full: %v %v", r, err)
	}
}

// [REQ-222] [REQ-586]
// Readable is the look at the head of a KG that a wait for a change number takes: it says the generation and the change number the KG is readable through,
// and it is no read of a caller, so it writes no line of the audit; a KG that is not there is not_found, and a context that has ended ends the look.
func TestExecReadableLooksAtTheHeadAndWritesNoAuditLine(t *testing.T) {
	w := newWorld(t)
	gen, through, err := w.exec.Readable(context.Background(), 1)
	if err != nil || gen != 1 || through != 5 {
		t.Fatalf("the head of KG 1: generation %d through %d, %v", gen, through, err)
	}
	if n := len(w.audit.Events()); n != 0 {
		t.Errorf("a look at the head is no read of a caller: %d lines", n)
	}
	for _, no := range []int64{0, 99} {
		var xe *Error
		if _, _, err = w.exec.Readable(context.Background(), no); !errors.As(err, &xe) || xe.Reason != ReasonNotFound {
			t.Errorf("KG %d: %v", no, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var xe *Error
	if _, _, err = w.exec.Readable(ctx, 1); !errors.As(err, &xe) || xe.Reason != ReasonCancelled {
		t.Errorf("a context that has ended: %v", err)
	}
}
