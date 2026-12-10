package alert

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// Health is where the engine reads the transitions of the health from, in the order of their numbers, and the health as it is now (observe.Store is it).
type Health interface {
	Transitions(ctx context.Context, kg string, after int64, limit int) ([]observe.Transition, error)
	Health(ctx context.Context, kg string) ([]observe.Health, error)
}

// Notice is what the engine tells the stream of events of a change of an issue, after the change is kept.
type Notice struct {
	Event      string
	IssueID    string
	KG         string
	Recurrence int
	Severity   string
	RuleID     string
	Route      string
	RootKind   string
	RootID     string
	// Delivery is webhook, silenced or none (events: the field delivery).
	Delivery string
	At       time.Time
}

// Publisher takes the notices of the changes of issues. It may not fail the engine.
type Publisher interface{ Publish(Notice) }

// Routes says which routes have a place to hand alerts over to.
type Routes interface {
	Has(route string) bool
	Names() []string
}

// pageSize is how many transitions the engine reads at once.
const pageSize = 200

// Engine turns the transitions of the health into issues (ADR-0216 decision 2 and 3).
type Engine struct {
	st     Store
	src    Health
	rules  func(ctx context.Context) ([]Rule, error)
	routes Routes
	pub    Publisher
	clock  kernel.Clock
	log    *slog.Logger
}

// Process reads the transitions after the cursor, in the order of their numbers, and makes what each of them makes, each with the move of the cursor in one
// change. It says how many it did. The first time (no cursor) it begins from the health as it is now and does not replay the history (see start).
func (e *Engine) Process(ctx context.Context) (int, error) {
	rules, err := e.rules(ctx)
	if err != nil {
		return 0, err
	}
	cursor, have, err := e.st.Cursor(ctx)
	if err != nil {
		return 0, err
	}
	if !have {
		if cursor, err = e.start(ctx, rules); err != nil {
			return 0, err
		}
	}
	done := 0
	for {
		page, err := e.src.Transitions(ctx, "", cursor, pageSize)
		if err != nil {
			return done, err
		}
		for _, t := range page {
			if err := e.one(ctx, t, rules, true); err != nil {
				return done, err
			}
			cursor = t.Seq
			done++
		}
		if len(page) < pageSize {
			break
		}
	}
	return done, e.reconcile(ctx)
}

// start is the first run of the alerts on a server. The history of the transitions is not told as alerts (a thing that was resolved long ago would be
// opened and resolved again and handed over): the cursor goes to the end of it, and what is bad now is made an issue from the health as it is.
func (e *Engine) start(ctx context.Context, rules []Rule) (int64, error) {
	var last int64
	kgs := map[string]bool{}
	for {
		page, err := e.src.Transitions(ctx, "", last, pageSize)
		if err != nil {
			return 0, err
		}
		for _, t := range page {
			last = t.Seq
			kgs[t.KG] = true
		}
		if len(page) < pageSize {
			break
		}
	}
	names := make([]string, 0, len(kgs))
	for kg := range kgs {
		names = append(names, kg)
	}
	sort.Strings(names)
	for _, kg := range names {
		rows, err := e.src.Health(ctx, kg)
		if err != nil {
			return 0, err
		}
		for _, h := range rows {
			if observe.Bad(h.State) || h.State == observe.AffectedUpstream {
				t := observe.Transition{KG: kg, Kind: h.Kind, ID: h.ID, To: h.State, At: h.Since, Causes: h.Causes}
				if err := e.one(ctx, t, rules, false); err != nil {
					return 0, err
				}
			}
		}
	}
	return last, e.st.Apply(ctx, Change{Cursor: last, SetCursor: true})
}

// one makes what a transition makes. With moveCursor the number of the transition is kept in the same change.
func (e *Engine) one(ctx context.Context, t observe.Transition, rules []Rule, moveCursor bool) error {
	now := e.clock.Now().UTC()
	ch, notices, err := e.decide(ctx, t, rules, now)
	if err != nil {
		return err
	}
	if moveCursor {
		ch.Cursor, ch.SetCursor = t.Seq, true
	}
	if err := e.st.Apply(ctx, ch); err != nil {
		return err
	}
	for _, n := range notices {
		e.pub.Publish(n)
	}
	return nil
}

