package main

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/consumers"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// Lineage implements httpapi.DefinitionItems: the lineage of the sources and mappings of the head of the definitions (REQ-172, REQ-186),
// computed from the stored documents when asked. The mappings are paired with their sources as a compile of the set pairs them.
func (s *itemsDesk) Lineage(ctx context.Context) (*lineage.Graph, error) {
	st, items, err := s.head(ctx)
	if err != nil {
		return nil, err
	}
	return lineageOfHead(ctx, st, items)
}

// lineageOfHead is the lineage of the items of the head of a model state.
func lineageOfHead(ctx context.Context, st *modelState, items []definitions.ResolvedItem) (*lineage.Graph, error) {
	if st == nil || !st.hasHead {
		return lineage.Build(lineage.Input{}), nil
	}
	hash, err := effectiveHash(st.std, st.head)
	if err != nil {
		return nil, err
	}
	docs, err := ingestionOf(items)
	if err != nil {
		return nil, err
	}
	in := lineage.Input{SetNo: st.head.No, SetHash: hash.String()}
	for name, src := range docs.sources {
		in.Sources = append(in.Sources, lineage.SourceDoc{ItemID: docs.items[ingest.ItemKindSource][name].ItemID, Source: src})
	}
	if len(docs.mappings) > 0 {
		plans, err := setCheck{st: st}.compiled(ctx, items)
		if err != nil {
			return nil, err
		}
		for _, p := range plans {
			name := p.Mapping.ID
			in.Mappings = append(in.Mappings, lineage.MappingDoc{ItemID: docs.items[ingest.ItemKindMapping][name].ItemID, Mapping: p.Mapping, SourceID: p.Source.ID})
		}
	}
	in.Queries = queryDocsOf(st, items)
	return lineage.Build(in), nil
}

// queryDocsOf gives the saved queries and the edge definitions of the items to the lineage, with what their text reads: the object types of the model whose views
// it names and, for a saved query, the edge definitions whose views it names (ADR-0208). A document that is not read as one gives none.
func queryDocsOf(st *modelState, items []definitions.ResolvedItem) []lineage.QueryDoc {
	reg, errs := st.registry()
	if len(errs) > 0 {
		reg = st.std
	}
	edgeViews := edgeViewsOf(items)
	var out []lineage.QueryDoc
	for _, it := range items {
		if it.Kind != definitions.KindSavedQuery && it.Kind != definitions.KindEdgeDefinition {
			continue
		}
		var doc struct {
			SQL string `json:"sql"`
		}
		if json.Unmarshal(it.Body, &doc) != nil {
			continue
		}
		d := lineage.QueryDoc{ItemID: it.ItemID, Kind: it.Kind, Edge: it.Kind == definitions.KindEdgeDefinition, Name: it.Name}
		for _, r := range consumers.StaticReads(doc.SQL, reg) {
			d.Types = append(d.Types, r.Type)
		}
		if !d.Edge {
			d.Edges = edgesNamedIn(doc.SQL, edgeViews)
		}
		out = append(out, d)
	}
	return out
}

// edgeViewsOf maps the name of the view of each edge definition among the items to its id.
func edgeViewsOf(items []definitions.ResolvedItem) map[string]string {
	edgeViews := map[string]string{}
	for _, it := range items {
		if it.Kind == definitions.KindEdgeDefinition {
			if view, err := pgschema.EdgeViewName(it.Name); err == nil {
				edgeViews[view] = it.Name
			}
		}
	}
	return edgeViews
}

// edgesNamedIn are the ids of the edge definitions whose views a text names, in order.
func edgesNamedIn(sql string, edgeViews map[string]string) []string {
	var out []string
	names := consumers.NamesIn(sql)
	for view, id := range edgeViews {
		if names[view] {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}
