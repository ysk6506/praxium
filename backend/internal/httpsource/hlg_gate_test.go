package httpsource

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of the protection of the host (ADR-0239). Every helper here begins with hlg.

func hlgGate() (*HostGates, *kernel.ManualClock) {
	return NewHostGates(), kernel.NewManualClock(hsEpoch)
}

func hlgSleep(clock *kernel.ManualClock) Sleeper {
	return func(ctx context.Context, d time.Duration) error {
		_, err := clock.Advance(d)
		return err
	}
}

// [REQ-1449]
// Reads of one host share a gate: its limit is the smallest of their settings, a slowed read halves the rate of all of them up to the floor
// of one request in five seconds, and when the read leaves the host goes back to its settings. Another host has a gate of its own.
func TestHlgTheReadsOfOneHostShareTheSmallestLimitAndASlowedReadSlowsThemAll(t *testing.T) {
	gates, clock := hlgGate()
	g1, s1 := gates.join(clock, hlgSleep(clock), "api.example.test", 443, 200*time.Millisecond, 4)
	g2, s2 := gates.join(clock, hlgSleep(clock), "api.example.test", 443, 500*time.Millisecond, 2)
	if g1 != g2 {
		t.Fatal("one host has two gates")
	}
	if other, _ := gates.join(clock, hlgSleep(clock), "api.example.test", 8443, time.Second, 1); other == g1 {
		t.Error("another port shares the gate")
	}
	if iv, slots := g1.limits(); iv != 500*time.Millisecond || slots != 2 {
		t.Errorf("the limit is %v and %d", iv, slots)
	}
	g1.slow(s1)
	if iv, slots := g1.limits(); iv != time.Second || slots != 1 {
		t.Errorf("the slowed limit is %v and %d", iv, slots)
	}
	g1.slow(s2)
	g1.leave(s1)
	g1.leave(s2)
	if iv, slots := g1.limits(); iv != 0 || slots != 1 {
		t.Errorf("a gate with no read has %v and %d", iv, slots)
	}
	_, s3 := gates.join(clock, hlgSleep(clock), "api.example.test", 443, 4*time.Second, 1)
	g1.slow(s3)
	if iv, _ := g1.limits(); iv != 5*time.Second {
		t.Errorf("the floor was passed: %v", iv)
	}
}

// [REQ-1449]
// Requests at the gate are spaced by the interval and no more of them are on their way than the slots.
func TestHlgTheGateSpacesTheRequestsAndHoldsTheSlots(t *testing.T) {
	gates, clock := hlgGate()
	var slept []time.Duration
	sleep := func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		_, err := clock.Advance(d)
		return err
	}
	gate, _ := gates.join(clock, sleep, "api.example.test", 443, 300*time.Millisecond, 1)
	ctx := context.Background()
	free, err := gate.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan func(), 1)
	go func() {
		f, _ := gate.acquire(ctx)
		got <- f
	}()
	select {
	case <-got:
		t.Fatal("a second request went while the one slot was in use")
	case <-time.After(50 * time.Millisecond):
	}
	free()
	f := <-got
	f()
	if len(slept) != 1 || slept[0] != 300*time.Millisecond {
		t.Errorf("the second request waited %v", slept)
	}
	cctx, cancel := context.WithCancel(ctx)
	f, _ = gate.acquire(cctx)
	cancel()
	if _, err := gate.acquire(cctx); err == nil {
		t.Error("a request that is cancelled got the slot")
	}
	f()
}

// [REQ-1450]
// A 429 ends with a retry and one event that says the rest of the read goes slower; the event is sent once for a read.
func TestHlgA429SlowsTheRestOfTheReadAndSaysSo(t *testing.T) {
	g := hsNew(t, hsDoc("", "", "", ""), func(n int, r hsRequest) hsReply {
		if n == 1 {
			return hsReply{hsStatus: 429, hsHeader: map[string][]string{"Retry-After": {"1"}}, hsBody: "{}"}
		}
		return hsJSON(`{"items":[{"serial":"a"}]}`)
	})
	if _, err := g.hsRead(ingest.PageOptions{}); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range g.hsEvents {
		if e.Kind == ingest.EventRateReduced {
			n++
			if e.Status != 429 {
				t.Errorf("the status %d", e.Status)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d events of rate_reduced", n)
	}
}

// [REQ-1451]
// max_concurrent_requests and follow_scope are read from the connection with their defaults (one at a time, under the base path),
// and the origins of the source are the pair of base_url.
func TestHlgTheConnectionGivesTheSlotsTheScopeAndTheOrigins(t *testing.T) {
	g := hsNew(t, hsDoc("", "", "", ""), func(int, hsRequest) hsReply { return hsJSON(`{"items":[]}`) })
	if s := g.hsReader.set; s.slots != 1 || s.followScope != ingest.FollowBasePath || len(s.endpoints()) != 1 {
		t.Errorf("%d %q %v", s.slots, s.followScope, s.endpoints())
	}
	doc := strings.Replace(hsDoc("", "", "", ""), `"requests_per_second":`, `"max_concurrent_requests":3,"follow_scope":"origin","requests_per_second":`, 1)
	g = hsNew(t, doc, func(int, hsRequest) hsReply { return hsJSON(`{"items":[]}`) })
	if s := g.hsReader.set; s.slots != 3 || s.followScope != ingest.FollowOrigin {
		t.Errorf("%d %q", s.slots, s.followScope)
	}
}
