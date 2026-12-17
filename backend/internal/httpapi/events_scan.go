package httpapi

import (
	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// What a caller may see of the events (REQ-537): the query picks events, `seeing` hides what the caller's scope does not show, and scan reads the log in
// batches until it has a page.

// matches says whether an event is one the query picks.
func (q eventQuery) matches(ev events.Event) bool {
	switch {
	case len(q.kinds) > 0 && !q.kinds[ev.Kind]:
		return false
	case q.kg != "" && ev.KG != q.kg:
		return false
	case q.resource != nil && ev.Resource != *q.resource:
		return false
	case (q.types != nil || q.objects != nil) && ev.Kind != events.KindObjectsChanged:
		return false
	case q.types != nil:
		t, _ := ev.Data["type"].(string)
		return q.types[t]
	}
	return true
}

// seeing is a subject as the reads of events know it: who it is and what it may read, which a stream takes anew while it is open.
type seeing struct {
	c       *call
	subject access.Subject
}

// see gives the event as the subject may read it, or false when the subject may not read what it is about (REQ-537, REQ-1231). The KG of the event is
// asked first: a subject with no grant in it gets nothing of it (as a read of it is not found), and so is the source of a run, which the grants of the
// subject must cover (the source scope reads the runs of a source, access-control.md 5-1). An event of a change of a KG names the types it changed; those
// the subject may not read go out of its counts, and an event that is left with no count of what the subject may read is not for it. An event of a
// change with no count (volatile values and change numbers only) says a KG moved and not what, so it goes only to a subject that reads every object of
// the KG: to one that reads some types or some rows the word that "something changed" is itself a sign of what it may not read (ADR-0213). Which events
// are not for the subject is not told: the ids say nothing of their number.
func (s seeing) see(ev events.Event) (events.Event, bool) {
	k, ok := events.KindOf(ev.Kind)
	if !ok || !s.c.s.authz.Decide(s.subject, access.Ability(k.Ability), access.Target{Kind: ev.Resource.Type, ID: ev.Resource.ID}).Allowed || !s.inScope(ev) {
		return ev, false
	}
	if shown, handled, ok := s.seeMore(ev); handled {
		return shown, ok
	}
	switch ev.Kind {
	case events.KindIssueOpened, events.KindIssueRecurred, events.KindIssueResolved:
		return ev, s.alertSeen(ev)
	case events.KindKGChanged:
		return s.changeSeen(ev)
	case events.KindObjectsChanged:
		return s.objectsSeen(ev)
	}
	return ev, true
}

// alertSeen says whether the subject sees the root cause of an alert (ADR-0216): an event of an alert is about the resource the problem began in, and a subject
// that does not read that resource is not told of it.
func (s seeing) alertSeen(ev events.Event) bool {
	kind, _ := ev.Data["root_kind"].(string)
	id, _ := ev.Data["root_id"].(string)
	return s.c.v().read.AlertSeen(s.c.r.Context(), s.subject, ev.KG, kind, id)
}

// inScope says whether the KG and the source of the event are in the scope of the subject. The grants are read in the KG of the event; grants that cannot
// be read show nothing (ADR-0194). The runs of a source are of the KG they ran against: a caller whose grant is of that source and that reads no object of
// the KG is in it.
func (s seeing) inScope(ev events.Event) bool {
	if ev.KG == "" { // an event of the definitions is of no KG (handlers_events_more.go judges it)
		return true
	}
	in, problem := s.c.v().read.GrantedIn(s.c.r.Context(), s.subject, ev.KG)
	if problem != nil || !in {
		return false
	}
	src, _ := ev.Data["source_id"].(string)
	return src == "" || s.sourceSeen(src)
}

// changeSeen is the event of a change of a KG as the subject may read it: a change of the KG is of its objects, so for a caller that reads none of them it is
// not for it, and the counts keep the rows it may read.
func (s seeing) changeSeen(ev events.Event) (events.Event, bool) {
	filter, problem := s.c.v().read.ReadFilter(s.c.r.Context(), kgread.Request{Subject: s.subject, KG: ev.KG})
	if problem != nil {
		return ev, false
	}
	counts, has := ev.Data["counts"].([]events.Count)
	if !has || len(counts) == 0 {
		return ev, filter.Exact()
	}
	shown := []events.Count{}
	for _, n := range counts {
		if s.countVisible(n, filter) {
			shown = append(shown, n)
		}
	}
	if len(shown) == 0 {
		return ev, false
	}
	data := make(map[string]any, len(ev.Data))
	for name, v := range ev.Data {
		data[name] = v
	}
	data["counts"] = shown
	ev.Data = data
	return ev, true
}

// sourceSeen says whether the subject reads the definition and the runs of the source: the source scope of its grants.
func (s seeing) sourceSeen(id string) bool {
	return s.c.s.authz.Decide(s.subject, access.AbilityReadDefinitions, access.Target{Kind: "source", ID: id}).Allowed
}

// countVisible says whether the subject may read the rows a count is of (tallyShown: the one rule of the counts of an event and of the report of a run).
func (s seeing) countVisible(n events.Count, filter query.ReadFilter) bool {
	return tallyShown(s.c.v().reg, filter, n.Kind, n.Type)
}

// scan reads the events after the place that the subject may see and the query picks, up to limit, and gives where it got to: the place after
// the last event it looked at, so that the next read goes on from there. more says that events are left after it.
func (c *call) scan(s seeing, q eventQuery, p events.Position, limit int) (out []events.Event, to events.Position, more bool, err error) {
	log := c.s.events
	to = p
	for {
		batch, _, err := log.Read(to, scanBatch)
		if err != nil {
			return out, to, false, err
		}
		for _, ev := range batch {
			if len(out) >= limit {
				return out, to, true, nil
			}
			to = ev.Place()
			if !q.matches(ev) {
				continue
			}
			if shown, ok := s.see(ev); ok {
				if shown, ok = q.cut(shown); ok {
					out = append(out, shown)
				}
			}
		}
		if len(batch) < scanBatch {
			return out, to, false, nil
		}
	}
}
