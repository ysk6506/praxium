package httpsource

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The protection of the host that is read (ADR-0239): the requests a second and the requests at once are shared by every source,
// every read and every trial that reads the same host and port. A source's own settings are its share of it, and the smallest
// of the settings of the reads that are going on is the limit of the host, so a source cannot take what the host cannot give.
// The count is of this server; servers do not add their counts together.

// reducedFloor is the longest the time between two requests gets when a source answered 429 or 503: one request in 5 seconds.
const reducedFloor = 5 * time.Second

// HostGates are the gates of the hosts that this server reads. The server makes one and gives it to every Reader (Config.Gates), so
// that a source that is read twice at once, and two sources of one host, share the protection of the host.
type HostGates struct {
	mu    sync.Mutex
	gates map[string]*hostGate
}

// NewHostGates makes an empty set of gates.
func NewHostGates() *HostGates { return &HostGates{gates: map[string]*hostGate{}} }

// hostGate is the gate of one host and port.
type hostGate struct {
	mu    sync.Mutex
	clock kernel.Clock
	sleep Sleeper
	next  time.Time
	// shares are the settings of the reads that are going on: the smallest of them is the limit.
	shares map[*gateShare]struct{}
	inUse  int
	wake   chan struct{}
}

// gateShare is what one read asks of its host.
type gateShare struct {
	interval time.Duration
	slots    int
	slowed   bool
}

// join puts a read at the gate of the host and gives the share it holds until it leaves.
func (g *HostGates) join(clock kernel.Clock, sleep Sleeper, host string, port int, interval time.Duration, slots int) (*hostGate, *gateShare) {
	key := host + ":" + strconv.Itoa(port)
	g.mu.Lock()
	hg := g.gates[key]
	if hg == nil {
		hg = &hostGate{clock: clock, sleep: sleep, shares: map[*gateShare]struct{}{}, wake: make(chan struct{})}
		g.gates[key] = hg
	}
	g.mu.Unlock()
	sh := &gateShare{interval: interval, slots: max(slots, 1)}
	hg.mu.Lock()
	hg.shares[sh] = struct{}{}
	hg.mu.Unlock()
	return hg, sh
}

// leave takes a read away from the gate; a gate with no read is kept, and holds nothing of the reads that went.
func (hg *hostGate) leave(sh *gateShare) {
	hg.mu.Lock()
	delete(hg.shares, sh)
	hg.mu.Unlock()
	hg.release(0)
}

// limits are the interval and the slots now: the smallest rate and the fewest slots of the reads, and one slot and at most the
// floor of the interval when a read was slowed.
func (hg *hostGate) limits() (time.Duration, int) {
	var interval time.Duration
	slots := 0
	slowed := false
	for sh := range hg.shares {
		interval = max(interval, sh.interval)
		if slots == 0 || sh.slots < slots {
			slots = sh.slots
		}
		slowed = slowed || sh.slowed
	}
	if slowed {
		interval = min(interval*2, max(reducedFloor, interval))
		slots = 1
	}
	return interval, max(slots, 1)
}

// gateLimits are the interval between two requests and the requests at once that a host allows.
type gateLimits struct {
	interval time.Duration
	slots    int
}

// perSecond is the requests a second the interval allows; 0 is no limit.
func (l gateLimits) perSecond() float64 {
	if l.interval <= 0 {
		return 0
	}
	return float64(time.Second) / float64(l.interval)
}

// slow halves the rate of the host for the read until it leaves. It reports whether the read was not slowed yet, and what the host allowed before and after.
func (hg *hostGate) slow(sh *gateShare) (first bool, before, after gateLimits) {
	hg.mu.Lock()
	defer hg.mu.Unlock()
	before.interval, before.slots = hg.limits()
	was := sh.slowed
	sh.slowed = true
	after.interval, after.slots = hg.limits()
	return !was, before, after
}

// acquire waits for the time of the next request and for a free slot, and gives the function that frees the slot.
func (hg *hostGate) acquire(ctx context.Context) (func(), error) {
	for {
		hg.mu.Lock()
		interval, slots := hg.limits()
		now := hg.clock.Now()
		if hg.next.Before(now) {
			hg.next = now
		}
		var wait time.Duration
		switch {
		case hg.inUse >= slots:
			wake := hg.wake
			hg.mu.Unlock()
			select {
			case <-wake:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
			wait = hg.next.Sub(now)
			hg.next = hg.next.Add(interval)
			hg.inUse++
			hg.mu.Unlock()
		}
		if wait > 0 {
			if err := hg.sleep(ctx, wait); err != nil {
				hg.release(1)
				return nil, err
			}
		}
		return func() { hg.release(1) }, ctx.Err()
	}
}

func (hg *hostGate) release(n int) {
	hg.mu.Lock()
	hg.inUse -= n
	close(hg.wake)
	hg.wake = make(chan struct{})
	hg.mu.Unlock()
}
