package ingest

import (
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The links the contexts declare (ADR-0138, ingestion-at-scale-identity.md 2.5): a key of a feed that begins with a context names the parent
// of the row's object, and the declaration makes the link of the context's type from the object to that parent, with the feed's basis and
// grade and the feed's record as its source. The computation of the links reads it as a link definition of its own that has no To side: one
// for each feed and each link type of the contexts of its keys (two keys of one feed whose contexts are of one type declare one link, so a
// record does not make the same link twice), numbered after the link definitions of the mapping. The other end is the parent the
// identification found for those keys, which the database gives.

// ctxLinkPlan is the link the contexts of one link type of a feed declare: the feed, the link type, and the keys of the feed that have a context of
// that type, each as ContextKey says (the place of the key in the feed's, and which of its contexts it is).
type ctxLinkPlan struct {
	feed *feedPlan
	lt   model.LinkType
	keys []int
}

// contextKeyStep is what the number of a key of a context's definition grows by for each context of the key before the one the definition is for.
const contextKeyStep = 1 << 16

// ContextKey is the number a definition of a context gives a key of its feed: the place of the key in the feed's keys, and, for the second and
// third context of a key that has several (ADR-0262), the step that many times more. The number of a key whose first context it is is its place.
func ContextKey(ord, branch int) int { return ord + branch*contextKeyStep }

// SplitContextKey is ContextKey the other way: the place of the key and which of its contexts the definition is for.
func SplitContextKey(code int) (ord, branch int) { return code % contextKeyStep, code / contextKeyStep }

// contextLinks is the links the contexts of the feeds declare, in the order of the feeds, and of the link types by the first key of each.
func (p *Plan) contextLinks() []ctxLinkPlan {
	var out []ctxLinkPlan
	for _, fp := range p.feeds {
		at := map[model.LinkTypeID]int{}
		for ord, k := range fp.keys {
			for branch, c := range k.ctxs() {
				i, ok := at[c.link.ID]
				if !ok {
					i = len(out)
					at[c.link.ID] = i
					out = append(out, ctxLinkPlan{feed: fp, lt: c.link})
				}
				out[i].keys = append(out[i].keys, ContextKey(ord, branch))
			}
		}
	}
	return out
}

// noAttrs is the attributes of a link a context declares: it has none.
func noAttrs(Row, string) (map[int]graph.Attr, []string) { return map[int]graph.Attr{}, nil }

// contextEnd reads the end of the link a context declares: the database gives the parent as the other end (Targets is 1), or says that the
// keys of the record gave parents that are different objects (2), or that the parent is no object a table knows (0). A record whose
// parent is not found has no such end: the identification says why.
func (c *LinkComputer) contextEnd(plan *Plan, pr *Preparer, e *RecomputeEnd) (*LinkEndResult, *LinkCandidate, []RecomputedProblem, error) {
	links := c.contexts(e.SrcNo, plan)
	i := e.Def - len(plan.links)
	if i >= len(links) {
		return nil, nil, nil, nil
	}
	cl := links[i]
	at, ok := pr.ids[cl.feed.feed.Dataset]
	row, err := pr.rowOf(e.Key, e.Fields)
	if !ok || err != nil {
		return nil, nil, nil, nil
	}
	views, _ := pr.refine(row)
	v := views[at]
	res := &LinkEndResult{Rid: e.Rid, Def: e.Def, Hash: e.Hash, Held: v.held}
	switch {
	case e.Targets == 0:
		return res, nil, nil, nil
	case e.Targets > 1 && v.held:
		return res, nil, nil, nil // a record a rule filtered out reports nothing
	case e.Targets > 1:
		reason := "the keys of feed " + cl.feed.feed.ID + " give parents in the context " + cl.lt.Name + " that are different objects, so the row makes no " +
			cl.lt.Name + " link"
		return res, nil, []RecomputedProblem{{SrcNo: e.SrcNo, DatasetNo: e.DatasetNo, Key: e.Key, Feed: e.Def, Kind: ProblemLinkAmbiguous, Reason: reason}}, nil
	}
	fp := cl.feed
	cand, err := c.made(plan, linkMade{lt: cl.lt, grade: fp.grade, basis: fp.basis, dataset: fp.feed.Dataset, defID: fp.feed.ID, attrs: noAttrs}, e, v)
	if err != nil {
		return nil, nil, nil, err
	}
	res.Ref = cand.Row.Ref
	return res, cand, nil, nil
}

// contexts is the links the contexts of the plan of a source declare, worked out once.
func (c *LinkComputer) contexts(src int64, plan *Plan) []ctxLinkPlan {
	if c.ctxs == nil {
		c.ctxs = map[int64][]ctxLinkPlan{}
	}
	links, ok := c.ctxs[src]
	if !ok {
		links = plan.contextLinks()
		c.ctxs[src] = links
	}
	return links
}
