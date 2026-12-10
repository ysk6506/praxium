package lineage

import (
	"errors"
)

// The directions of a walk of the graph: Down follows the flow of the data (what is made of a thing), Up goes against it (what a thing is
// made of), Both does the two.
const (
	Down = "down"
	Up   = "up"
	Both = "both"
)

// ErrNoStart is the error of a walk that starts at a node or an item the graph does not have.
var ErrNoStart = errors.New("no such node or item in the lineage")

// Start is where a walk of the whole graph begins: an item (every node it holds) or one node. None is the whole graph.
type Start struct{ ItemID, NodeID string }

// startNodes are the nodes a walk starts at.
func (g *Graph) startNodes(start Start) ([]string, error) {
	switch {
	case start.NodeID != "":
		if g.firstNode(start.NodeID) == "" {
			return nil, ErrNoStart
		}
		return []string{start.NodeID}, nil
	case start.ItemID != "":
		if _, ok := g.items[start.ItemID]; !ok {
			return nil, ErrNoStart
		}
		return g.ownedBy(start.ItemID), nil
	}
	return nil, nil
}

// Walk gives the nodes and edges a start reaches in a direction, or the whole graph for no start.
func (g *Graph) Walk(start Start, dir string) ([]Node, []Edge, error) {
	from, err := g.startNodes(start)
	if err != nil {
		return nil, nil, err
	}
	if start.NodeID == "" && start.ItemID == "" {
		return g.Nodes(), g.Edges(), nil
	}
	reach := map[string]bool{}
	for _, id := range from {
		reach[id] = true
	}
	for _, down := range []bool{true, false} {
		if want := map[bool]string{true: Down, false: Up}[down]; dir == Both || dir == want {
			addAll(reach, g.reach(from, down))
		}
	}
	nodes, edges := g.subgraph(reach)
	return nodes, edges, nil
}

// subgraph is the nodes of the set and the edges between them.
func (g *Graph) subgraph(in map[string]bool) ([]Node, []Edge) {
	var nodes []Node
	for _, id := range g.order {
		if in[id] {
			nodes = append(nodes, *g.nodes[id])
		}
	}
	var edges []Edge
	for _, e := range g.edges {
		if in[e.From] && in[e.To] {
			edges = append(edges, e)
		}
	}
	return nodes, edges
}

func addAll(into, from map[string]bool) {
	for id := range from {
		into[id] = true
	}
}

