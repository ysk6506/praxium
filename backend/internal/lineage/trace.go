package lineage

import (
	"errors"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// Trace answers which record and which rule of the definitions a value of the KG comes from (REQ-122, ADR-0008 decision 21): the
// reference an object, attribute or link keeps names the record (source, dataset, row key), and the rules are found by reading the
// mappings of the source again for that dataset, as a run reads them. Values are not stored with their rules; the rules are those of
// the definition set the graph is made of, which the caller compares with the set the KG was built with.

// ErrRef is a reference that is not of the form <source>/<dataset>/<row key>.
var ErrRef = errors.New("a source reference is <source>/<dataset>/<row key>")

// TraceQuery asks for one value: the reference it keeps, and the attribute of an object type, or the link type (and one of its
// attributes) it is of.
type TraceQuery struct {
	SourceRef  string
	ObjectType string
	Attribute  string
	LinkType   string
}

// Record is the record a reference names.
type Record struct {
	SourceID string `json:"source"`
	Dataset  string `json:"dataset"`
	RowKey   string `json:"row_key"`
}

// OpStep is one operation of a refinement the value passed: AffectsValue says it rewrites or fills the column of the value.
type OpStep struct {
	Op           string `json:"op"`
	Column       string `json:"column"`
	Function     string `json:"function,omitempty"`
	AffectsValue bool   `json:"affects_value"`
}

// RefinementStep is a refinement of the way from the dataset to the feed.
type RefinementStep struct {
	ID  string   `json:"id"`
	Ops []OpStep `json:"ops"`
}

// Rule is one rule of the definitions that can give the value: the feed or link definition, the column, and the refinements between.
type Rule struct {
	Mapping ItemRef `json:"mapping"`
	// Feed is the feed of the value (the feed that reads the From end of a link definition); LinkDef is the link definition, for a link.
	Feed    string `json:"feed"`
	LinkDef string `json:"link_def,omitempty"`
	// Role is what the column is for: attribute, identity, link_attribute, or link for the link itself.
	Role string `json:"role"`
	// Dataset is what the feed reads: the dataset, or the last refinement.
	Dataset string `json:"dataset"`
	Column  string `json:"column,omitempty"`
	// Fixed is true for a link attribute that is a fixed value of the definition and has no column.
	Fixed       bool             `json:"fixed,omitempty"`
	Rank        int              `json:"rank"`
	Basis       string           `json:"basis,omitempty"`
	Approximate bool             `json:"approximate,omitempty"`
	Refinements []RefinementStep `json:"refinements"`
	FromColumns []string         `json:"from_columns,omitempty"`
	ToColumns   []string         `json:"to_columns,omitempty"`
	ToFeed      string           `json:"to_feed,omitempty"`
	ObjectType  string           `json:"object_type,omitempty"`
	LinkType    string           `json:"link_type,omitempty"`
	Attribute   string           `json:"attribute,omitempty"`
}

// TraceResult is the answer of Trace.
type TraceResult struct {
	Record Record `json:"record"`
	// Source is the item of the source, when the definitions have it.
	Source *ItemRef `json:"source,omitempty"`
	Rules  []Rule   `json:"rules"`
}

// ParseRef reads <source>/<dataset>/<row key>: the key may hold slashes, the first two parts do not.
func ParseRef(ref string) (Record, error) {
	parts := strings.SplitN(ref, "/", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return Record{}, ErrRef
	}
	return Record{SourceID: parts[0], Dataset: parts[1], RowKey: parts[2]}, nil
}

// chain is the dataset a feed reads from through its refinements: the dataset it comes from, and the refinements between, in the order
// the rows pass them.
func chain(m ingest.Mapping, id string) (root string, steps []ingest.Refinement) {
	byID := map[string]ingest.Refinement{}
	for _, r := range m.Refinements {
		byID[r.ID] = r
	}
	for i := 0; i <= len(m.Refinements); i++ {
		r, ok := byID[id]
		if !ok {
			break
		}
		steps = append([]ingest.Refinement{r}, steps...)
		id = r.Input
	}
	return id, steps
}

func refinementSteps(steps []ingest.Refinement, column string) []RefinementStep {
	out := []RefinementStep{}
	for _, r := range steps {
		st := RefinementStep{ID: r.ID, Ops: []OpStep{}}
		for _, op := range r.Ops {
			st.Ops = append(st.Ops, OpStep{Op: op.Op, Column: op.Column, Function: op.Func, AffectsValue: column != "" && op.Op != ingest.OpFilter && (op.Column == column || slices.Contains(op.Into, column) || slices.Contains(op.Columns, column) || renamedTo(op, column))})
		}
		out = append(out, st)
	}
	return out
}

// Trace finds the rules that can give the value the query names, for the record its reference names.
func (g *Graph) Trace(q TraceQuery) (TraceResult, error) {
	rec, err := ParseRef(q.SourceRef)
	if err != nil {
		return TraceResult{}, err
	}
	out := TraceResult{Record: rec, Rules: []Rule{}}
	if s, ok := g.sources[rec.SourceID]; ok {
		out.Source = &ItemRef{ItemID: s.ItemID, Kind: ingest.ItemKindSource, Name: s.Source.ID}
	}
	for _, md := range g.mappings {
		if md.SourceID != rec.SourceID {
			continue
		}
		mref := g.items[md.ItemID]
		if q.LinkType != "" {
			out.Rules = append(out.Rules, g.linkRules(md, mref, rec, q)...)
			continue
		}
		out.Rules = append(out.Rules, g.attributeRules(md, mref, rec, q)...)
	}
	return out, nil
}

func (g *Graph) attributeRules(md MappingDoc, mref ItemRef, rec Record, q TraceQuery) []Rule {
	var out []Rule
	for _, f := range md.Mapping.Feeds {
		if f.ObjectType != q.ObjectType {
			continue
		}
		root, steps := chain(md.Mapping, f.Dataset)
		if root != rec.Dataset {
			continue
		}
		rule := func(role, column string, rank int) Rule {
			return Rule{Mapping: mref, Feed: f.ID, Role: role, Dataset: f.Dataset, Column: column, Rank: rank, Basis: f.Basis, Approximate: f.Approximate,
				Refinements: refinementSteps(steps, column), ObjectType: f.ObjectType, Attribute: q.Attribute}
		}
		out = append(out, feedRules(f, q.Attribute, rule)...)
	}
	return out
}

// feedRules are the rules of a feed that give an attribute (or a key part, or an identifier): rule makes one from its role, column and rank.
func feedRules(f ingest.Feed, attribute string, rule func(role, column string, rank int) Rule) []Rule {
	var out []Rule
	for _, a := range f.Attributes {
		if a.Attribute == attribute {
			out = append(out, rule("attribute", a.Column, a.Rank))
		}
	}
	for _, key := range f.Identity {
		if key.Scheme == attribute && key.Column != "" {
			out = append(out, rule("identity", key.Column, key.Priority))
		}
		for _, c := range key.Components {
			if c.Property == attribute && c.Column != "" {
				out = append(out, rule("identity", c.Column, key.Priority))
			}
		}
	}
	for _, id := range f.Identifiers {
		if id.Scheme == attribute {
			out = append(out, rule("identifier", id.Column, 0))
		}
	}
	return out
}

func (g *Graph) linkRules(md MappingDoc, mref ItemRef, rec Record, q TraceQuery) []Rule {
	feeds := map[string]ingest.Feed{}
	for _, f := range md.Mapping.Feeds {
		feeds[f.ID] = f
	}
	var out []Rule
	for _, l := range md.Mapping.Links {
		from, ok := feeds[l.From.Feed]
		if !ok || l.LinkType != q.LinkType {
			continue
		}
		root, steps := chain(md.Mapping, from.Dataset)
		if root != rec.Dataset {
			continue
		}
		base := Rule{Mapping: mref, Feed: from.ID, LinkDef: l.ID, Dataset: from.Dataset, Basis: l.Basis, Refinements: refinementSteps(steps, ""),
			FromColumns: l.From.Columns, ToColumns: l.To.Columns, ToFeed: l.To.Feed, LinkType: l.LinkType}
		if base.Basis == "" {
			base.Basis = from.Basis
		}
		if q.Attribute == "" {
			base.Role = "link"
			out = append(out, base)
			continue
		}
		for _, a := range l.Attributes {
			if a.Attribute != q.Attribute {
				continue
			}
			r := base
			r.Role, r.Column, r.Fixed, r.Attribute = "link_attribute", a.Column, a.Column == "", a.Attribute
			r.Refinements = refinementSteps(steps, a.Column)
			out = append(out, r)
		}
	}
	return out
}

// renamedTo says whether an operation gives a column that name.
func renamedTo(op ingest.Op, column string) bool {
	for _, to := range op.Rename {
		if to == column {
			return true
		}
	}
	return false
}
