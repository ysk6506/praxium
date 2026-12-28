package ingest

import (
	"context"
	"sort"
	"strconv"
	"strings"
)

// A source that has not been collected yet (REQ-478, ADR-0205, ADR-0218). A value or a link that points at an object only a source the KG has not
// collected makes is not a problem of the record: nothing is wrong with the row, the object is not there yet. The computation counts such a
// value, link or parent as "waiting for a source that is not collected" and writes no problem for it; its reference stays unresolved, so the run
// that collects the source resolves it. A source is collected when a run of it has been applied to the KG; one that was started and failed, was
// refused or is still on its first run is not (ADR-0218). What is waited for is decided by the plans: the definitions have a source that is not
// collected whose feeds make objects of the type the value, link or parent needs. Every wait has the reason the source is not collected
// (WaitNotYetIngested, WaitSourceDisabled, WaitSourceHeld), and is counted for the source it waits for, so that a wait that does not end is seen.
//
// A reference that waits is a starting record of a later run only when the run can resolve it (DormantRefs): the run of a source whose feeds make
// objects of the type the reference needs. The other runs leave it as it is and count how many wait (ADR-0218), so that a source that waits for
// months does not make every small run read all of them again.

// The reasons a source is not collected now, which every wait for it has (REQ-478).
const (
	// WaitNotYetIngested is a source that is neither disabled nor held: no run of it has been applied yet.
	WaitNotYetIngested = "not_yet_ingested"
	// WaitSourceDisabled is a source that is disabled in its definition, which starts no run until the definition is changed.
	WaitSourceDisabled = "source_disabled"
	// WaitSourceHeld is a source an operator put on hold or its breaker has cut off: it starts no run until it is let go.
	WaitSourceHeld = "source_held"
)

// WaitReasons are the reasons of a wait, in the order they are told.
func WaitReasons() []string { return []string{WaitNotYetIngested, WaitSourceDisabled, WaitSourceHeld} }

// WaitingRef is a feed or link definition of a plan whose unresolved rows wait for a source that is not collected: the source (its number
// in the KG), the number of the feed or link definition in its plan, and which of the two it is.
type WaitingRef struct {
	SrcNo int64
	Def   int
	Link  bool
}

// Key is the name of the reference in the counts of a run: the number of the source, f or l for a feed or a link definition, and its number.
func (r WaitingRef) Key() string {
	kind := "f"
	if r.Link {
		kind = "l"
	}
	return strconv.FormatInt(r.SrcNo, 10) + "/" + kind + strconv.Itoa(r.Def)
}

// ParseWaitingKey is the reference a key names (Key), and whether it is one.
func ParseWaitingKey(key string) (WaitingRef, bool) {
	slash := strings.IndexByte(key, '/')
	if slash < 1 || len(key) < slash+3 || (key[slash+1] != 'f' && key[slash+1] != 'l') {
		return WaitingRef{}, false
	}
	src, err := strconv.ParseInt(key[:slash], 10, 64)
	if err != nil || src < 0 {
		return WaitingRef{}, false
	}
	def, err := strconv.Atoi(key[slash+2:])
	if err != nil || def < 0 {
		return WaitingRef{}, false
	}
	return WaitingRef{SrcNo: src, Def: def, Link: key[slash+1] == 'l'}, true
}

// Waited is a source that a wait is for, and why the source is not collected.
type Waited struct {
	Source string
	Reason string
}

