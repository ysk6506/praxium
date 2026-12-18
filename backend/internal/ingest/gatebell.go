package ingest

import (
	"context"
	"sync"
	"time"
)

// gateBell wakes the runs of this process that wait for the gate of a KG or for its lease when another run of the process lets go of them (ADR-0260). The waits poll
// by the rule of FlowWait and still do (a run of another server is not heard); the bell only keeps a run from lying idle for the rest of an interval
// with nothing in its way, which a reader would see as a run that is receiving and waits for nothing.
type gateBell struct {
	mu sync.Mutex
	ch chan struct{}
}

var gateRung gateBell

// heard is closed at the next ring.
func (b *gateBell) heard() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch == nil {
		b.ch = make(chan struct{})
	}
	return b.ch
}

// ring wakes every run that waits.
func (b *gateBell) ring() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch != nil {
		close(b.ch)
		b.ch = nil
	}
}

// sleepOrRing waits for d, or less when the context is canceled (its error) or the bell rings (true).
func (b *gateBell) sleepOrRing(ctx context.Context, d time.Duration) (bool, error) {
	rung := b.heard()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return false, nil
	case <-rung:
		return true, nil
	case <-ctx.Done():
		return false, context.Cause(ctx)
	}
}
