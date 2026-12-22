package queryexec

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

const spinRead = "SELECT count(*) FROM generate_series(1, 100000000000::bigint)"

// spinsRunning counts the spins that run on the database of the case. pg_stat_activity is one list for every database of the PostgreSQL server, and the
// tests of other packages that run at the same time spin the same text on databases of their own.
const spinsRunning = `SELECT count(*) FROM pg_stat_activity WHERE state = 'active' AND query LIKE '%generate_series(1, 100000000000%' AND pid <> pg_backend_pid()` +
	` AND datname = current_database()`

// spinOnTheReadPool keeps one read of the read pool busy for about three seconds and says when it runs.
func (w *world) spinOnTheReadPool(t *testing.T, e *Executor) *sync.WaitGroup {
	t.Helper()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = e.Run(context.Background(), Request{Caller: Caller{Account: "spinner"}, Path: PathSaved, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen,
			SQL: spinRead, SavedID: "spin", Timeout: 3 * time.Second})
	}()
	deadline := clk.Now().Add(5 * time.Second)
	for w.count(spinsRunning) < 1 {
		if clk.Now().After(deadline) {
			t.Fatal("the spin did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return &wg
}

// [REQ-584]
// The places of a read pool are counted once for the executors that share it, and the pool keeps a connection that no query takes: with a pool of two,
// one read takes the place of the queries, the next read of either executor is told "busy" at once instead of waiting for a connection, and the lookups
// that go round the executor (the look at the head of a KG, the token of the installation) are answered while that read runs (ADR-0220).
func TestReadsOfTwoExecutorsShareThePlacesOfThePoolAndLookupsHaveOneOfTheirOwn(t *testing.T) {
	w := newWorld(t, worldOpts{pool: pgconn.Config{ReadConns: 2}})
	second, err := New(context.Background(), Config{Pool: w.pool, Audit: w.audit, Lanes: w.exec.Lanes(), PerAccount: 8})
	if err != nil {
		t.Fatal(err)
	}
	spin := w.spinOnTheReadPool(t, w.exec)

	start := clk.Now()
	var wg sync.WaitGroup
	var busy atomic.Int32
	for i := 0; i < 20; i++ {
		e := w.exec
		if i%2 == 1 {
			e = second
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.Run(context.Background(), Request{Caller: Caller{Account: "svc"}, Path: PathBuiltin, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen,
				SQL: "SELECT 1"})
			if reasonOf2(err) == ReasonBusy {
				busy.Add(1)
			} else {
				t.Errorf("a read while the place of the pool was taken: %v", err)
			}
		}()
	}
	var looks sync.WaitGroup
	for i := 0; i < 40; i++ {
		looks.Add(1)
		go func() {
			defer looks.Done()
			if _, through, err := second.Readable(context.Background(), 1); err != nil || through != 5 {
				t.Errorf("a look at the head while the place of the pool was taken: %d %v", through, err)
			}
		}()
	}
	wg.Wait()
	looks.Wait()
	if busy.Load() != 20 {
		t.Errorf("%d of 20 reads were told busy", busy.Load())
	}
	if d := clk.Now().Sub(start); d > 2*time.Second {
		t.Errorf("the reads and the looks took %v while a read of the pool ran: they waited for its connection", d)
	}
	spin.Wait()
	if r, err := w.exec.Run(context.Background(), Request{Caller: Caller{Account: "svc"}, Path: PathBuiltin, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, SQL: "SELECT 1"}); err != nil || len(r.Rows) != 1 {
		t.Errorf("a read after the spin ended: %v", err)
	}
}

// [REQ-584]
// The looks that ask for the head of one KG at the same time are one look: a crowd of callers that wait for a change number is a look at a time for the
// database, and a caller whose context ends stops waiting without ending the look the others wait for.
func TestCallersThatLookAtTheSameKGShareOneLook(t *testing.T) {
	l := &Lanes{flights: map[int64]*flight{}}
	var calls atomic.Int32
	release := make(chan struct{})
	look := func() (int64, int64, error) {
		calls.Add(1)
		<-release
		return 3, 9, nil
	}
	var flights [20]*flight
	for i := range flights {
		flights[i] = l.share(7, look)
	}
	select {
	case <-flights[0].done:
		t.Fatal("the look ended before it was let go")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	for i, f := range flights {
		<-f.done
		if f != flights[0] || f.generation != 3 || f.got != 9 || f.err != nil {
			t.Fatalf("caller %d got %+v", i, f)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("20 callers made %d looks", calls.Load())
	}
	// a look that is over is not kept: the next caller looks again
	l.share(7, func() (int64, int64, error) { calls.Add(1); return 3, 10, nil })
	waitUntil(t, "the second look", func() bool { return calls.Load() == 2 })
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := clk.Now().Add(5 * time.Second)
	for !ok() {
		if clk.Now().After(deadline) {
			t.Fatalf("it did not happen in time: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// [REQ-584]
// The waits for a change number are counted for the server: the one past the number it allows is told "busy", and a wait that ends gives its place back.
// A caller whose context ends does not wait for a lookup place that is held.
func TestTheWaitsOfAServerAreCountedAndALookupPlaceIsWaitedForUntilTheContextEnds(t *testing.T) {
	w := newWorld(t)
	e, err := New(context.Background(), Config{Pool: w.pool, Audit: w.audit, Lanes: NewLanes(w.pool, 0, 2)})
	if err != nil {
		t.Fatal(err)
	}
	end1, err1 := e.BeginWait()
	_, err2 := e.BeginWait()
	_, err3 := e.BeginWait()
	if err1 != nil || err2 != nil || reasonOf2(err3) != ReasonBusy {
		t.Fatalf("three waits in a limit of two: %v %v %v", err1, err2, err3)
	}
	if x := err3.(*Error); x.RetryAfter <= 0 {
		t.Error("the busy answer has no hint of when to try again")
	}
	end1()
	if _, err := e.BeginWait(); err != nil {
		t.Errorf("a wait after one ended: %v", err)
	}

	// the places of the lookups: a pool of eight reads keeps two of them, and a third lookup waits for one
	big := newWorld(t, worldOpts{pool: pgconn.Config{ReadConns: 8}})
	held := make(chan struct{})
	for i := 0; i < 2; i++ {
		go func() {
			_ = big.exec.Lookup(context.Background(), func(context.Context) error { <-held; return nil })
		}()
	}
	waitUntil(t, "the two places are held", func() bool { return len(big.exec.Lanes().look) == 2 })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err = big.exec.Lookup(ctx, func(context.Context) error { t.Error("a lookup ran without a place"); return nil })
	var xe *Error
	if !errors.As(err, &xe) || xe.Reason != ReasonCancelled {
		t.Errorf("a lookup whose context ended while it waited: %v", err)
	}
	close(held)
}
