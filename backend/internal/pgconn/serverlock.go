package pgconn

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The lock of the server (ADR-0212): the closed beta supports one server on a database, and a second one is refused. The server holds a
// session advisory lock on a connection of its own for as long as it lives; the lock is the server's alone because the connection is
// never given back to a pool, and PostgreSQL drops it when the connection ends, so a server that dies leaves nothing behind to clean.
// This is the one session lock of the product (postgres-ha.md rule 6 forbids the rest), which is why this file is not scanned by
// SessionStateViolations.

// ServerLockKey is the key of the lock. It is one value for every installation: advisory locks are those of one database, so the key
// only has to tell this lock from the others of the product (catalogLockKey and the migration lock are transaction locks of other keys).
const ServerLockKey int64 = 0x7072617869756d53

// The times of the lock when the options give none.
const (
	// DefaultServerLockWait is how long a server that starts waits for the lock to be free: a rolling restart starts the new server before
	// the old one is gone (the longest the old one takes is terminationGracePeriodSeconds, 45 seconds, in the manifest of the install).
	DefaultServerLockWait = 60 * time.Second
	// DefaultServerLockRetry is how often the lock is tried again while it is waited for or retaken.
	DefaultServerLockRetry = time.Second
	// DefaultServerLockCheck is how often the server asks whether it still holds the lock.
	DefaultServerLockCheck = 5 * time.Second
)

// ErrServerLockHeld is the error of a lock that another server holds. Its code is kernel.CodeConflict.
var ErrServerLockHeld = errors.New("pgconn: another server holds the lock of this database")

// ServerLockOptions are the times of the lock; zero is the default. Wait is how long TakeServerLock waits for a lock another server
// holds (negative: not at all).
type ServerLockOptions struct {
	Wait, Retry, Check time.Duration
	// Key is the key of the lock; zero is ServerLockKey. Only the tests that make two servers on one database set it.
	Key int64
	// Notice is called when the lock is lost, taken again or found in the hands of another server, from the goroutine that watches it:
	// what is "lost" (the connection ended; the server goes on and tries to take the lock again), "retaken" or "taken by another" (the
	// server has to stop), with the error that says why.
	Notice func(what string, err error)

	// ticks, when it is set, is what asks whether the lock is still held, in place of a ticker of Check: a test that has to have two servers
	// meet in the one moment sends the ask itself, so that no timing decides who takes the lock first.
	ticks <-chan time.Time
}

func (o ServerLockOptions) resolve() ServerLockOptions {
	if o.Wait == 0 {
		o.Wait = DefaultServerLockWait
	}
	if o.Retry <= 0 {
		o.Retry = DefaultServerLockRetry
	}
	if o.Check <= 0 {
		o.Check = DefaultServerLockCheck
	}
	if o.Key == 0 {
		o.Key = ServerLockKey
	}
	if o.Notice == nil {
		o.Notice = func(string, error) {}
	}
	return o
}

// ServerLock is the lock of one server, held until Release. Lost says when another server took it.
type ServerLock struct {
	opts ServerLockOptions
	db   *sql.DB

	mu   sync.Mutex
	conn *sql.Conn

	lost     chan struct{}
	lostErr  error
	stopped  chan struct{}
	stopOnce sync.Once
	done     chan struct{}
}

// TakeServerLock takes the lock of the server on a connection of its own to the primary (the write connector of the pool, so it counts
// one connection beside the three pools). When another server holds it, the take is tried again every Retry for up to Wait, which is
// what lets a server of a rolling restart start while the old one goes down; after that it is a kernel.CodeConflict error that
// wraps ErrServerLockHeld. A server that got the lock keeps it: a goroutine asks every Check whether the connection still holds it, and
// when it does not (a failover, a network cut) takes it again; when another server took it in the meantime, Lost is closed and Err
// says so, which the server answers by stopping. The server goes on while the database cannot be reached: it cannot write either.
func (p *Pool) TakeServerLock(ctx context.Context, opts ServerLockOptions) (*ServerLock, error) {
	if p.closed.Load() {
		return nil, kernel.Errorf(kernel.CodeInternal, "the pool %q is not open", WritePool)
	}
	opts = opts.resolve()
	db := sql.OpenDB(p.db.conn)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(0)
	l := &ServerLock{opts: opts, db: db, lost: make(chan struct{}), stopped: make(chan struct{}), done: make(chan struct{})}
	if err := l.waitFor(ctx, opts.Wait); err != nil {
		_ = db.Close()
		return nil, err
	}
	go l.watch()
	return l, nil
}

