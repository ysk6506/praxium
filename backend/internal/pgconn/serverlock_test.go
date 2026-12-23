package pgconn

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// serverLockPools opens two pools on one database, as two servers of one installation would.
func serverLockPools(t *testing.T) (*Pool, *Pool, string) {
	t.Helper()
	dsn := NewMigratedTestDatabase(t)
	var out []*Pool
	for i := 0; i < 2; i++ {
		p, err := Open(context.Background(), Config{DSN: dsn})
		noErr(t, "open", err)
		t.Cleanup(func() { _ = p.Close() })
		out = append(out, p)
	}
	return out[0], out[1], dsn
}

// serverLockPID is the backend of the connection that holds the lock of the database of p now (0: nobody holds it). pg_locks is one list for every
// database of the PostgreSQL server, and the tests of other packages that run at the same time hold the lock of the same key on databases of their own.
func serverLockPID(t *testing.T, p *Pool, key int64) int {
	t.Helper()
	var pid sql.NullInt64
	err := p.DB().QueryRowContext(context.Background(), `SELECT pid FROM pg_locks WHERE locktype = 'advisory' AND granted AND objsubid = 1`+
		` AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`+
		` AND classid::oid::bigint = (($1::bigint >> 32) & 4294967295) AND objid::oid::bigint = ($1::bigint & 4294967295)`, key).Scan(&pid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0
	}
	noErr(t, "find the holder", err)
	return int(pid.Int64)
}

// serverLockNeighbor takes the lock on another database of the same PostgreSQL, as the server of another installation does, and keeps it for the length of
// the test. It gives the pool of that database and the backend that holds the lock there. pg_locks lists the locks of every database of the server, so a
// case that reads it has to mean its own database: without a neighbor that holds the lock all along, whether it did was a matter of which other tests ran.
func serverLockNeighbor(t *testing.T) (*Pool, int) {
	t.Helper()
	p, _, _ := serverLockPools(t)
	held, err := p.TakeServerLock(context.Background(), ServerLockOptions{Wait: -1})
	noErr(t, "the server of the other installation", err)
	t.Cleanup(held.Release)
	pid := serverLockPID(t, p, ServerLockKey)
	if pid == 0 {
		t.Fatal("the server of the other installation does not hold its lock")
	}
	return p, pid
}

// [REQ-1190]
func TestASecondServerOnTheDatabaseIsRefusedAndTakesTheLockOnceTheFirstIsGone(t *testing.T) {
	ctx := context.Background()
	first, second, _ := serverLockPools(t)
	held, err := first.TakeServerLock(ctx, ServerLockOptions{Wait: -1})
	noErr(t, "the first server", err)

	_, err = second.TakeServerLock(ctx, ServerLockOptions{Wait: -1})
	wantCode(t, "the second server", err, kernel.CodeConflict)
	if !errors.Is(err, ErrServerLockHeld) {
		t.Fatalf("the refusal does not say who holds the lock: %v", err)
	}
	// the refusal says why and what to do
	for _, want := range []string{"another Praxium server", "replicas 1"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q lacks %q", err, want)
		}
	}

	held.Release()
	again, err := second.TakeServerLock(ctx, ServerLockOptions{Wait: -1})
	noErr(t, "the second server after the first ended", err)
	again.Release()
	held.Release() // twice is fine
}

// [REQ-1190]
func TestAServerThatStartsBeforeTheOldOneIsGoneWaitsForTheLock(t *testing.T) {
	ctx := context.Background()
	first, second, dsn := serverLockPools(t)
	held, err := first.TakeServerLock(ctx, ServerLockOptions{Wait: -1})
	noErr(t, "the first server", err)
	var released atomic.Bool
	go func() {
		time.Sleep(400 * time.Millisecond)
		released.Store(true)
		held.Release()
	}()
	got, err := second.TakeServerLock(ctx, ServerLockOptions{Wait: 10 * time.Second, Retry: 50 * time.Millisecond})
	noErr(t, "the new server of a rolling restart", err)
	defer got.Release()
	if !released.Load() {
		t.Fatal("it did not wait: the lock was taken before the first server let it go")
	}

	// the wait has a limit: a server that stays is not waited for for ever
	third, err := Open(ctx, Config{DSN: dsn})
	noErr(t, "open a third", err)
	defer func() { _ = third.Close() }()
	_, err = third.TakeServerLock(ctx, ServerLockOptions{Wait: 300 * time.Millisecond, Retry: 50 * time.Millisecond})
	wantCode(t, "a lock that stays held", err, kernel.CodeConflict)
}

type noticeLog struct {
	mu   sync.Mutex
	what []string
}

func (n *noticeLog) add(what string, _ error) {
	n.mu.Lock()
	n.what = append(n.what, what)
	n.mu.Unlock()
}

