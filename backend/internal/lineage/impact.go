package lineage

import (
	"sort"
	"strings"
)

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

// dependCtx is what the items a change reaches are found from.
type dependCtx struct {
	g     *Graph
	hit   map[string]reached
	own   map[string]bool
	skip  string
	down  bool
	class func(bool) string
}

// itemAcc gathers what of an item a change reaches.
type itemAcc struct {
	direct bool
	nodes  map[string]bool
	edges  []Edge
}

// dependents names the items whose documents a change reaches. Going with the flow, an item is reached by an edge of its document that
// leaves a reached node; it breaks when that edge names what is gone (refers) and the way to it was all direct, else it may change.
// Going against the flow, the items are those that name the target.
func (dc dependCtx) dependents() []Dependent {
	byItem := map[string]*itemAcc{}
	touch := func(e Edge, direct bool, node string) {
		if e.ItemID == "" || e.ItemID == dc.skip {
			return
		}
		a := byItem[e.ItemID]
		if a == nil {
			a = &itemAcc{nodes: map[string]bool{}}
			byItem[e.ItemID] = a
		}
		a.direct = a.direct || direct
		a.nodes[node] = true
		a.edges = append(a.edges, e)
	}
	for id, h := range dc.hit {
		if !dc.down {
			if h.edge >= 0 {
				touch(dc.g.edges[h.edge], true, id)
			}
			continue
		}
		for _, i := range dc.g.out[id] {
			e := dc.g.edges[i]
			touch(e, h.direct && refers(e), e.To)
		}
	}
	return dc.build(byItem)
}

func (dc dependCtx) build(byItem map[string]*itemAcc) []Dependent {
	out := []Dependent{}
	for _, item := range sortedKeys(byItem) {
		a := byItem[item]
		d := Dependent{ItemRef: dc.g.items[item], Class: dc.class(a.direct), Nodes: sortedKeys(a.nodes), Paths: [][]PathStep{}}
		if len(d.Nodes) > maxNodesPerItem {
			d.Nodes = d.Nodes[:maxNodesPerItem]
		}
		for _, e := range a.edges {
			if len(d.Paths) == maxPathsPerItem {
				break
			}
			path := dc.g.pathTo(dc.hit, e.From)
			d.Paths = append(d.Paths, append(path, PathStep{Edge: e.Kind, From: e.From, To: e.To, Via: e.Via}))
		}
		out = append(out, d)
	}
	return out
}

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
