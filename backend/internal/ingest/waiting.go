package ingest

import (
	"context"
	"sort"
)

// A source that has not been collected yet (REQ-478, ADR-0205). A value or a link that points at an object only a source the KG has not
// collected makes is not a problem of the record: nothing is wrong with the row, the object is not there yet. The computation counts such a
// value, link or parent as "waiting for a source that is not collected" and writes no problem for it; its reference stays unresolved (it is a
// starting record of every later run), so the run that collects the source resolves it. What is waited for is decided by the plans: the
// definitions have a source with no run in this KG whose feeds make objects of the type the value, link or parent needs.

// WaitingRef is a feed or link definition of a plan whose unresolved rows wait for a source that is not collected: the source (its number
// in the KG), the number of the feed or link definition in its plan, and which of the two it is.
type WaitingRef struct {
	SrcNo int64
	Def   int
	Link  bool
}

// WaitingKeeper sets the problems aside: it takes the problems of the three kinds (a value with no object, a link whose end is not there,
// a parent that is not there) that the computation wrote for the feeds and link definitions given, out of the problems of the run, counts them
// by kind in the record of the run, and gives the counts. It is an optional port of the store of the runs, so a store that does not have it
// keeps every problem.
type WaitingKeeper interface {
	SetAsideWaiting(ctx context.Context, lease RunLease, refs []WaitingRef) (map[string]int, error)
}

// WithUncollected tells the bundle the plans of the sources the definitions have that the KG has not collected (no run of them has put them to
// the KG), which is what the waiting is decided by. It gives the bundle.
func (b *PlanBundle) WithUncollected(plans []*Plan) *PlanBundle {
	b.uncollected = nil
	for _, p := range plans {
		if p == nil {
			continue
		}
		if b.uncollected == nil {
			b.uncollected = map[string]map[int]bool{}
		}
		made := b.uncollected[p.Source.ID]
		if made == nil {
			made = map[int]bool{}
			b.uncollected[p.Source.ID] = made
		}
		for _, fp := range p.feeds {
			if fp.feed.CreatesObjects && fp.typeOK {
				made[fp.typ.TypeNo] = true
			}
		}
	}
	return b
}

// waitsFor says whether a source that is not collected makes objects of the type.
func (b *PlanBundle) waitsFor(typeNo int) bool {
	for _, made := range b.uncollected {
		if made[typeNo] {
			return true
		}
	}
	return false
}

// need is something of a plan that points at objects of a type another source may make: the feed or link definition it is of, and the type.
type need struct {
	def, typeNo int
	link        bool
}

// needs lists what the plan points at objects of a type for: a feed that only attaches values, for the objects of its type; a feed that makes
// objects of a type that has a parent in its key, for the parent; a link definition, for the objects of its To feed's type.
func needs(p *Plan) []need {
	var out []need
	for _, fp := range p.feeds {
		if !fp.typeOK {
			continue
		}
		if !fp.feed.CreatesObjects {
			out = append(out, need{def: fp.index, typeNo: fp.typ.TypeNo})
			continue
		}
		for _, k := range fp.keys {
			if k.ctx != nil {
				out = append(out, need{def: fp.index, typeNo: k.ctx.parent.TypeNo})
			}
		}
	}
	for i, lp := range p.links {
		if lp.to != nil && lp.to.typeOK {
			out = append(out, need{def: i, typeNo: lp.to.typ.TypeNo, link: true})
		}
	}
	return out
}

// WaitingRefs are the feeds and link definitions of the plans of the bundle that wait for a source that is not collected: the ones whose needs
// are objects of a type a source that is not collected makes.
func (b *PlanBundle) WaitingRefs() []WaitingRef {
	if len(b.uncollected) == 0 {
		return nil
	}
	var out []WaitingRef
	for _, src := range b.srcs {
		seen := map[WaitingRef]bool{}
		for _, n := range needs(b.plans[src]) {
			if r := (WaitingRef{SrcNo: src, Def: n.def, Link: n.link}); b.waitsFor(n.typeNo) && !seen[r] {
				seen[r] = true
				out = append(out, r)
			}
		}
	}
	return out
}

// WaitingSources are the sources that are not collected and whose objects something of the bundle waits for, in the order of their ids.
func (b *PlanBundle) WaitingSources() []string {
	types := map[int]bool{}
	for _, src := range b.srcs {
		for _, n := range needs(b.plans[src]) {
			types[n.typeNo] = true
		}
	}
	var out []string
	for id, made := range b.uncollected {
		for t := range made {
			if types[t] {
				out = append(out, id)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}
