package kgread

import (
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The limits of an account (REQ-513, REQ-519; kg-mcp.md 9): how many requests it may make in a minute, how many it may run at once, and how many
// objects it may read in an hour. They are of the account and not of the token, so that an account cannot raise its limit by asking for more
// tokens, and one place keeps them for every adapter. A call over a limit is not made to wait: it is answered at once with the code of the
// catalogue and the seconds after which it is worth trying again. The numbers are settings; a zero turns that limit off. They live in the memory
// of the process, so they are exact for one instance (defaults.md says "one instance").

// LimitSettings are the numbers of the limits. A zero is no limit.
type LimitSettings struct {
	// Concurrent is how many calls of one account may run at the same time.
	Concurrent int
	// PerMinute is how many calls of one account may start in a minute.
	PerMinute int
	// ObjectsPerHour is how many objects one account may read in an hour (find, get, neighbors and the rows of a query count).
	ObjectsPerHour int
}

// DefaultLimitSettings are the starting numbers, to be measured with real agents (kg-mcp.md 7).
var DefaultLimitSettings = LimitSettings{Concurrent: 4, PerMinute: 120, ObjectsPerHour: 20000}

// Enforced says whether any limit is on.
func (s LimitSettings) Enforced() bool {
	return s.Concurrent > 0 || s.PerMinute > 0 || s.ObjectsPerHour > 0
}

// AccountLimits keeps the counts. It is safe for concurrent use.
type AccountLimits struct {
	set   LimitSettings
	clock kernel.Clock
	mu    sync.Mutex
	acct  map[string]*usage
}

type usage struct {
	running int
	starts  []time.Time
	reads   []readMark
}

type readMark struct {
	at time.Time
	n  int
}

// NewAccountLimits makes the counts for the settings.
func NewAccountLimits(set LimitSettings, clock kernel.Clock) *AccountLimits {
	return &AccountLimits{set: set, clock: clock, acct: map[string]*usage{}}
}

// Settings gives the numbers the limits were made with.
func (l *AccountLimits) Settings() LimitSettings { return l.set }

// Enter counts the start of a call of the account. It gives the function that ends the call, or the problem when a limit is spent:
// rate_limited.concurrency when too many calls run, rate_limited.requests when too many started in the minute, and
// rate_limited.compute_budget when the account has read as many objects in the hour as it may.
func (l *AccountLimits) Enter(account string) (func(), *Problem) {
	if l == nil || !l.set.Enforced() {
		return func() {}, nil
	}
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.acct[account]
	if u == nil {
		u = &usage{}
		l.acct[account] = u
	}
	u.starts = keepSince(u.starts, now.Add(-time.Minute))
	u.reads = keepReads(u.reads, now.Add(-time.Hour))
	if l.set.Concurrent > 0 && u.running >= l.set.Concurrent {
		return nil, &Problem{Code: "rate_limited.concurrency", Params: map[string]any{"limit_kind": "concurrency", "limit": l.set.Concurrent, "retry_after_seconds": 1}, RetryAfter: 1}
	}
	if l.set.PerMinute > 0 && len(u.starts) >= l.set.PerMinute {
		wait := secondsUntil(u.starts[0].Add(time.Minute), now)
		return nil, &Problem{Code: "rate_limited.requests", Params: map[string]any{"limit_kind": "requests", "limit": l.set.PerMinute, "retry_after_seconds": wait}, RetryAfter: wait}
	}
	if p := l.overBudget(u, now); p != nil {
		return nil, p
	}
	u.running++
	u.starts = append(u.starts, now)
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		u.running--
	}, nil
}

// overBudget is the problem of an account that has read as many objects in the hour as it may, or nil.
func (l *AccountLimits) overBudget(u *usage, now time.Time) *Problem {
	if l.set.ObjectsPerHour > 0 && sumReads(u.reads) >= l.set.ObjectsPerHour {
		wait := secondsUntil(u.reads[0].at.Add(time.Hour), now)
		return &Problem{Code: "rate_limited.compute_budget", Params: map[string]any{"limit_kind": "objects_read", "limit": l.set.ObjectsPerHour, "retry_after_seconds": wait}, RetryAfter: wait}
	}
	return nil
}

// Budget asks only the count of the objects read in the hour (REQ-519), the one limit that every way of reading the KG of an account shares: the tools of
// /mcp (through Enter) and the reads of REST count into the same hour of the same account, so that a token cannot read more by going the other way (ADR-0213).
// The concurrency and the calls in a minute are the limits of the way in (REST has its own, ADR-0044), and are not asked here. It gives the problem of
// rate_limited.compute_budget with the seconds after which it is worth trying again, as Enter does.
func (l *AccountLimits) Budget(account string) *Problem {
	if l == nil || l.set.ObjectsPerHour <= 0 {
		return nil
	}
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.acct[account]
	if u == nil {
		return nil
	}
	u.reads = keepReads(u.reads, now.Add(-time.Hour))
	return l.overBudget(u, now)
}

// Read counts the objects a call of the account read.
func (l *AccountLimits) Read(account string, n int) {
	if l == nil || l.set.ObjectsPerHour <= 0 || n <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.acct[account]
	if u == nil {
		u = &usage{}
		l.acct[account] = u
	}
	u.reads = append(u.reads, readMark{at: l.clock.Now(), n: n})
}

func keepSince(in []time.Time, from time.Time) []time.Time {
	i := 0
	for i < len(in) && !in[i].After(from) {
		i++
	}
	return in[i:]
}

func keepReads(in []readMark, from time.Time) []readMark {
	i := 0
	for i < len(in) && !in[i].at.After(from) {
		i++
	}
	return in[i:]
}

func sumReads(in []readMark) int {
	total := 0
	for _, r := range in {
		total += r.n
	}
	return total
}

// secondsUntil is the whole seconds from now to at, at least 1.
func secondsUntil(at, now time.Time) int {
	d := at.Sub(now)
	s := int((d + time.Second - 1) / time.Second)
	if s < 1 {
		return 1
	}
	return s
}
