package kgread_test

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// [REQ-513] [REQ-519] The limits are of the account, a call over one is refused at once with its code and a wait of at least a second, an account with no
// limit is never refused, and a nil set of limits is no limit.
func TestAccountLimits(t *testing.T) {
	clock := kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	l := kgread.NewAccountLimits(kgread.LimitSettings{Concurrent: 2, PerMinute: 5, ObjectsPerHour: 10}, clock)
	a, _ := l.Enter("ada")
	b, _ := l.Enter("ada")
	if _, p := l.Enter("ada"); p == nil || p.Code != "rate_limited.concurrency" || p.RetryAfter < 1 {
		t.Fatalf("the third call at once: %+v", p)
	}
	if _, p := l.Enter("bob"); p != nil {
		t.Fatalf("another account: %+v", p)
	}
	a()
	b()
	l.Read("ada", 10)
	if _, p := l.Enter("ada"); p == nil || p.Code != "rate_limited.compute_budget" || p.RetryAfter < 1 {
		t.Fatalf("objects: %+v", p)
	}
	clock.Advance(time.Hour + time.Second)
	for i := 0; i < 5; i++ {
		rel, p := l.Enter("ada")
		if p != nil {
			t.Fatalf("call %d: %+v", i, p)
		}
		rel()
	}
	if _, p := l.Enter("ada"); p == nil || p.Code != "rate_limited.requests" {
		t.Fatalf("the sixth call of the minute: %+v", p)
	}
	var none *kgread.AccountLimits
	if rel, p := none.Enter("ada"); p != nil || rel == nil {
		t.Fatalf("no limits: %+v", p)
	}
	none.Read("ada", 5)
	if kgread.NewAccountLimits(kgread.LimitSettings{}, clock).Settings().Enforced() {
		t.Error("zero is no limit")
	}
}
