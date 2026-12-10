// Package lineage is the lineage of the definitions (definitions-lineage.md, REQ-172, REQ-186): a graph from the sources, through their
// datasets and columns and the refinements of a mapping, to the attributes of the object types and the link types, built from the
// documents of the definition set. It answers what the definitions of a thing depend on, what a change of one of them reaches
// (WhatDepends) and which rule of the definitions a value of the KG comes from (Trace, REQ-122).
//
// The graph is computed from the stored documents when asked and stores nothing: a definition set is small, and the refinement
// operations are a closed list, so every column that comes from another is known from the documents alone.
package lineage

import (
	"slices"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The kinds of a node.
const (
	NodeSource        = "source"
	NodeDataset       = "dataset"
	NodeColumn        = "column"
	NodeRefinement    = "refinement"
	NodeFeed          = "feed"
	NodeObjectType    = "object_type"
	NodeAttribute     = "attribute"
	NodeIdentifier    = "identifier"
	NodeLinkType      = "link_type"
	NodeLinkAttribute = "link_attribute"
	// NodeSavedQuery and NodeEdgeDefinition are the saved queries and the edge definitions of the definition set (ADR-0208): what reads the object types and, for a
	// saved query, the views of the edge definitions.
	NodeSavedQuery     = "saved_query"
	NodeEdgeDefinition = "edge_definition"
)

// The kinds of an edge. An edge runs the way the data flows: From is what is read and To is what it is read into.
const (
	// EdgeHasDataset runs from a source to its dataset, and EdgeHasColumn from a dataset or refinement to its column.
	EdgeHasDataset = "has_dataset"
	EdgeHasColumn  = "has_column"
	// EdgeReads runs from a dataset or refinement to the refinement or feed that reads it; from an object type to the saved query or the edge definition whose text
	// reads it, and from an edge definition to the saved query that names its view.
	EdgeReads = "reads"
	// EdgeColumnFrom runs from a column to the column of a refinement it becomes; Op says which operations rewrite it.
	EdgeColumnFrom = "column_from"
	// EdgeFilters runs from a column that a refinement filters by to the refinement: it changes which rows are left, not a value.
	EdgeFilters = "filters"
	// EdgeMapsTo runs from a column to the attribute, key part, identifier or link attribute a feed or link definition gives it to.
	EdgeMapsTo = "maps_to"
	// EdgeProduces runs from a feed to the object type, attributes and identifiers it makes.
	EdgeProduces = "produces"
	// EdgeDefinesLink runs from a column or feed that a link definition reads to the link type it makes; Role says which end.
	EdgeDefinesLink = "defines_link"
)

// The classes of what a change reaches (definitions-lineage.md 12-4).
const (
	ClassWillBreak = "will_break"
	ClassMayChange = "may_change"
)

// Node is one thing of the lineage.
type Node struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	// ItemID is the definition item that holds the node: the source for its datasets and columns, the mapping for refinements and
	// feeds. Types and attributes belong to the model and have none.
	ItemID     string `json:"item_id,omitempty"`
	Source     string `json:"source,omitempty"`
	Dataset    string `json:"dataset,omitempty"`
	Column     string `json:"column,omitempty"`
	ObjectType string `json:"object_type,omitempty"`
	Attribute  string `json:"attribute,omitempty"`
}

// Edge is one dependency.
type Edge struct {
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to"`
	// Via is the feed, refinement or link definition that makes the dependency, ItemID the item whose document says it.
	Via    string `json:"via,omitempty"`
	ItemID string `json:"item_id,omitempty"`
	Op     string `json:"op,omitempty"`
	Role   string `json:"role,omitempty"`
}

