package queryexec

import (
	"context"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The places that every executor over one pool shares (ADR-0220). A pool of connections is what the reads of a server are short of, so the places are
// counted once for the pool and not for each executor: a server with two executors (the free-form and saved queries, the built-in reads) has the places
// of its read pool once, and "busy" is said before a request takes a connection, as REQ-584 asks.
//
// The read pool has a part that no query takes: the lookups that go round the executor (the look at the head of a KG that a wait for a change number
// repeats, the catalog that names the KG of a request, the token of the installation) use it, one at a time per connection kept for them. So a pool
// whose connections all run queries never leaves a lookup waiting for the end of a query, and a query never waits for a connection that a lookup
// holds: the two cannot hold each other. The looks of a wait for one KG are one look at a time, and the waits are counted, so that a crowd of waiting
// callers costs the database a look for the lot and the server a number of waits it chooses.

// DefaultMaxWaiters is how many waits for a change number may be under way at once on a server; the next one is answered busy. A wait costs no
// connection, only the request that holds it.
const DefaultMaxWaiters = 64

// lookWait is the longest a lookup waits for its place.
const lookWait = 5 * time.Second

// Lanes are the places of the pools of one database. Make them with NewLanes, or let New make them, and give them to the other executors over the same
// pool (Config.Lanes).
type Lanes struct {
	slots map[pgconn.PoolKind]chan struct{}
	pins  chan struct{}
	look  chan struct{}
	waits chan struct{}

	mu      sync.Mutex
	flights map[int64]*flight
}

// flight is one look at the head of a KG that is under way; the callers that come while it is share its answer.
type flight struct {
	done            chan struct{}
	generation, got int64
	err             error
}

// readReserve is how many connections of a read pool no query takes: a quarter of it, at least one; a pool of one connection has none to spare (its
// lookups wait for the connection, for as long as they may).
func readReserve(size int) int {
	if size < 2 {
		return 0
	}
	return max(1, size/4)
}

// NewLanes makes the places of a pool: the connections of the read pool less the ones that are kept for the lookups, and all of the pool of free-form
// queries; pinned reads at most pinned (default DefaultPinnedReads) and waits at most waiters (default DefaultMaxWaiters).
func NewLanes(pool *pgconn.Pool, pinned, waiters int) *Lanes {
	if pinned <= 0 {
		pinned = DefaultPinnedReads
	}
	if waiters <= 0 {
		waiters = DefaultMaxWaiters
	}
	readSize := pool.Size(pgconn.ReadPool)
	l := &Lanes{slots: map[pgconn.PoolKind]chan struct{}{}, pins: make(chan struct{}, pinned), look: make(chan struct{}, max(readReserve(readSize), 1)),
		waits: make(chan struct{}, waiters), flights: map[int64]*flight{}}
	l.slots[pgconn.ReadPool] = make(chan struct{}, max(readSize-readReserve(readSize), 1))
	l.slots[pgconn.QueryPool] = make(chan struct{}, max(pool.Size(pgconn.QueryPool), 1))
	return l
}

// busyError is the answer of a place that is not free: busy, with the hint to try again in a second.
func busyError(why string) *Error {
	x := newError(ReasonBusy, nil)
	x.Message += " (" + why + ")"
	x.RetryAfter = time.Second
	return x
}

// lookup runs fn in a place of the lookups: it waits for one for lookWait at most, and a place that does not come is "busy"; a context that ends
// ends the wait.
func (l *Lanes) lookup(ctx context.Context, fn func(context.Context) error) error {
	select {
	case l.look <- struct{}{}:
	default:
		wait, cancel := context.WithTimeout(ctx, lookWait)
		defer cancel()
		select {
		case l.look <- struct{}{}:
		case <-wait.Done():
			if ctx.Err() != nil {
				return newError(ReasonCancelled, ctx.Err())
			}
			return busyError("the lookups of the server are all running")
		}
	}
	defer func() { <-l.look }()
	return fn(ctx)
}

// share runs one look at the head of the KG for all the callers that ask for it at the same time.
func (l *Lanes) share(kgNo int64, look func() (generation, through int64, err error)) *flight {
	l.mu.Lock()
	if f, ok := l.flights[kgNo]; ok {
		l.mu.Unlock()
		return f
	}
	f := &flight{done: make(chan struct{})}
	l.flights[kgNo] = f
	l.mu.Unlock()
	go func() {
		f.generation, f.got, f.err = look()
		l.mu.Lock()
		delete(l.flights, kgNo)
		l.mu.Unlock()
		close(f.done)
	}()
	return f
}

// Lanes are the places of the pool of this executor, to give to another executor over the same pool.
func (e *Executor) Lanes() *Lanes { return e.lanes }

// Lookup runs a short read of the database that is no read of a caller (the catalog that names a KG): it takes a place of the lookups, and not one of
// the queries, so that a pool that is full of queries does not stop it. A place that does not come in time is the error "busy".
func (e *Executor) Lookup(ctx context.Context, fn func(context.Context) error) error {
	return e.lanes.lookup(ctx, fn)
}

// BeginWait counts one wait for a change number and gives the function that ends it; when the server has as many waits as it allows it is the error
// "busy" (REQ-584), so that the callers that wait cannot be more than the server can hold.
func (e *Executor) BeginWait() (func(), error) {
	select {
	case e.lanes.waits <- struct{}{}:
		return func() { <-e.lanes.waits }, nil
	default:
		return nil, busyError("as many reads as the server allows are waiting for a change number")
	}
}