// waitFor tries to take the lock until it has it, the wait is over (the error of the lock held) or the context ends. The wait is counted in
// tries, one every Retry, so that no clock is read (REQ-001).
func (l *ServerLock) waitFor(ctx context.Context, wait time.Duration) error {
	left := 0
	if wait > 0 {
		left = int(wait / l.opts.Retry)
	}
	for {
		held, err := l.try(ctx)
		switch {
		case err != nil:
			return kernel.Wrap(kernel.CodeInternal, err, "take the lock of the server")
		case held:
			return nil
		case left <= 0:
			return heldError()
		}
		left--
		select {
		case <-ctx.Done():
			return kernel.Wrap(kernel.CodeInternal, ctx.Err(), "wait for the lock of the server")
		case <-time.After(l.opts.Retry):
		}
	}
}

func heldError() error {
	return kernel.Wrap(kernel.CodeConflict, ErrServerLockHeld, "another Praxium server is running on this database "+
		"(the closed beta supports one server: StatefulSet replicas 1). Stop the other server, or scale to one replica, and start again")
}

// try asks for the lock on the connection of the lock and says whether it was given. A connection that did not get it is not kept.
func (l *ServerLock) try(ctx context.Context) (bool, error) {
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	var got bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, l.opts.Key).Scan(&got); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
		return false, err
	}
	if !got {
		_ = conn.Close()
		return false, nil
	}
	l.mu.Lock()
	l.conn = conn
	l.mu.Unlock()
	return true, nil
}

// holds says whether the connection still holds the lock: the lock is in the list of the locks of its own session.
func (l *ServerLock) holds(ctx context.Context) error {
	l.mu.Lock()
	conn := l.conn
	l.mu.Unlock()
	if conn == nil {
		return errors.New("no connection")
	}
	var n int
	err := conn.QueryRowContext(ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND pid = pg_backend_pid() AND granted AND objsubid = 1`+
		` AND classid::oid::bigint = (($1::bigint >> 32) & 4294967295) AND objid::oid::bigint = ($1::bigint & 4294967295)`, l.opts.Key).Scan(&n)
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("the connection does not hold the lock")
	}
	return nil
}

// watch asks every Check whether the lock is still held, and when it is not takes it again until it is, or another server has it.
func (l *ServerLock) watch() {
	defer close(l.done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-l.stopped
		cancel()
	}()
	ticks := l.opts.ticks
	if ticks == nil {
		tick := time.NewTicker(l.opts.Check)
		defer tick.Stop()
		ticks = tick.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
		askCtx, stop := context.WithTimeout(ctx, l.opts.Check)
		err := l.holds(askCtx)
		stop()
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		l.opts.Notice("lost", err)
		l.dropConn()
		if !l.retake(ctx) {
			return
		}
	}
}

// retake tries to take the lock again until it has it (true), another server has it (false, and Lost is closed) or the context ends.
func (l *ServerLock) retake(ctx context.Context) bool {
	for {
		held, err := l.try(ctx)
		switch {
		case ctx.Err() != nil:
			return false
		case err == nil && held:
			l.opts.Notice("retaken", nil)
			return true
		case err == nil:
			l.lostErr = heldError()
			l.opts.Notice("taken by another", l.lostErr)
			close(l.lost)
			return false
		}
		// the database cannot be reached: wait and try again; the server cannot write either
		select {
		case <-ctx.Done():
			return false
		case <-time.After(l.opts.Retry):
		}
	}
}

// dropConn throws the connection away: a connection that could not answer is closed, not given back.
func (l *ServerLock) dropConn() {
	l.mu.Lock()
	conn := l.conn
	l.conn = nil
	l.mu.Unlock()
	if conn != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}
}

// Lost is closed when another server took the lock after this one lost it. The server stops then (Err says why).
func (l *ServerLock) Lost() <-chan struct{} { return l.lost }

// Err is the reason Lost was closed, or nil.
func (l *ServerLock) Err() error {
	select {
	case <-l.lost:
		return l.lostErr
	default:
		return nil
	}
}

// Release lets the lock go: the watch ends and the connection is closed, which drops the lock. It is safe to call twice.
func (l *ServerLock) Release() {
	l.stopOnce.Do(func() { close(l.stopped) })
	<-l.watching()
	l.dropConn()
	_ = l.db.Close()
}

// watching is the channel that closes when the goroutine of the watch is over; a lock whose watch was never started (the take failed) has
// no goroutine to wait for.
func (l *ServerLock) watching() <-chan struct{} { return l.done }