// ItemRef names a definition item.
type ItemRef struct {
	ItemID string `json:"item_id"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
}

// SourceDoc is a source of the definition set with the item it is stored in.
type SourceDoc struct {
	ItemID string
	Source ingest.Source
}

// MappingDoc is a mapping of the definition set with its item and the id of the source it is compiled with.
type MappingDoc struct {
	ItemID   string
	Mapping  ingest.Mapping
	SourceID string
}

// QueryDoc is a saved query or an edge definition of the definition set with what its text reads, as the caller worked it out (a reading of the names in the text,
// so it errs wide): the object types, and for a saved query the edge definitions whose views it names. Kind is the item kind of the definition (ItemKind).
type QueryDoc struct {
	ItemID string
	Kind   string
	// Edge says the document is an edge definition and not a saved query.
	Edge bool
	// Name is the id of the saved query or of the edge definition.
	Name  string
	Types []string
	Edges []string
}

// Input is what a graph is built from.
type Input struct {
	SetNo    int64
	SetHash  string
	Sources  []SourceDoc
	Mappings []MappingDoc
	// Queries are the saved queries and the edge definitions.
	Queries []QueryDoc
}

// Graph is the lineage of one definition set.
type Graph struct {
	SetNo   int64
	SetHash string

	nodes    map[string]*Node
	order    []string
	edges    []Edge
	seen     map[edgeKey]bool
	out, in  map[string][]int
	items    map[string]ItemRef
	sources  map[string]SourceDoc
	mappings []MappingDoc
}

type edgeKey struct{ kind, from, to, via, role string }

// Nodes are the nodes in the order they were made, Edges the edges in the same way.
func (g *Graph) Nodes() []Node {
	out := make([]Node, 0, len(g.order))
	for _, id := range g.order {
		out = append(out, *g.nodes[id])
	}
	return out
}

// Edges are the edges of the graph.
func (g *Graph) Edges() []Edge { return append([]Edge(nil), g.edges...) }

// Node is the node of an id.
func (g *Graph) Node(id string) (Node, bool) {
	n, ok := g.nodes[id]
	if !ok {
		return Node{}, false
	}
	return *n, true
}

// Item is the item of an id.
func (g *Graph) Item(id string) (ItemRef, bool) {
	it, ok := g.items[id]
	return it, ok
}

func (g *Graph) addNode(n Node) *Node {
	if have, ok := g.nodes[n.ID]; ok {
		return have
	}
	g.nodes[n.ID] = &n
	g.order = append(g.order, n.ID)
	return &n
}

func (g *Graph) addEdge(e Edge) {
	k := edgeKey{e.Kind, e.From, e.To, e.Via, e.Role}
	if g.seen[k] {
		return
	}
	g.seen[k] = true
	g.edges = append(g.edges, e)
	i := len(g.edges) - 1
	g.out[e.From] = append(g.out[e.From], i)
	g.in[e.To] = append(g.in[e.To], i)
}

// Build makes the graph of a definition set. A mapping whose source is not in the input is left out.
func Build(in Input) *Graph {
	g := &Graph{SetNo: in.SetNo, SetHash: in.SetHash, nodes: map[string]*Node{}, seen: map[edgeKey]bool{}, out: map[string][]int{}, in: map[string][]int{},
		items: map[string]ItemRef{}, sources: map[string]SourceDoc{}}
	for _, s := range in.Sources {
		g.items[s.ItemID] = ItemRef{ItemID: s.ItemID, Kind: ingest.ItemKindSource, Name: s.Source.ID}
		g.sources[s.Source.ID] = s
		g.addSource(s)
	}
	for _, m := range in.Mappings {
		g.items[m.ItemID] = ItemRef{ItemID: m.ItemID, Kind: ingest.ItemKindMapping, Name: m.Mapping.ID}
	}
	feeds := map[string]feedHome{}
	for _, m := range in.Mappings {
		if _, ok := g.sources[m.SourceID]; !ok {
			continue
		}
		g.mappings = append(g.mappings, m)
		g.addMapping(m, feeds)
	}
	for _, m := range g.mappings {
		g.addLinks(m, feeds)
	}
	g.addQueries(in.Queries)
	return g
}

// queryNode is the node of a saved query or an edge definition by its kind and its id.
func queryNode(edge bool, name string) (id, nodeKind string) {
	if edge {
		return "edge_definition:" + name, NodeEdgeDefinition
	}
	return "saved_query:" + name, NodeSavedQuery
}

// addQueries puts the saved queries and the edge definitions in the graph: each is a node of its item, read from the object types its text names, and a saved
// query is read from the edge definitions whose views it names.
func (g *Graph) addQueries(docs []QueryDoc) {
	for _, d := range docs {
		g.items[d.ItemID] = ItemRef{ItemID: d.ItemID, Kind: d.Kind, Name: d.Name}
		id, kind := queryNode(d.Edge, d.Name)
		g.addNode(Node{ID: id, Kind: kind, Name: d.Name, ItemID: d.ItemID})
		for _, t := range d.Types {
			tid := "type:" + t
			g.addNode(Node{ID: tid, Kind: NodeObjectType, Name: t, ObjectType: t})
			g.addEdge(Edge{Kind: EdgeReads, From: tid, To: id, Via: d.Name, ItemID: d.ItemID})
		}
	}
	for _, d := range docs {
		id, _ := queryNode(d.Edge, d.Name)
		for _, e := range d.Edges {
			eid, _ := queryNode(true, e)
			if _, ok := g.nodes[eid]; ok {
				g.addEdge(Edge{Kind: EdgeReads, From: eid, To: id, Via: d.Name, ItemID: d.ItemID, Role: "edge_view"})
			}
		}
	}
}

// feedHome is where the rows of a feed are read: its source and the dataset or refinement it names.
type feedHome struct{ source, dataset string }

func colID(src, set, col string) string { return "column:" + src + "/" + set + "/" + col }

func (g *Graph) addSource(s SourceDoc) {
	sid := "source:" + s.Source.ID
	g.addNode(Node{ID: sid, Kind: NodeSource, Name: s.Source.ID, ItemID: s.ItemID, Source: s.Source.ID})
	for _, d := range s.Source.Datasets {
		did := "dataset:" + s.Source.ID + "/" + d.ID
		g.addNode(Node{ID: did, Kind: NodeDataset, Name: d.ID, ItemID: s.ItemID, Source: s.Source.ID, Dataset: d.ID})
		g.addEdge(Edge{Kind: EdgeHasDataset, From: sid, To: did, ItemID: s.ItemID})
		for _, c := range d.Columns {
			cid := colID(s.Source.ID, d.ID, c.Name)
			g.addNode(Node{ID: cid, Kind: NodeColumn, Name: c.Name, ItemID: s.ItemID, Source: s.Source.ID, Dataset: d.ID, Column: c.Name})
			g.addEdge(Edge{Kind: EdgeHasColumn, From: did, To: cid, ItemID: s.ItemID})
		}
	}
}

// setNode is the node of a dataset or a refinement of a source by its id.
func (g *Graph) setNode(src, id string, refs map[string]bool) string {
	if refs[id] {
		return "refinement:" + src + "/" + id
	}
	return "dataset:" + src + "/" + id
}

func refIDs(m ingest.Mapping) map[string]bool {
	out := map[string]bool{}
	for _, r := range m.Refinements {
		out[r.ID] = true
	}
	return out
}

// datasetColumns are the columns of every dataset of a source, in order.
func datasetColumns(src ingest.Source) map[string][]string {
	out := map[string][]string{}
	for _, d := range src.Datasets {
		for _, c := range d.Columns {
			out[d.ID] = append(out[d.ID], c.Name)
		}
	}
	return out
}

// derived is a column an operation leaves: the columns of the input of the refinement it is made of, and the operations that rewrite it
// (none for a column that is only passed on).
type derived struct {
	name string
	from []string
	ops  []string
}

// refiner follows the columns through the operations of a refinement.
type refiner struct {
	cols     []derived
	filtered []string
}

func (r *refiner) find(name string) *derived {
	for i := range r.cols {
		if r.cols[i].name == name {
			return &r.cols[i]
		}
	}
	return nil
}

// make adds the columns an operation makes (a name that is already a column is left alone), each made of the input columns from.
func (r *refiner) make(op ingest.Op, names, from []string) {
	for _, n := range names {
		if r.find(n) == nil {
			r.cols = append(r.cols, derived{name: n, from: slices.Clone(from), ops: []string{op.Op}})
		}
	}
}

// rewrite notes that an operation rewrites a column where it is.
func (r *refiner) rewrite(op ingest.Op) {
	if col := r.find(op.Column); col != nil {
		col.ops = append(col.ops, op.Op)
	}
}

func (r *refiner) apply(op ingest.Op) {
	var from []string
	if col := r.find(op.Column); col != nil {
		from = col.from
	}
	switch op.Op {
	case ingest.OpFilter:
		r.filtered = append(r.filtered, from...)
	case ingest.OpFillEmpty, ingest.OpReplace, ingest.OpCast:
		r.rewrite(op)
	case ingest.OpLookupReplace:
		if len(op.Into) == 0 {
			r.rewrite(op)
		} else {
			r.make(op, op.Into, from)
		}
	case ingest.OpSplitColumn, ingest.OpRegexExtract:
		r.make(op, op.Into, from)
	case ingest.OpConcat:
		var all []string
		for _, n := range op.Columns {
			if c := r.find(n); c != nil {
				all = append(all, c.from...)
			}
		}
		r.make(op, op.Into, all)
	case ingest.OpSelectRename:
		r.cols = selectRename(r.cols, op)
	}
}

// refine follows the operations of a refinement over the columns of its input (as the compile of a mapping does) and gives the columns
// they leave, each with the input columns it comes from, and the input columns the filters look at.
func refine(input []string, ops []ingest.Op) (out []derived, filtered []string) {
	r := &refiner{}
	for _, c := range input {
		r.cols = append(r.cols, derived{name: c, from: []string{c}})
	}
	for _, op := range ops {
		r.apply(op)
	}
	return r.cols, r.filtered
}

// selectRename keeps the columns an operation names (all when it names none) and gives them their new names.
func selectRename(cols []derived, op ingest.Op) []derived {
	kept := cols
	if len(op.Columns) > 0 {
		kept = nil
		for _, n := range op.Columns {
			for _, c := range cols {
				if c.name == n && !slices.ContainsFunc(kept, func(k derived) bool { return k.name == n }) {
					kept = append(kept, c)
				}
			}
		}
	}
	out := slices.Clone(kept)
	for i := range out {
		if to, ok := op.Rename[out[i].name]; ok {
			out[i].name = to
			out[i].ops = append(slices.Clone(out[i].ops), op.Op)
		}
	}
	return out
}

func (g *Graph) addMapping(md MappingDoc, feeds map[string]feedHome) {
	src, m := g.sources[md.SourceID].Source, md.Mapping
	refs := refIDs(m)
	cols := datasetColumns(src)
	for _, r := range m.Refinements {
		rid := "refinement:" + src.ID + "/" + r.ID
		g.addNode(Node{ID: rid, Kind: NodeRefinement, Name: r.ID, ItemID: md.ItemID, Source: src.ID, Dataset: r.ID})
		g.addEdge(Edge{Kind: EdgeReads, From: g.setNode(src.ID, r.Input, refs), To: rid, Via: r.ID, ItemID: md.ItemID})
		out, filtered := refine(cols[r.Input], r.Ops)
		for _, c := range filtered {
			g.addEdge(Edge{Kind: EdgeFilters, From: colID(src.ID, r.Input, c), To: rid, Via: r.ID, ItemID: md.ItemID, Op: ingest.OpFilter})
		}
		names := make([]string, 0, len(out))
		for _, c := range out {
			names = append(names, c.name)
			cid := colID(src.ID, r.ID, c.name)
			g.addNode(Node{ID: cid, Kind: NodeColumn, Name: c.name, ItemID: md.ItemID, Source: src.ID, Dataset: r.ID, Column: c.name})
			g.addEdge(Edge{Kind: EdgeHasColumn, From: rid, To: cid, ItemID: md.ItemID})
			for _, from := range c.from {
				g.addEdge(Edge{Kind: EdgeColumnFrom, From: colID(src.ID, r.Input, from), To: cid, Via: r.ID, ItemID: md.ItemID, Op: join(c.ops)})
			}
		}
		cols[r.ID] = names
	}
	for _, f := range m.Feeds {
		feeds[f.ID] = feedHome{source: src.ID, dataset: f.Dataset}
		g.addFeed(md, src.ID, f, refs)
	}
}

func join(ss []string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}

func (g *Graph) addFeed(md MappingDoc, src string, f ingest.Feed, refs map[string]bool) {
	fid := "feed:" + f.ID
	g.addNode(Node{ID: fid, Kind: NodeFeed, Name: f.ID, ItemID: md.ItemID, Source: src, Dataset: f.Dataset, ObjectType: f.ObjectType})
	g.addEdge(Edge{Kind: EdgeReads, From: g.setNode(src, f.Dataset, refs), To: fid, Via: f.ID, ItemID: md.ItemID})
	tid := "type:" + f.ObjectType
	g.addNode(Node{ID: tid, Kind: NodeObjectType, Name: f.ObjectType, ObjectType: f.ObjectType})
	g.addEdge(Edge{Kind: EdgeProduces, From: fid, To: tid, Via: f.ID, ItemID: md.ItemID})
	target := func(kind, role, name, column string) {
		if name == "" {
			return
		}
		id := kind + ":" + f.ObjectType + "." + name
		g.addNode(Node{ID: id, Kind: kind, Name: f.ObjectType + "." + name, ObjectType: f.ObjectType, Attribute: name})
		g.addEdge(Edge{Kind: EdgeProduces, From: fid, To: id, Via: f.ID, ItemID: md.ItemID, Role: role})
		if column != "" {
			g.addEdge(Edge{Kind: EdgeMapsTo, From: colID(src, f.Dataset, column), To: id, Via: f.ID, ItemID: md.ItemID, Role: role})
		}
	}
	for _, a := range f.Attributes {
		target(NodeAttribute, "attribute", a.Attribute, a.Column)
	}
	for _, key := range f.Identity {
		target(NodeIdentifier, "identity", key.Scheme, key.Column)
		for _, c := range key.Components {
			target(NodeAttribute, "identity", c.Property, c.Column)
		}
	}
	for _, id := range f.Identifiers {
		target(NodeIdentifier, "identifier", id.Scheme, id.Column)
	}
}

func (g *Graph) addLinks(md MappingDoc, feeds map[string]feedHome) {
	for _, l := range md.Mapping.Links {
		lid := "link_type:" + l.LinkType
		g.addNode(Node{ID: lid, Kind: NodeLinkType, Name: l.LinkType})
		for _, end := range []struct {
			role string
			end  ingest.LinkEnd
		}{{"from", l.From}, {"to", l.To}} {
			home, ok := feeds[end.end.Feed]
			if !ok {
				continue
			}
			g.addEdge(Edge{Kind: EdgeDefinesLink, From: "feed:" + end.end.Feed, To: lid, Via: l.ID, ItemID: md.ItemID, Role: end.role + "_feed"})
			for _, c := range end.end.Columns {
				g.addEdge(Edge{Kind: EdgeDefinesLink, From: colID(home.source, home.dataset, c), To: lid, Via: l.ID, ItemID: md.ItemID, Role: end.role})
			}
		}
		home, ok := feeds[l.From.Feed]
		if !ok {
			continue
		}
		for _, a := range l.Attributes {
			if a.Column == "" {
				continue
			}
			id := "link_attribute:" + l.LinkType + "." + a.Attribute
			g.addNode(Node{ID: id, Kind: NodeLinkAttribute, Name: l.LinkType + "." + a.Attribute, Attribute: a.Attribute})
			g.addEdge(Edge{Kind: EdgeMapsTo, From: colID(home.source, home.dataset, a.Column), To: id, Via: l.ID, ItemID: md.ItemID, Role: "link_attribute"})
		}
	}
}

// sortedKeys is a helper for the answers that list a set in a stable order.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
