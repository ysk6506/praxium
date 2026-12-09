package lineage

import (
	"errors"
	"sort"
	"strings"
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

// Walk gives the nodes and edges a start reaches in a direction, or the whole graph for no start.
func (g *Graph) Walk(start Start, dir string) ([]Node, []Edge, error) {
	var from []string
	switch {
	case start.NodeID != "":
		if _, ok := g.nodes[start.NodeID]; !ok {
			return nil, nil, ErrNoStart
		}
		from = []string{start.NodeID}
	case start.ItemID != "":
		if _, ok := g.items[start.ItemID]; !ok {
			return nil, nil, ErrNoStart
		}
		for _, id := range g.order {
			if g.nodes[id].ItemID == start.ItemID {
				from = append(from, id)
			}
		}
	default:
		return g.Nodes(), g.Edges(), nil
	}
	reach := map[string]bool{}
	if dir == Down || dir == Both {
		for id := range g.reach(from, true) {
			reach[id] = true
		}
	}
	if dir == Up || dir == Both {
		for id := range g.reach(from, false) {
			reach[id] = true
		}
	}
	for _, id := range from {
		reach[id] = true
	}
	var nodes []Node
	for _, id := range g.order {
		if reach[id] {
			nodes = append(nodes, *g.nodes[id])
		}
	}
	var edges []Edge
	for _, e := range g.edges {
		if reach[e.From] && reach[e.To] {
			edges = append(edges, e)
		}
	}
	return nodes, edges, nil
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

// The kinds of a target of WhatDepends.
const (
	TargetItem      = "item"
	TargetSource    = "source"
	TargetDataset   = "dataset"
	TargetColumn    = "column"
	TargetFeed      = "feed"
	TargetType      = "object_type"
	TargetAttribute = "attribute"
	TargetLinkType  = "link_type"
)

// The actions a change can be (definitions-lineage.md 12-4).
const (
	ActionModify = "modify"
	ActionRetire = "retire"
	ActionDelete = "delete"
)

// Target is the thing a change is about. Which fields it needs depends on Kind: an item an ItemID; a source Source; a dataset (or
// refinement) Source and Dataset; a column Source, Dataset and Column; a feed Feed; an object type ObjectType; an attribute ObjectType
// and Attribute; a link type LinkType.
type Target struct {
	Kind                                              string
	ItemID, Source, Dataset, Column, Feed, ObjectType string
	Attribute, LinkType                               string
}

// Resolved says which node or item a target is.
type Resolved struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// PathStep is one edge of the way from the target to what it reaches.
type PathStep struct {
	Edge string `json:"edge"`
	From string `json:"from"`
	To   string `json:"to"`
	Via  string `json:"via,omitempty"`
}

// Dependent is a definition item a change reaches.
type Dependent struct {
	ItemRef
	Class string `json:"class"`
	// Nodes are what of the item is reached (the most Limit of them), Paths how the first ones are reached from the target.
	Nodes []string     `json:"nodes"`
	Paths [][]PathStep `json:"paths"`
}

// Affected is an object type or link type a change reaches, with the attributes of it that are reached.
type Affected struct {
	Name       string   `json:"name"`
	Class      string   `json:"class"`
	Attributes []string `json:"attributes"`
}

// Impact is the answer of WhatDepends.
type Impact struct {
	Target    Resolved    `json:"target"`
	Action    string      `json:"action"`
	Depends   []Dependent `json:"depends"`
	Types     []Affected  `json:"types"`
	LinkTypes []Affected  `json:"link_types"`
}

// The most nodes and paths an item of an answer lists.
const (
	maxNodesPerItem = 20
	maxPathsPerItem = 3
)

// ErrTarget is a target that is incomplete or unknown; its text says which field is wanted.
type ErrTarget struct{ Field, Reason string }

func (e *ErrTarget) Error() string { return e.Field + ": " + e.Reason }

// resolve finds the nodes a target names and whether the change reaches what is made of them (true) or what makes use of them (false).
func (g *Graph) resolve(t Target) (r Resolved, starts []string, down bool, err error) {
	need := func(field, v string) error {
		if v == "" {
			return &ErrTarget{Field: field, Reason: "required"}
		}
		return nil
	}
	node := func(kind, id, name string, fields ...string) (Resolved, []string, error) {
		if _, ok := g.nodes[id]; !ok {
			return r, nil, &ErrTarget{Field: fields[0], Reason: "unknown"}
		}
		return Resolved{Kind: kind, ID: id, Name: name}, []string{id}, nil
	}
	switch t.Kind {
	case TargetItem:
		if err = need("item_id", t.ItemID); err != nil {
			return
		}
		it, ok := g.items[t.ItemID]
		if !ok {
			return r, nil, false, &ErrTarget{Field: "item_id", Reason: "unknown"}
		}
		for _, id := range g.order {
			if g.nodes[id].ItemID == t.ItemID {
				starts = append(starts, id)
			}
		}
		return Resolved{Kind: it.Kind, ID: it.ItemID, Name: it.Name}, starts, true, nil
	case TargetSource:
		if err = need("source", t.Source); err != nil {
			return
		}
		r, starts, err = node(TargetSource, "source:"+t.Source, t.Source, "source")
		return r, starts, true, err
	case TargetDataset:
		if err = errors.Join(need("source", t.Source), need("dataset", t.Dataset)); err != nil {
			return
		}
		id := "dataset:" + t.Source + "/" + t.Dataset
		if _, ok := g.nodes[id]; !ok {
			id = "refinement:" + t.Source + "/" + t.Dataset
		}
		r, starts, err = node(TargetDataset, id, t.Dataset, "dataset")
		return r, starts, true, err
	case TargetColumn:
		if err = errors.Join(need("source", t.Source), need("dataset", t.Dataset), need("column", t.Column)); err != nil {
			return
		}
		r, starts, err = node(TargetColumn, colID(t.Source, t.Dataset, t.Column), t.Dataset+"."+t.Column, "column")
		return r, starts, true, err
	case TargetFeed:
		if err = need("feed", t.Feed); err != nil {
			return
		}
		r, starts, err = node(TargetFeed, "feed:"+t.Feed, t.Feed, "feed")
		return r, starts, true, err
	case TargetType:
		if err = need("object_type", t.ObjectType); err != nil {
			return
		}
		r, starts, err = node(TargetType, "type:"+t.ObjectType, t.ObjectType, "object_type")
		if err != nil {
			return
		}
		for _, id := range g.order {
			if n := g.nodes[id]; n.ObjectType == t.ObjectType && (n.Kind == NodeAttribute || n.Kind == NodeIdentifier) {
				starts = append(starts, id)
			}
		}
		return r, starts, false, nil
	case TargetAttribute:
		if err = errors.Join(need("object_type", t.ObjectType), need("attribute", t.Attribute)); err != nil {
			return
		}
		id := "attribute:" + t.ObjectType + "." + t.Attribute
		if _, ok := g.nodes[id]; !ok {
			id = "identifier:" + t.ObjectType + "." + t.Attribute
		}
		r, starts, err = node(TargetAttribute, id, t.ObjectType+"."+t.Attribute, "attribute")
		return r, starts, false, err
	case TargetLinkType:
		if err = need("link_type", t.LinkType); err != nil {
			return
		}
		starts = nil
		r, starts, err = node(TargetLinkType, "link_type:"+t.LinkType, t.LinkType, "link_type")
		if err != nil {
			return
		}
		for _, id := range g.order {
			if n := g.nodes[id]; n.Kind == NodeLinkAttribute && strings.HasPrefix(id, "link_attribute:"+t.LinkType+".") {
				starts = append(starts, id)
			}
		}
		return r, starts, false, nil
	}
	return r, nil, false, &ErrTarget{Field: "kind", Reason: "unknown"}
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
	res, starts, down, err := g.resolve(t)
	if err != nil {
		return Impact{}, err
	}
	out := Impact{Target: res, Action: action, Depends: []Dependent{}, Types: []Affected{}, LinkTypes: []Affected{}}
	class := func(direct bool) string {
		if direct && action != ActionModify {
			return ClassWillBreak
		}
		return ClassMayChange
	}
	var hit map[string]reached
	if down {
		hit = g.flow(starts)
	} else {
		hit = g.makers(starts, t.Kind == TargetType)
	}
	own := map[string]bool{}
	for _, id := range starts {
		own[id] = true
	}
	g.listDepends(&out, hit, own, res, t, class, down)
	g.listAffected(&out, hit, class)
	return out, nil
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
			if e.Kind == EdgeHasColumn || e.Kind == EdgeHasDataset {
				continue
			}
			if _, ok := hit[e.From]; !ok {
				hit[e.From] = reached{direct: true, parent: s, edge: i}
			}
		}
	}
	if withLinks {
		for id, h := range hit {
			if g.nodes[id].Kind != NodeFeed {
				continue
			}
			for _, i := range g.out[id] {
				if e := g.edges[i]; e.Kind == EdgeDefinesLink {
					if _, ok := hit[e.To]; !ok {
						hit[e.To] = reached{direct: h.direct, parent: id, edge: i}
					}
				}
			}
		}
	}
	return hit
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

// refers says whether the document of an edge names the thing it reads: the edge breaks when that is gone. A column that a refinement
// only passes on, and what a node holds or makes, name nothing.
func refers(e Edge) bool {
	switch e.Kind {
	case EdgeReads, EdgeFilters, EdgeMapsTo, EdgeDefinesLink, EdgeProduces:
		return true
	case EdgeColumnFrom:
		return e.Op != ""
	}
	return false
}

// listDepends names the items whose documents a change reaches. Going with the flow, an item is reached by an edge of its document
// that leaves a reached node; it breaks when that edge names what is gone (refers) and the way to it was all direct, else it may change.
// Going against the flow, the items are those that name the target.
func (g *Graph) listDepends(out *Impact, hit map[string]reached, own map[string]bool, res Resolved, t Target, class func(bool) string, down bool) {
	skip := ""
	if t.Kind == TargetItem {
		skip = t.ItemID
	} else if n := g.nodes[res.ID]; n != nil && down {
		// the item that holds the target itself is the target's own, not a user of it
		skip = n.ItemID
	}
	type acc struct {
		direct bool
		nodes  map[string]bool
		first  []PathStep
		edges  []Edge
	}
	byItem := map[string]*acc{}
	touch := func(e Edge, direct bool, node string) {
		if e.ItemID == "" || e.ItemID == skip {
			return
		}
		a := byItem[e.ItemID]
		if a == nil {
			a = &acc{nodes: map[string]bool{}}
			byItem[e.ItemID] = a
		}
		a.direct = a.direct || direct
		a.nodes[node] = true
		a.edges = append(a.edges, e)
	}
	for id, h := range hit {
		for _, i := range g.adjEdges(id, down) {
			e := g.edges[i]
			if own[id] && !down {
				continue
			}
			if down {
				touch(e, h.direct && refers(e), e.To)
			}
		}
		if !down && h.edge >= 0 {
			touch(g.edges[h.edge], true, id)
		}
	}
	for _, item := range sortedKeys(byItem) {
		a := byItem[item]
		d := Dependent{ItemRef: g.items[item], Class: class(a.direct), Nodes: sortedKeys(a.nodes), Paths: [][]PathStep{}}
		if len(d.Nodes) > maxNodesPerItem {
			d.Nodes = d.Nodes[:maxNodesPerItem]
		}
		for _, e := range a.edges {
			if len(d.Paths) == maxPathsPerItem {
				break
			}
			path := g.pathTo(hit, e.From)
			d.Paths = append(d.Paths, append(path, PathStep{Edge: e.Kind, From: e.From, To: e.To, Via: e.Via}))
		}
		out.Depends = append(out.Depends, d)
	}
}

// adjEdges are the edges that leave a node (with the flow) or that enter it.
func (g *Graph) adjEdges(id string, down bool) []int { return g.adj(id, down) }

func (g *Graph) listAffected(out *Impact, hit map[string]reached, class func(bool) string) {
	types, links := map[string]*Affected{}, map[string]*Affected{}
	add := func(m map[string]*Affected, name, attr string, direct bool) {
		a := m[name]
		if a == nil {
			a = &Affected{Name: name, Class: ClassMayChange, Attributes: []string{}}
			m[name] = a
		}
		if c := class(direct); c == ClassWillBreak {
			a.Class = c
		}
		if attr != "" {
			a.Attributes = append(a.Attributes, attr)
		}
	}
	for id, h := range hit {
		n := g.nodes[id]
		switch n.Kind {
		case NodeObjectType:
			add(types, n.ObjectType, "", h.direct)
		case NodeAttribute, NodeIdentifier:
			add(types, n.ObjectType, n.Attribute, h.direct)
		case NodeLinkType:
			add(links, n.Name, "", h.direct)
		case NodeLinkAttribute:
			name := strings.TrimSuffix(strings.TrimPrefix(n.ID, "link_attribute:"), "."+n.Attribute)
			add(links, name, n.Attribute, h.direct)
		}
	}
	for _, k := range sortedKeys(types) {
		sort.Strings(types[k].Attributes)
		out.Types = append(out.Types, *types[k])
	}
	for _, k := range sortedKeys(links) {
		sort.Strings(links[k].Attributes)
		out.LinkTypes = append(out.LinkTypes, *links[k])
	}
}
