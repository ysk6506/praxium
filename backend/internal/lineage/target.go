package lineage

import (
	"strings"
)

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

// resolution is what a target names: the nodes it starts at and whether a change reaches what is made of them (down) or what makes use
// of them (up).
type resolution struct {
	res    Resolved
	starts []string
	down   bool
}

// required is the first of the fields (name, value pairs) that is empty.
func required(pairs ...string) error {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			return &ErrTarget{Field: pairs[i], Reason: "required"}
		}
	}
	return nil
}

// firstNode is the first of the ids the graph has, or "".
func (g *Graph) firstNode(ids ...string) string {
	for _, id := range ids {
		if _, ok := g.nodes[id]; ok {
			return id
		}
	}
	return ""
}

// ownedBy are the nodes an item holds.
func (g *Graph) ownedBy(item string) []string {
	var out []string
	for _, id := range g.order {
		if g.nodes[id].ItemID == item {
			out = append(out, id)
		}
	}
	return out
}

// resolve finds the nodes a target names.
func (g *Graph) resolve(t Target) (resolution, error) {
	switch t.Kind {
	case TargetItem:
		return g.resolveItem(t)
	case TargetType:
		return g.resolveType(t)
	case TargetLinkType:
		return g.resolveLinkType(t)
	}
	var err error
	var id, name, field string
	switch t.Kind {
	case TargetSource:
		err = required("source", t.Source)
		id, name, field = g.firstNode("source:"+t.Source), t.Source, "source"
	case TargetDataset:
		err = required("source", t.Source, "dataset", t.Dataset)
		id, name, field = g.firstNode("dataset:"+t.Source+"/"+t.Dataset, "refinement:"+t.Source+"/"+t.Dataset), t.Dataset, "dataset"
	case TargetColumn:
		err = required("source", t.Source, "dataset", t.Dataset, "column", t.Column)
		id, name, field = g.firstNode(colID(t.Source, t.Dataset, t.Column)), t.Dataset+"."+t.Column, "column"
	case TargetFeed:
		err = required("feed", t.Feed)
		id, name, field = g.firstNode("feed:"+t.Feed), t.Feed, "feed"
	case TargetAttribute:
		err = required("object_type", t.ObjectType, "attribute", t.Attribute)
		id, name, field = g.firstNode("attribute:"+t.ObjectType+"."+t.Attribute, "identifier:"+t.ObjectType+"."+t.Attribute), t.ObjectType+"."+t.Attribute, "attribute"
	default:
		return resolution{}, &ErrTarget{Field: "kind", Reason: "unknown"}
	}
	if err != nil {
		return resolution{}, err
	}
	if id == "" {
		return resolution{}, &ErrTarget{Field: field, Reason: "unknown"}
	}
	// the flow leaves a source, dataset, column or feed; an attribute is made by what flows into it
	return resolution{res: Resolved{Kind: t.Kind, ID: id, Name: name}, starts: []string{id}, down: t.Kind != TargetAttribute}, nil
}

func (g *Graph) resolveItem(t Target) (resolution, error) {
	if err := required("item_id", t.ItemID); err != nil {
		return resolution{}, err
	}
	it, ok := g.items[t.ItemID]
	if !ok {
		return resolution{}, &ErrTarget{Field: "item_id", Reason: "unknown"}
	}
	return resolution{res: Resolved{Kind: it.Kind, ID: it.ItemID, Name: it.Name}, starts: g.ownedBy(t.ItemID), down: true}, nil
}

// resolveType starts at an object type and its attributes and identifiers.
func (g *Graph) resolveType(t Target) (resolution, error) {
	if err := required("object_type", t.ObjectType); err != nil {
		return resolution{}, err
	}
	id := g.firstNode("type:" + t.ObjectType)
	if id == "" {
		return resolution{}, &ErrTarget{Field: "object_type", Reason: "unknown"}
	}
	starts := []string{id}
	for _, nid := range g.order {
		if n := g.nodes[nid]; n.ObjectType == t.ObjectType && (n.Kind == NodeAttribute || n.Kind == NodeIdentifier) {
			starts = append(starts, nid)
		}
	}
	return resolution{res: Resolved{Kind: TargetType, ID: id, Name: t.ObjectType}, starts: starts}, nil
}

// resolveLinkType starts at a link type and its attributes.
func (g *Graph) resolveLinkType(t Target) (resolution, error) {
	if err := required("link_type", t.LinkType); err != nil {
		return resolution{}, err
	}
	id := g.firstNode("link_type:" + t.LinkType)
	if id == "" {
		return resolution{}, &ErrTarget{Field: "link_type", Reason: "unknown"}
	}
	starts := []string{id}
	for _, nid := range g.order {
		if strings.HasPrefix(nid, "link_attribute:"+t.LinkType+".") {
			starts = append(starts, nid)
		}
	}
	return resolution{res: Resolved{Kind: TargetLinkType, ID: id, Name: t.LinkType}, starts: starts}, nil
}
