package httpapi

import (
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/query"
)

// The limits of the calls of one account (rest-api.md 3-11, REQ-243): a bucket of requests that fills at a rate and holds a burst, and a
// number of requests at the same time. The values are assumptions to measure (defaults.md); an account that is over a limit gets 429 with
// Retry-After, and every answer to a signed-in caller says what is left in the RateLimit headers.
const (
	// DefaultRequestsPerSecond is how fast the bucket of an account fills.
	DefaultRequestsPerSecond = 50.0
	// DefaultRequestBurst is how many requests the bucket holds.
	DefaultRequestBurst = 100
	// DefaultConcurrentRequests is how many requests an account may have in flight (the streams of events have a limit of their own).
	DefaultConcurrentRequests = 32
)

// Limits is the limits of the calls of one account; a zero value is the default and a negative PerSecond or Concurrent turns that limit off.
type Limits struct {
	PerSecond  float64
	Burst      int
	Concurrent int
}

func (l Limits) filled() Limits {
	if l.PerSecond == 0 {
		l.PerSecond = DefaultRequestsPerSecond
	}
	if l.Burst <= 0 {
		l.Burst = DefaultRequestBurst
	}
	if l.Concurrent == 0 {
		l.Concurrent = DefaultConcurrentRequests
	}
	return l
}

// bucket is the state of one account.
type bucket struct {
	tokens   float64
	at       time.Time
	inflight int
}

// callLimits counts the calls of every account by the clock it is given.
type callLimits struct {
	mu       sync.Mutex
	limits   Limits
	accounts map[string]*bucket
}

func newCallLimits(l Limits) *callLimits {
	return &callLimits{limits: l.filled(), accounts: map[string]*bucket{}}
}

// admission is what the limits say of one request: whether it may go on (Code is "" then), what is left, and how long to wait when not.
type admission struct {
	Code      string
	Limit     int
	Remaining int
	Reset     int
	Wait      int
}

// pruneAbove is how many accounts the limiter holds before it lets go of those that have been quiet long enough to have a full bucket again.
const pruneAbove = 10000

// prune forgets the accounts that have nothing in flight and whose bucket is full again; they would start as full as they are. The caller holds the lock.
func (c *callLimits) prune(now time.Time) {
	for k, b := range c.accounts {
		if b.inflight == 0 && (c.limits.PerSecond <= 0 || b.tokens+now.Sub(b.at).Seconds()*c.limits.PerSecond >= float64(c.limits.Burst)) {
			delete(c.accounts, k)
		}
	}
}

// admit takes a request of the account at now. A request that goes on holds a place until the release it gives is called (concurrent:
// whether the request counts in the number at the same time; the streams of events do not).
func (c *callLimits) admit(account string, now time.Time, concurrent bool) (admission, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.accounts[account]
	if b == nil {
		if len(c.accounts) >= pruneAbove {
			c.prune(now)
		}
		b = &bucket{tokens: float64(c.limits.Burst), at: now}
		c.accounts[account] = b
	}
	if c.limits.PerSecond > 0 {
		b.tokens = math.Min(float64(c.limits.Burst), b.tokens+now.Sub(b.at).Seconds()*c.limits.PerSecond)
	}
	b.at = now
	a := admission{Limit: c.limits.Burst}
	if c.limits.Concurrent > 0 && concurrent && b.inflight >= c.limits.Concurrent {
		a.Code, a.Wait = "rate_limited.concurrency", 1
		return a, func() {}
	}
	if c.limits.PerSecond > 0 {
		if b.tokens < 1 {
			a.Code, a.Wait = "rate_limited.requests", int(math.Ceil((1-b.tokens)/c.limits.PerSecond))
			return a, func() {}
		}
		b.tokens--
		a.Remaining = int(b.tokens)
		a.Reset = int(math.Ceil((float64(c.limits.Burst) - b.tokens) / c.limits.PerSecond))
	}
	if !concurrent {
		return a, func() {}
	}
	b.inflight++
	return a, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		b.inflight--
	}
}

// headers writes the RateLimit-Policy and RateLimit headers of an admission (the form of the IETF draft, which may still change).
func (a admission) headers(set func(name, value string), l Limits) {
	if l.PerSecond <= 0 {
		return
	}
	window := int(math.Ceil(float64(l.Burst) / l.PerSecond))
	set("RateLimit-Policy", strconv.Itoa(l.Burst)+";w="+strconv.Itoa(window))
	set("RateLimit", "limit="+strconv.Itoa(a.Limit)+", remaining="+strconv.Itoa(a.Remaining)+", reset="+strconv.Itoa(a.Reset))
}

// limitCalls takes the request against the limits of its account and says the answer in the RateLimit headers. The account of a signed-in caller is the
// caller; a route that needs no login is limited by the address the call comes from (the same limits), so that every route can answer 429 as its contract
// says (ADR-0253). A request that is over a limit is answered 429 here (ok is false); the failures of tokens have their own limiter too (ADR-0044).
func (c *call) limitCalls(spec routeSpec) (func(), bool) {
	account := "anonymous:" + c.clientKey()
	if c.authed {
		account = string(c.subject.Kind) + ":" + c.subject.ID
	}
	a, release := c.s.calls.admit(account, c.s.clock.Now(), !spec.stream)
	a.headers(func(name, value string) { c.w.Header().Set(name, value) }, c.s.calls.limits)
	if a.Code == "" {
		return release, true
	}
	c.w.Header().Set("Retry-After", strconv.Itoa(a.Wait))
	c.fail(a.Code, map[string]any{"retry_after_seconds": a.Wait, "limit": a.Limit})
	return release, false
}

// defaults gives the limits that a configuration left out their usual values.
func (s *Server) defaults() {
	if s.totalCap <= 0 {
		s.totalCap = query.DefaultTotalCap
	}
	if s.maxBody <= 0 {
		s.maxBody = DefaultMaxBodyBytes
	}
	if s.grace <= 0 {
		s.grace = DefaultGrace
	}
}
