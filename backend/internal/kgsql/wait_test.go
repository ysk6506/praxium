package kgsql

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/query"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// waitRig is the world of the reader with an executor of its own whose audit the test can read, on the real clock (a wait is a matter of time).
func waitRig(t *testing.T, maxWait time.Duration) (*rig, *Reader, *queryexec.MemoryAudit) {
	t.Helper()
	r := newRig(t, 3, 500)
	audit := queryexec.NewMemoryAudit(0)
	exec, err := queryexec.New(context.Background(), queryexec.Config{Pool: r.pool, Audit: audit, Clock: kernel.SystemClock{}})
	if err != nil {
		t.Fatal(err)
	}
	rd, err := New(Config{Exec: exec, Registry: r.reg, Resolve: Catalog(r.pool), Clock: kernel.SystemClock{}, MaxWait: maxWait})
	if err != nil {
		t.Fatal(err)
	}
	return r, rd, audit
}

func findAfter(seq int64, wait time.Duration) query.FindInput {
	return query.FindInput{Common: query.Common{KG: graph.MainAlias, Shape: query.ShapeItems, Limit: 1, MinSeq: seq, WaitTimeout: wait}}
}

// [REQ-222] [REQ-586]
// A wait for a change number is no read of the caller: the looks at the head of the KG go round the executor, so they write no line of the audit (a
// wait of seconds is not hundreds of lines) and the answer is the one of the read alone; the wait ends at the longest time the server allows, whatever
// wait_timeout the caller asked for (ADR-0209).
func TestAWaitForAChangeNumberWritesNoAuditLineAndEndsAtTheServerLimit(t *testing.T) {
	r, rd, audit := waitRig(t, 400*time.Millisecond)
	ctx := context.Background()
	if _, err := rd.Find(ctx, everything, findAfter(0, 0)); err != nil {
		t.Fatal(err)
	}
	plain := len(audit.Events())
	if plain == 0 {
		t.Fatal("a read is a line of the audit")
	}
	if _, err := rd.Find(ctx, everything, findAfter(r.head, time.Second)); err != nil {
		t.Fatalf("a change number that is readable: %v", err)
	}
	if got := len(audit.Events()); got != 2*plain {
		t.Errorf("a read that waited wrote %d lines, one without a wait wrote %d", got-plain, plain)
	}
	before := len(audit.Events())
	clock := kernel.SystemClock{}
	start := clock.Now()
	_, err := rd.Find(ctx, everything, findAfter(r.head+50, time.Hour))
	took := clock.Now().Sub(start)
	if kernel.CodeOf(err) != graph.CodeWaitTimeout {
		t.Fatalf("a change number that is never reached: %v", err)
	}
	if took < 300*time.Millisecond || took > 5*time.Second {
		t.Errorf("an hour was asked and the server limit is 400ms: it waited %v", took)
	}
	if got := len(audit.Events()); got != before {
		t.Errorf("about %d looks at the head were no read of the caller, yet %d lines were written", took/waitPoll, got-before)
	}
}

