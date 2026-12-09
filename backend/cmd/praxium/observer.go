package main

import (
	"context"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// cachedObserver keeps what an observer found for a KG for a short while, so that a read does not ask the store of the runs each time.
type cachedObserver struct {
	inner query.Observer
	ttl   time.Duration
	now   func() time.Time

	mu    sync.Mutex
	cache map[graph.KGID]observedAt
}

type observedAt struct {
	at   time.Time
	read map[string]time.Time
}

func newCachedObserver(inner query.Observer, now func() time.Time) *cachedObserver {
	return &cachedObserver{inner: inner, ttl: 30 * time.Second, now: now, cache: map[graph.KGID]observedAt{}}
}

func (o *cachedObserver) ObservedThrough(ctx context.Context, kg graph.KGID) (map[string]time.Time, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if c, ok := o.cache[kg]; ok && o.now().Sub(c.at) < o.ttl {
		return c.read, nil
	}
	read, err := o.inner.ObservedThrough(ctx, kg)
	if err != nil {
		return nil, err
	}
	o.cache[kg] = observedAt{at: o.now(), read: read}
	return read, nil
}

// observeRuns gives the queries, and the built-in reads of the desk, the last full read of each source, which the freshness of a value is told from
// (ADR-0199, ADR-0198); a server that does not hold the runs has none. The desk may be nil.
func observeRuns(q *query.Engine, desk *queryDesk, runs *ingestsvc.Service, now func() time.Time) *query.Engine {
	if runs == nil {
		return q
	}
	o := newCachedObserver(runs, now)
	desk.observe(o)
	return q.WithObserver(o)
}