func (n *noticeLog) has(what string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, w := range n.what {
		if w == what {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 750; i++ {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("it did not happen in time: %s", what)
}

// [REQ-1190]
// The server asks whether it still holds the lock only when the test says so (the ticks), after the lock is gone from the database: with a ticker
// of its own it could ask while the cut connection was still ending, and a machine that runs other tests made the order of the case a matter of time.
func TestAServerThatLosesItsConnectionTakesTheLockAgain(t *testing.T) {
	ctx := context.Background()
	neighbor, neighborPID := serverLockNeighbor(t)
	first, _, _ := serverLockPools(t)
	if pid := serverLockPID(t, first, ServerLockKey); pid != 0 {
		t.Fatalf("the holder of the lock of another database, %d, is taken for one of this database", pid)
	}
	var log noticeLog
	ticks := make(chan time.Time)
	held, err := first.TakeServerLock(ctx, ServerLockOptions{Wait: -1, Retry: 20 * time.Millisecond, Notice: log.add, ticks: ticks})
	noErr(t, "take", err)
	defer held.Release()
	pid := serverLockPID(t, first, ServerLockKey)
	if pid == 0 {
		t.Fatal("nobody holds the lock")
	}
	var cut bool
	noErr(t, "cut the connection", first.DB().QueryRowContext(ctx, `SELECT pg_terminate_backend($1)`, pid).Scan(&cut))
	waitFor(t, "the cut connection has let the lock go", func() bool { return serverLockPID(t, first, ServerLockKey) == 0 })
	ticks <- time.Time{}
	waitFor(t, "the lock is taken again", func() bool { return log.has("lost") && log.has("retaken") })
	if now := serverLockPID(t, first, ServerLockKey); now == 0 || now == pid {
		t.Fatalf("the holder is %d after the cut of %d", now, pid)
	}
	select {
	case <-held.Lost():
		t.Fatal("the lock is lost although nobody else took it")
	default:
	}
	if now := serverLockPID(t, neighbor, ServerLockKey); now != neighborPID {
		t.Fatalf("the server of the other installation was held by %d and is held by %d", neighborPID, now)
	}
}

// [REQ-1190]
// The first server asks whether it still holds the lock only when the test says so (the ticks), so the order is the one of the case: its connection is
// cut, the other server takes the lock, and only then does the first one ask. With a ticker of its own the first server could ask, and take the lock
// again, before a second one that was slow to connect (a machine that runs other tests) had tried.
func TestAServerStopsWhenAnotherTookTheLockWhileItsConnectionWasCut(t *testing.T) {
	ctx := context.Background()
	neighbor, neighborPID := serverLockNeighbor(t)
	first, second, _ := serverLockPools(t)
	var log noticeLog
	ticks := make(chan time.Time)
	held, err := first.TakeServerLock(ctx, ServerLockOptions{Wait: -1, Retry: 20 * time.Millisecond, Notice: log.add, ticks: ticks})
	noErr(t, "take", err)
	defer held.Release()
	pid := serverLockPID(t, first, ServerLockKey)
	var cut bool
	noErr(t, "cut the connection", first.DB().QueryRowContext(ctx, `SELECT pg_terminate_backend($1)`, pid).Scan(&cut))
	// the other server takes the lock in the moment before the first one asks again
	var other *ServerLock
	var lastErr error
	waitFor(t, "the other server takes the lock", func() bool {
		other, lastErr = second.TakeServerLock(ctx, ServerLockOptions{Wait: -1})
		if lastErr != nil && !errors.Is(lastErr, ErrServerLockHeld) {
			t.Logf("the other server could not ask for the lock: %v", lastErr)
		}
		return lastErr == nil
	})
	defer other.Release()
	ticks <- time.Time{}
	select {
	case <-held.Lost():
	case <-time.After(15 * time.Second):
		t.Fatal("the first server was not told that it lost the lock")
	}
	if !errors.Is(held.Err(), ErrServerLockHeld) || !log.has("lost") || !log.has("taken by another") {
		t.Fatalf("the reason is %v, notices %v", held.Err(), log.what)
	}
	if now := serverLockPID(t, neighbor, ServerLockKey); now != neighborPID {
		t.Fatalf("the server of the other installation was held by %d and is held by %d", neighborPID, now)
	}
}

// [REQ-1192]
func TestTheKeyOfTheIDsOfEventsIsKeptAndEachStartIsCounted(t *testing.T) {
	ctx := context.Background()
	first, second, _ := serverLockPools(t)
	fresh := []byte("0123456789abcdef")
	key, epoch, err := first.EventLogState(ctx, fresh)
	noErr(t, "the first start", err)
	if string(key) != string(fresh) || epoch != 1 {
		t.Fatalf("the first start: %q %d", key, epoch)
	}
	// a later start, with another key to offer, gets the key that was kept and the next number
	key, epoch, err = second.EventLogState(ctx, []byte("fedcba9876543210"))
	noErr(t, "the second start", err)
	if string(key) != string(fresh) || epoch != 2 {
		t.Fatalf("the second start: %q %d", key, epoch)
	}
}