// [REQ-222]
// A wait ends at once when the request does: a caller that went away holds no wait for the time it asked.
func TestAWaitEndsWhenTheRequestEnds(t *testing.T) {
	r, rd, audit := waitRig(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	clock := kernel.SystemClock{}
	start := clock.Now()
	_, err := rd.Find(ctx, everything, findAfter(r.head+50, time.Minute))
	if took := clock.Now().Sub(start); !errors.Is(err, context.Canceled) || took > 3*time.Second {
		t.Fatalf("a request that ended: %v after %v", err, took)
	}
	if len(audit.Events()) != 0 {
		t.Errorf("no line for a wait that was cut: %d", len(audit.Events()))
	}
}

// waitForSpin waits until the spinning read runs on the database of the case, so that it holds the place of the queries before the crowd comes: how long it
// takes to get there is a matter of the machine. pg_stat_activity lists every database of the PostgreSQL server, and other packages spin the same text.
func waitForSpin(t *testing.T, p *pgconn.Pool, over <-chan struct{}) {
	t.Helper()
	ctx := context.Background()
	for {
		var n int
		err := p.DB().QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE state = 'active' AND query LIKE '%generate_series(1, 100000000000%'`+
			` AND pid <> pg_backend_pid() AND datname = current_database()`).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		select {
		case <-over: // the read is bounded by its time limit, so this wait is too
			t.Fatal("the spinning read ended before it was seen to run")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// [REQ-222] [REQ-584]
// A server with a read pool of two does not stall when many callers come at once: one read takes the place of the queries and holds its connection, and
// a crowd of waits for a change number and of reads arrives. Every one of them ends in a time the server bounds: a read is told "busy" (429) at once, a wait
// that is let in ends at the longest wait, the waits past the number the server allows are told "busy", and none of them waits for the connection of the read
// that runs (ADR-0220).
func TestACrowdOfWaitsAndReadsOnASmallPoolEndsWithoutAStall(t *testing.T) {
	r := newRig(t, 3, 500)
	ctx := context.Background()
	pool, err := pgconn.Open(ctx, pgconn.Config{DSN: r.dsn, ReadConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	exec, err := queryexec.New(ctx, queryexec.Config{Pool: pool, Audit: queryexec.NewMemoryAudit(0), Clock: kernel.SystemClock{}})
	if err != nil {
		t.Fatal(err)
	}
	rd, err := New(Config{Exec: exec, Registry: r.reg, Resolve: CatalogVia(pool, exec), Clock: kernel.SystemClock{}, MaxWait: 500 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	target, err := Catalog(pool)(ctx, graph.MainAlias)
	if err != nil {
		t.Fatal(err)
	}
	// the read that holds the place of the queries (a pool of two has one) for as long as the crowd runs
	spinning := make(chan struct{})
	go func() {
		defer close(spinning)
		_, _ = exec.Run(ctx, queryexec.Request{Caller: queryexec.Caller{Account: "spinner"}, Path: queryexec.PathSaved, Channel: queryexec.ChannelREST, KGNo: target.No,
			Grade: model.SensitivityConfidential, SQL: "SELECT count(*) FROM generate_series(1, 100000000000::bigint)", SavedID: "spin", Timeout: 4 * time.Second})
	}()
	waitForSpin(t, r.pool, spinning)

	const callers = 150
	var (
		wg                           sync.WaitGroup
		timedOut, busyWait, busyRead atomic.Int32
		other                        atomic.Int32
		slowest                      atomic.Int64
	)
	clock := kernel.SystemClock{}
	start := clock.Now()
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			waits := i%2 == 0
			in := findAfter(0, 0)
			if waits {
				in = findAfter(r.head+50, time.Hour)
			}
			who := everything
			who.Account = "caller-" + strconv.Itoa(i)
			begun := clock.Now()
			_, err := rd.Find(ctx, who, in)
			if took := clock.Now().Sub(begun).Milliseconds(); took > slowest.Load() {
				slowest.Store(took)
			}
			var refused *kgread.QueryRefused
			switch {
			case kernel.CodeOf(err) == graph.CodeWaitTimeout:
				timedOut.Add(1)
			case errors.As(err, &refused) && refused.Reason == string(queryexec.ReasonBusy) && waits:
				busyWait.Add(1)
			case errors.As(err, &refused) && refused.Reason == string(queryexec.ReasonBusy):
				busyRead.Add(1)
			default:
				other.Add(1)
				t.Errorf("caller %d (wait %v): %v", i, waits, err)
			}
		}()
	}
	wg.Wait()
	took := clock.Now().Sub(start)
	t.Logf("%d callers in %v (slowest %dms): %d waits ended at the longest wait, %d waits and %d reads were told busy", callers, took, slowest.Load(), timedOut.Load(), busyWait.Load(), busyRead.Load())
	if took > 8*time.Second || slowest.Load() > 6000 {
		t.Errorf("the crowd took %v, the slowest caller %dms: some of them stalled", took, slowest.Load())
	}
	if other.Load() != 0 || busyRead.Load() != callers/2 {
		t.Errorf("%d reads were told busy of %d (the place of the queries was taken), %d callers ended some other way", busyRead.Load(), callers/2, other.Load())
	}
	if busyWait.Load() == 0 || timedOut.Load() == 0 {
		t.Errorf("the waits past the limit of the server were not told busy, or none was let in: %d busy, %d timed out", busyWait.Load(), timedOut.Load())
	}
	<-spinning
	if _, err := rd.Find(ctx, everything, findAfter(0, 0)); err != nil {
		t.Errorf("a read after the crowd: %v", err)
	}
}
