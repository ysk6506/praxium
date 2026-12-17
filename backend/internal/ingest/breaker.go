package ingest

import (
	"sync"
	"time"
)

// The circuit breaker of a source (REQ-112): a source that failed several times in a row is left alone for a while, so that a source that
// is down is not asked again and again, and an account whose password was changed is not tried again and again until it is locked. After
// the wait one try is let through (half open): when it works the source is as it was, when it fails the wait starts over.
const (
	// BreakerThreshold is how many failures in a row open the breaker.
	BreakerThreshold = 5
	// BreakerCooldown is how long an open breaker waits before one try is let through.
	BreakerCooldown = 10 * time.Minute
)

// Breaker keeps the breakers of the sources of one server, in memory: a server that starts again starts with every breaker closed.
type Breaker struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	state     map[string]*breakerState
}

type breakerState struct {
	failures int
	until    time.Time // when the breaker lets one try through; zero while it is closed
	trial    bool      // a try that was let through is out
}

// NewBreaker makes the breakers; a value that is not set is the default.
func NewBreaker(threshold int, cooldown time.Duration) *Breaker {
	if threshold <= 0 {
		threshold = BreakerThreshold
	}
	if cooldown <= 0 {
		cooldown = BreakerCooldown
	}
	return &Breaker{threshold: threshold, cooldown: cooldown, state: map[string]*breakerState{}}
}

// Allow says whether the source may be reached now. When it may not, until is when a try is let through again. The first call after the
// wait is the try: it is let through and the breaker lets no other until it is told how it came out.
func (b *Breaker) Allow(source string, now time.Time) (ok bool, until time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.state[source]
	switch {
	case st == nil || st.until.IsZero():
		return true, time.Time{}
	case now.Before(st.until) || st.trial:
		return false, st.until
	}
	st.trial = true
	return true, time.Time{}
}

// Open says when a source that is cut off is let through again; ok is false for a source that is not cut off. It lets nothing through.
func (b *Breaker) Open(source string, now time.Time) (until time.Time, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if st := b.state[source]; st != nil && !st.until.IsZero() && (now.Before(st.until) || st.trial) {
		return st.until, true
	}
	return time.Time{}, false
}

// Record tells how a way to the source came out: a success closes the breaker, a failure counts, and enough failures in a row (or one
// failure of the try that was let through) open it.
func (b *Breaker) Record(source string, ok bool, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.state[source]
	if ok {
		delete(b.state, source)
		return
	}
	if st == nil {
		st = &breakerState{}
		b.state[source] = st
	}
	st.failures++
	if st.trial || st.failures >= b.threshold {
		st.until, st.trial = now.Add(b.cooldown), false
	}
}

// Reset closes the breaker of a source at once and says whether it was open (a person asks for it when the cause is mended).
func (b *Breaker) Reset(source string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, was := b.state[source]
	delete(b.state, source)
	return was
}