// roots are the root causes a transition puts its resource under: the causes it names, the resource itself when it is bad and names none, and none for a
// resource that is not bad and not affected.
func roots(t observe.Transition) []observe.CauseRef {
	var out []observe.CauseRef
	seen := map[[2]string]bool{}
	for _, c := range t.Causes {
		if k := [2]string{c.Kind, c.ID}; !seen[k] {
			seen[k] = true
			out = append(out, c)
		}
	}
	switch {
	case len(out) > 0 && (observe.Bad(t.To) || t.To == observe.AffectedUpstream):
		return out
	case observe.Bad(t.To):
		return []observe.CauseRef{{Kind: t.Kind, ID: t.ID, State: t.To}}
	}
	return nil
}

// builder makes the change of one transition and the notices of it.
type builder struct {
	e       *Engine
	ctx     context.Context
	t       observe.Transition
	now     time.Time
	ch      Change
	notices []Notice
}

// decide makes the change a transition makes, and what the stream is told once it is kept.
func (e *Engine) decide(ctx context.Context, t observe.Transition, rules []Rule, now time.Time) (Change, []Notice, error) {
	b := &builder{e: e, ctx: ctx, t: t, now: now}
	state := t.To
	kept := map[string]bool{}
	for _, c := range roots(t) {
		id := IssueID(t.KG, c.Kind, c.ID)
		if kept[id] {
			continue
		}
		kept[id] = true
		if err := b.join(id, c, rules, state); err != nil {
			return Change{}, nil, err
		}
	}
	// what the resource belonged to before and does not any more: the issues that are over for it
	was, err := e.st.IssuesOfMember(ctx, t.KG, t.Kind, t.ID)
	if err != nil {
		return Change{}, nil, err
	}
	for _, id := range was {
		if kept[id] {
			continue
		}
		if err := b.leave(id); err != nil {
			return Change{}, nil, err
		}
	}
	// the root cause itself that is not bad now ends its issue even when it was never a member of it
	own := IssueID(t.KG, t.Kind, t.ID)
	if !kept[own] && !contains(was, own) && !observe.Bad(t.To) {
		if err := b.leave(own); err != nil {
			return Change{}, nil, err
		}
	}
	return b.ch, b.notices, nil
}

// join puts the resource of the transition under the issue of a root cause, and opens the issue (or opens it again) when it is not open.
func (b *builder) join(id string, c observe.CauseRef, rules []Rule, state string) error {
	is, found, err := b.e.st.Issue(b.ctx, id)
	if err != nil {
		return err
	}
	member := Member{IssueID: id, Kind: b.t.Kind, ID: b.t.ID, State: state}
	if found && is.State == StateOpen {
		b.ch.Add = append(b.ch.Add, member)
		if c.Check != "" && c.Check != is.Check {
			b.ch.Checks = append(b.ch.Checks, CheckUpdate{IssueID: id, Recurrence: is.Recurrence, Check: c.Check})
		}
		return nil
	}
	rule, ok := Choose(rules, c)
	if !ok {
		return nil
	}
	n := 1
	event := EventOpened
	if found {
		n, event = is.Recurrence+1, EventRecurred
	}
	occ := Occurrence{IssueID: id, Recurrence: n, OpenedAt: b.t.At, Severity: rule.Severity, RuleID: rule.ID, Route: rule.Route, Check: c.Check}
	if occ.OpenedAt.IsZero() {
		occ.OpenedAt = b.now
	}
	b.ch.Opened = append(b.ch.Opened, Opening{KG: b.t.KG, RootKind: c.Kind, RootID: c.ID, Occurrence: occ})
	b.ch.Add = append(b.ch.Add, member)
	return b.notify(event, occ, b.t.KG, c.Kind, c.ID)
}

// leave takes the resource of the transition out of an issue, and ends the issue when its root cause is the resource, or nothing is left under it.
func (b *builder) leave(id string) error {
	is, found, err := b.e.st.Issue(b.ctx, id)
	if err != nil || !found || is.State != StateOpen {
		return err
	}
	members, err := b.e.st.Members(b.ctx, id)
	if err != nil {
		return err
	}
	b.ch.Drop = append(b.ch.Drop, Member{IssueID: id, Kind: b.t.Kind, ID: b.t.ID})
	left := 0
	for _, m := range members {
		if m.Kind != b.t.Kind || m.ID != b.t.ID {
			left++
		}
	}
	if is.RootKind != b.t.Kind || is.RootID != b.t.ID {
		if left > 0 {
			return nil
		}
	}
	b.ch.Resolved = append(b.ch.Resolved, Resolution{IssueID: id, Recurrence: is.Recurrence, At: b.t.At})
	occ := is.Occurrence
	resolved := b.t.At
	occ.ResolvedAt = &resolved
	return b.notify(EventResolved, occ, is.KG, is.RootKind, is.RootID)
}