// WaitedRef is a reference that waits and one source it waits for: what the run keeps of the waiting of the whole KG, so that a read can count the rows that wait now.
type WaitedRef struct {
	Src    int64  `json:"src"`
	Def    int    `json:"def"`
	Link   bool   `json:"link"`
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// WaitedRefs are the references of the bundle that wait, one for each source each waits for.
func (b *PlanBundle) WaitedRefs() []WaitedRef {
	var out []WaitedRef
	for _, r := range b.WaitingRefs() {
		for _, w := range b.WaitedFor(r) {
			out = append(out, WaitedRef{Src: r.SrcNo, Def: r.Def, Link: r.Link, Source: w.Source, Reason: w.Reason})
		}
	}
	return out
}

// WaitingKeeper sets the problems aside: it takes the problems of the three kinds (a value with no object, a link whose end is not there,
// a parent that is not there) that the computation wrote for the feeds and link definitions given, out of the problems of the run, counts them
// by kind and by reference (WaitingRef.Key) in the record of the run, and gives the counts by kind. It is an optional port of the store of the
// runs, so a store that does not have it keeps every problem.
type WaitingKeeper interface {
	SetAsideWaiting(ctx context.Context, lease RunLease, refs []WaitingRef, waited []WaitedRef) (map[string]int, error)
}

// WithUncollected tells the bundle the plans of the sources the definitions have that the KG has not collected (no run of them has been applied to
// the KG), which is what the waiting is decided by. Every one is a source that is not yet ingested; WithUncollectedBecause says why else. It gives
// the bundle.
func (b *PlanBundle) WithUncollected(plans []*Plan) *PlanBundle {
	return b.WithUncollectedBecause(plans, nil)
}

// WithUncollectedBecause is WithUncollected with the reason each source is not collected, by its id (WaitNotYetIngested for one that has none).
func (b *PlanBundle) WithUncollectedBecause(plans []*Plan, why map[string]string) *PlanBundle {
	b.uncollected, b.uncollectedWhy = nil, nil
	for _, p := range plans {
		if p == nil {
			continue
		}
		if b.uncollected == nil {
			b.uncollected = map[string]map[int]bool{}
			b.uncollectedWhy = map[string]string{}
		}
		made := b.uncollected[p.Source.ID]
		if made == nil {
			made = map[int]bool{}
			b.uncollected[p.Source.ID] = made
		}
		b.uncollectedWhy[p.Source.ID] = WaitNotYetIngested
		if r := why[p.Source.ID]; r != "" {
			b.uncollectedWhy[p.Source.ID] = r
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
	// kind is the problem the need would give if nothing waited for it.
	kind string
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
			out = append(out, need{def: fp.index, typeNo: fp.typ.TypeNo, kind: ProblemOrphanValue})
			continue
		}
		for _, k := range fp.keys {
			for _, c := range k.ctxs() {
				out = append(out, need{def: fp.index, typeNo: c.parent.TypeNo, kind: ProblemContextParent})
			}
		}
	}
	for i, lp := range p.links {
		if lp.to != nil && lp.to.typeOK {
			out = append(out, need{def: i, typeNo: lp.to.typ.TypeNo, link: true, kind: ProblemLinkTarget})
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

// waitedOf is what a reference waits for: the sources that are not collected and make objects of a type a need of the reference points at, and the
// types. The sources are in the order of their ids.
func (b *PlanBundle) waitedOf(r WaitingRef) (ids []string, types []int, kind string) {
	p := b.plans[r.SrcNo]
	if p == nil {
		return nil, nil, ""
	}
	seen := map[string]bool{}
	for _, n := range needs(p) {
		if n.def != r.Def || n.link != r.Link || !b.waitsFor(n.typeNo) {
			continue
		}
		types, kind = append(types, n.typeNo), n.kind
		for id, made := range b.uncollected {
			if made[n.typeNo] && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	sort.Strings(ids)
	return ids, types, kind
}

// WaitedFor is the sources a reference waits for with the reason each is not collected, in the order of their ids.
func (b *PlanBundle) WaitedFor(r WaitingRef) []Waited {
	ids, _, _ := b.waitedOf(r)
	out := make([]Waited, 0, len(ids))
	for _, id := range ids {
		out = append(out, Waited{Source: id, Reason: b.uncollectedWhy[id]})
	}
	return out
}

// WaitingKind is the problem a reference that waits would have been (value_without_object, link_target_missing or context_parent_missing), or "" for a
// reference that does not wait.
func (b *PlanBundle) WaitingKind(r WaitingRef) string {
	_, _, kind := b.waitedOf(r)
	return kind
}

// DormantRefs are the references that wait whose run of the source given (its number) cannot resolve: a reference is solved by an object of a type
// a source that is not collected makes, and only the run of a source whose feeds make objects of that type puts such an object to the KG. The
// identification leaves them as they are and counts them (IdentifyStart.Dormant), so that a source that waits for a long time does not make every run
// of every other source read them again (ADR-0218).
func (b *PlanBundle) DormantRefs(run int64) []WaitingRef {
	var own map[int]bool
	if p := b.plans[run]; p != nil {
		own = map[int]bool{}
		for _, fp := range p.feeds {
			if fp.feed.CreatesObjects && fp.typeOK {
				own[fp.typ.TypeNo] = true
			}
		}
	}
	var out []WaitingRef
	for _, r := range b.WaitingRefs() {
		_, types, _ := b.waitedOf(r)
		resolves := false
		for _, t := range types {
			resolves = resolves || own[t]
		}
		if !resolves {
			out = append(out, r)
		}
	}
	return out
}

// WaitingCounts are what waits in a run, from its counts: by reference (WaitingRef.Key), the rows the computation set aside (aside) and the records the
// identification left unread because the run cannot resolve them (left). It gives the records left by the kind of problem they would have been, and
// the rows of both by the source they wait for.
func (b *PlanBundle) WaitingCounts(aside, left map[string]int) (leftKinds map[string]int, by []WaitingFor) {
	count := map[Waited]int{}
	leftKinds = map[string]int{}
	for i, m := range []map[string]int{aside, left} {
		for key, n := range m {
			r, ok := ParseWaitingKey(key)
			if !ok || n <= 0 {
				continue
			}
			kind := b.WaitingKind(r)
			if kind == "" {
				continue
			}
			if i == 1 {
				leftKinds[kind] += n
			}
			for _, w := range b.WaitedFor(r) {
				count[w] += n
			}
		}
	}
	for w, n := range count {
		by = append(by, WaitingFor{Source: w.Source, Reason: w.Reason, Count: n})
	}
	sort.Slice(by, func(i, j int) bool {
		if by[i].Source != by[j].Source {
			return by[i].Source < by[j].Source
		}
		return by[i].Reason < by[j].Reason
	})
	return leftKinds, by
}

// WaitingFor is the number of rows of a run that wait for one source, with the reason the source is not collected. A row that waits for two sources is
// counted for each of them, so the numbers of the sources may add up to more than the rows that wait.
type WaitingFor struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}