// reach is every node that can be reached from the start nodes, along the flow or against it.
func (g *Graph) reach(from []string, down bool) map[string]bool {
	seen := map[string]bool{}
	queue := append([]string(nil), from...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, i := range g.adj(id, down) {
			next := g.edges[i].To
			if !down {
				next = g.edges[i].From
			}
			if !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return seen
}

func (g *Graph) adj(id string, down bool) []int {
	if down {
		return g.out[id]
	}
	return g.in[id]
}

// reached is a node a change reaches and whether every edge of its way is a direct one (not a filter).
type reached struct {
	direct bool
	parent string
	edge   int
}

// WhatDepends says what a change of the target reaches (definitions-lineage.md 12-4): for a thing the data flows out of (an item, source,
// dataset, column or feed) the items, object types, attributes and link types that are made of it; for a type, an attribute or a link
// type, the mappings that make it. Deleting or retiring breaks what reads the thing itself; what only loses rows (a refinement that
// filters by a deleted column) may change; a modification may change what it reaches.
func (g *Graph) WhatDepends(t Target, action string) (Impact, error) {
	if action != ActionModify && action != ActionRetire && action != ActionDelete {
		return Impact{}, &ErrTarget{Field: "action", Reason: "unknown"}
	}
	r, err := g.resolve(t)
	if err != nil {
		return Impact{}, err
	}
	out := Impact{Target: r.res, Action: action, Depends: []Dependent{}, Types: []Affected{}, LinkTypes: []Affected{}}
	class := func(direct bool) string {
		if direct && action != ActionModify {
			return ClassWillBreak
		}
		return ClassMayChange
	}
	var hit map[string]reached
	if r.down {
		hit = g.flow(r.starts)
	} else {
		hit = g.makers(r.starts, t.Kind == TargetType)
	}
	dc := dependCtx{g: g, hit: hit, down: r.down, class: class, skip: g.ownItem(t, r)}
	dc.own = map[string]bool{}
	for _, id := range r.starts {
		dc.own[id] = true
	}
	out.Depends = dc.dependents()
	g.listAffected(&out, hit, class)
	return out, nil
}

// ownItem is the item that holds the target itself: it is the target's own, not a user of it.
func (g *Graph) ownItem(t Target, r resolution) string {
	if t.Kind == TargetItem {
		return t.ItemID
	}
	if n := g.nodes[r.res.ID]; n != nil && r.down {
		return n.ItemID
	}
	return ""
}

// flow is everything the data of the start nodes flows into, with how it gets there.
func (g *Graph) flow(starts []string) map[string]reached {
	hit := map[string]reached{}
	for _, s := range starts {
		hit[s] = reached{direct: true, edge: -1}
	}
	queue := append([]string(nil), starts...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, i := range g.out[id] {
			e := g.edges[i]
			direct := hit[id].direct && e.Kind != EdgeFilters
			if have, ok := hit[e.To]; ok && (have.direct || !direct) {
				continue
			}
			hit[e.To] = reached{direct: direct, parent: id, edge: i}
			queue = append(queue, e.To)
		}
	}
	return hit
}

// makers are what makes the start nodes: one step against the flow (the feeds and columns that give a type, attribute or link type its
// values), and for a type the link types its feeds are an end of.
func (g *Graph) makers(starts []string, withLinks bool) map[string]reached {
	hit := map[string]reached{}
	for _, s := range starts {
		hit[s] = reached{direct: true, edge: -1}
	}
	for _, s := range starts {
		for _, i := range g.in[s] {
			e := g.edges[i]
			if _, ok := hit[e.From]; !ok && e.Kind != EdgeHasColumn && e.Kind != EdgeHasDataset {
				hit[e.From] = reached{direct: true, parent: s, edge: i}
			}
		}
	}
	if withLinks {
		g.linksOfFeeds(hit)
		g.queryReaders(hit, starts)
	}
	return hit
}

// queryReaders adds the saved queries and the edge definitions whose text reads the type of the start nodes, and the saved queries that read the views of those edge
// definitions (ADR-0208), and the objectives and the rules of the alerts that are about them (ADR-0219): they depend on the type as the mappings that make it do.
func (g *Graph) queryReaders(hit map[string]reached, starts []string) {
	queue := append([]string(nil), starts...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, i := range g.out[id] {
			e := g.edges[i]
			if n := g.nodes[e.To]; e.Kind != EdgeReads || (n.Kind != NodeSavedQuery && n.Kind != NodeEdgeDefinition && !isMonitor(n.Kind)) {
				continue
			}
			if _, ok := hit[e.To]; !ok {
				hit[e.To] = reached{direct: true, parent: id, edge: i}
				queue = append(queue, e.To)
			}
		}
	}
}

// linksOfFeeds adds the link types the feeds among the reached nodes are an end of.
func (g *Graph) linksOfFeeds(hit map[string]reached) {
	var feeds []string
	for id := range hit {
		if g.nodes[id].Kind == NodeFeed {
			feeds = append(feeds, id)
		}
	}
	for _, id := range feeds {
		for _, i := range g.out[id] {
			if e := g.edges[i]; e.Kind == EdgeDefinesLink {
				if _, ok := hit[e.To]; !ok {
					hit[e.To] = reached{direct: hit[id].direct, parent: id, edge: i}
				}
			}
		}
	}
}

func (g *Graph) pathTo(hit map[string]reached, id string) []PathStep {
	var rev []PathStep
	for {
		h := hit[id]
		if h.edge < 0 || h.parent == "" {
			break
		}
		e := g.edges[h.edge]
		rev = append(rev, PathStep{Edge: e.Kind, From: e.From, To: e.To, Via: e.Via})
		id = h.parent
	}
	out := make([]PathStep, 0, len(rev))
	for i := len(rev) - 1; i >= 0; i-- {
		out = append(out, rev[i])
	}
	return out
}
