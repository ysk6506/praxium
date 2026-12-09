package main

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/lineage"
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
	return lineage.Build(in), nil
}
