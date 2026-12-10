package alert_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

var epoch = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

const kg = "kg-1"

// capture is the publisher: it keeps the notices in order.
type capture struct {
	mu   sync.Mutex
	list []alert.Notice
}

func (c *capture) Publish(n alert.Notice) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, n)
}

func (c *capture) all() []alert.Notice {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]alert.Notice(nil), c.list...)
}

func (c *capture) events() []string {
	var out []string
	for _, n := range c.all() {
		out = append(out, n.Event)
	}
	return out
}

// routes is the set of routes that have a place to hand over to.
type routes []string

func (r routes) Has(s string) bool {
	for _, x := range r {
		if x == s {
			return true
		}
	}
	return false
}
func (r routes) Names() []string { return r }

// sender is a receiver of the routes: it keeps what it was given and answers by a script.
type sender struct {
	mu   sync.Mutex
	got  []alert.Message
	fail func(m alert.Message) *alert.SendError
}

func (s *sender) Send(_ context.Context, m alert.Message) *alert.SendError {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, m)
	if s.fail != nil {
		return s.fail(m)
	}
	return nil
}

func (s *sender) messages(event string) []alert.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []alert.Message
	for _, m := range s.got {
		if m.Event == event {
			out = append(out, m)
		}
	}
	return out
}

// rig is the alerts over a store of the health that a test moves by hand.
type rig struct {
	t     *testing.T
	obs   *observe.Mem
	st    alert.Store
	clock *kernel.ManualClock
	pub   *capture
	send  *sender
	svc   *alert.Service
	defs  *definedRules
	ctx   context.Context
}

type definedRules struct{ list []alert.Rule }

func (d *definedRules) Defined(context.Context) ([]alert.Rule, error) { return d.list, nil }

func newRig(t *testing.T, st alert.Store) *rig {
	t.Helper()
	r := &rig{t: t, obs: observe.NewMem(), st: st, clock: kernel.NewManualClock(epoch), pub: &capture{}, send: &sender{}, defs: &definedRules{}, ctx: context.Background()}
	r.svc = r.service(st)
	return r
}

// service makes a Service over the store: a restart is a new one over the same stores.
func (r *rig) service(st alert.Store) *alert.Service {
	return alert.New(alert.Config{Store: st, Health: r.obs, Rules: r.defs, Routes: routes{"default", "oncall"}, Sender: r.send, Publisher: r.pub, Clock: r.clock, BeatEvery: time.Minute})
}

func cause(kind, id, check, state string) observe.CauseRef {
	return observe.CauseRef{Kind: kind, ID: id, Check: check, State: state}
}

func bad(kind, id, state, check string) observe.Health {
	return observe.Health{Kind: kind, ID: id, State: state, Own: state, Checks: []observe.Check{{Name: check, State: state}}, Causes: []observe.CauseRef{cause(kind, id, check, state)}}
}

func under(kind, id string, causes ...observe.CauseRef) observe.Health {
	return observe.Health{Kind: kind, ID: id, State: observe.AffectedUpstream, Own: observe.Healthy, Causes: causes}
}

func good(kind, id string) observe.Health {
	return observe.Health{Kind: kind, ID: id, State: observe.Healthy, Own: observe.Healthy}
}

// judge is an evaluation of the health: the rows are all the rows of the KG, and the clock moves a minute.
func (r *rig) judge(rows ...observe.Health) {
	r.t.Helper()
	r.clock.Advance(time.Minute)
	if _, err := r.obs.ReplaceHealth(r.ctx, kg, rows, r.clock.Now()); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) step() {
	r.t.Helper()
	if _, err := r.svc.Step(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) issues() []alert.Issue {
	r.t.Helper()
	list, err := r.st.Issues(r.ctx, alert.IssueQuery{})
	if err != nil {
		r.t.Fatal(err)
	}
	return list
}

func (r *rig) onlyIssue() alert.Issue {
	r.t.Helper()
	list := r.issues()
	if len(list) != 1 {
		r.t.Fatalf("%d issues, want 1: %+v", len(list), list)
	}
	return list[0]
}

// failing is a store whose Apply fails while the flag is up.
type failing struct {
	alert.Store
	down bool
}

func (f *failing) Apply(ctx context.Context, ch alert.Change) error {
	if f.down {
		return errors.New("the store is down")
	}
	return f.Store.Apply(ctx, ch)
}

// sight is a caller that sees what the function says.
type sight struct {
	sees   func(kind, id string) bool
	exact  bool
	rowCut bool
}

func (s sight) Sees(kind, id string) bool   { return s.sees == nil || s.sees(kind, id) }
func (s sight) Counts(kind, id string) bool { return !s.rowCut && s.Sees(kind, id) }
func (s sight) Exact() bool                 { return s.exact }
func (s sight) RowCut() bool                { return s.rowCut }