// notify makes the delivery of an event of an issue to its route (unless no webhook is set for the route, or a silence holds it) and the notice for the
// stream.
func (b *builder) notify(event string, occ Occurrence, kg, rootKind, rootID string) error {
	n := Notice{Event: event, IssueID: occ.IssueID, KG: kg, Recurrence: occ.Recurrence, Severity: occ.Severity, RuleID: occ.RuleID, Route: occ.Route,
		RootKind: rootKind, RootID: rootID, Delivery: "none", At: b.now}
	if b.e.routes != nil && b.e.routes.Has(occ.Route) {
		_, silenced, err := b.e.st.ActiveSilence(b.ctx, occ.IssueID, b.now)
		if err != nil {
			return err
		}
		d := Delivery{Key: DeliveryKey(occ.IssueID, occ.Recurrence, event, occ.Route), KG: kg, IssueID: occ.IssueID, Recurrence: occ.Recurrence, Event: event,
			Route: occ.Route, State: DeliveryPending, NextAt: b.now, CreatedAt: b.now, Body: messageBody(event, occ, kg, rootKind, rootID, b.now)}
		n.Delivery = "webhook"
		if silenced {
			d.State, n.Delivery = DeliverySilenced, "silenced"
		}
		b.ch.Deliveries = append(b.ch.Deliveries, d)
	}
	b.notices = append(b.notices, n)
	return nil
}

// messageBody is what a webhook of an alert carries: ids, codes and times, and the path to read the alert from. Nothing a source gave and no free text.
func messageBody(event string, occ Occurrence, kg, rootKind, rootID string, at time.Time) []byte {
	m := map[string]any{
		"type": event, "issue_id": occ.IssueID, "recurrence": occ.Recurrence, "kg": kg, "severity": occ.Severity, "rule_id": occ.RuleID, "route": occ.Route,
		"root_cause": map[string]any{"resource_kind": rootKind, "resource_id": rootID, "check": occ.Check},
		"opened_at":  occ.OpenedAt.UTC().Format(time.RFC3339), "at": at.UTC().Format(time.RFC3339),
		"read_at": "/v1/alerts/" + occ.IssueID + "?kg=" + kg,
	}
	if occ.ResolvedAt != nil {
		m["resolved_at"] = occ.ResolvedAt.UTC().Format(time.RFC3339)
	}
	b, _ := json.Marshal(m)
	return b
}

// reconcile ends the issues whose root cause is gone from the health or is not bad any more: the case that leaves no transition (a resource that is dropped
// from the definitions).
func (e *Engine) reconcile(ctx context.Context) error {
	open, err := e.st.Issues(ctx, IssueQuery{State: StateOpen})
	if err != nil {
		return err
	}
	rows := map[string]map[[2]string]observe.Health{}
	for _, is := range open {
		if rows[is.KG] == nil {
			list, err := e.src.Health(ctx, is.KG)
			if err != nil {
				return err
			}
			rows[is.KG] = map[[2]string]observe.Health{}
			for _, h := range list {
				rows[is.KG][[2]string{h.Kind, h.ID}] = h
			}
		}
		root, there := rows[is.KG][[2]string{is.RootKind, is.RootID}]
		if there && observe.Bad(root.State) {
			continue
		}
		now := e.clock.Now().UTC()
		b := &builder{e: e, ctx: ctx, now: now, t: observe.Transition{KG: is.KG, Kind: is.RootKind, ID: is.RootID, To: observe.Healthy, At: now}}
		if err := b.leave(is.ID); err != nil {
			return err
		}
		if err := e.st.Apply(ctx, b.ch); err != nil {
			return err
		}
		for _, n := range b.notices {
			e.pub.Publish(n)
		}
	}
	return nil
}
