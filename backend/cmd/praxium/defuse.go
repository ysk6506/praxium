package main

import (
	"bytes"
	"context"
	"fmt"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The history of the definitions as the organization properties need it (ADR-0142 decision 6, ADR-0163): which
// properties every revision of every overlay item has had (so a new property never gets an id one of them had), and
// which properties every revision of every mapping item has named (so a property no mapping ever named can be removed).
// It is read from the definition store alone; no KG is read. The mappings are read with the parser of ingestion, never
// by looking for text.

// defHistory is what the history says. An overlay item with a revision this build cannot read is broken: none of its
// properties is judged unused.
type defHistory struct {
	std      *model.Registry
	overlays map[string][]model.Overlay
	broken   map[string]bool
	uses     model.MappingUses
}

// readDefHistory reads every set of the store for the items it has ever held, then every revision of the overlay and
// mapping items among them. The sets are numbered from 1 to the head without a gap, so the walk sees every item that
// any set held; an item no set holds was never merged.
func readDefHistory(ctx context.Context, st *modelState) (*defHistory, error) {
	h := &defHistory{std: st.std, overlays: map[string][]model.Overlay{}, broken: map[string]bool{}}
	if st.svc == nil {
		return h, nil
	}
	head, ok, err := st.svc.Head(ctx)
	if err != nil || !ok {
		return h, err
	}
	ids := map[string]bool{}
	for no := int64(1); no <= head.No; no++ {
		set, err := st.svc.Set(ctx, no)
		if err != nil {
			return nil, err
		}
		for _, e := range set.Entries {
			ids[e.ItemID] = true
		}
	}
	for _, id := range sortedKeys(ids) {
		it, err := st.svc.Item(ctx, id)
		if err != nil {
			return nil, err
		}
		if it.Kind != model.OverlayKind && it.Kind != ingest.ItemKindMapping {
			continue
		}
		revs, err := st.svc.ItemHistory(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, r := range revs {
			h.addRevision(it, r.RevNo, r.Body)
		}
	}
	return h, nil
}

// addRevision reads one revision of an overlay or a mapping item into the history.
func (h *defHistory) addRevision(it definitions.Item, revNo int64, body []byte) {
	if it.Kind == model.OverlayKind {
		o, err := model.ParseOverlay(body)
		if err != nil {
			h.broken[it.ID] = true
			return
		}
		h.overlays[it.ID] = append(h.overlays[it.ID], o)
		return
	}
	m, err := ingest.ParseMapping(bytes.NewReader(body))
	if err != nil {
		h.uses.Unreadable = append(h.uses.Unreadable, fmt.Sprintf("mapping %s revision %d", it.Name, revNo))
		return
	}
	h.uses.Uses = append(h.uses.Uses, mappingUses(m)...)
}

// withSet adds what the mappings of a set that a merge would make name: those of the merged set count as merged.
func (h *defHistory) withSet(items []definitions.ResolvedItem) *defHistory {
	out := *h
	out.uses.Uses = append([]model.MappingUse(nil), h.uses.Uses...)
	out.uses.Unreadable = append([]string(nil), h.uses.Unreadable...)
	for _, it := range items {
		if it.Kind == ingest.ItemKindMapping {
			out.addRevision(definitions.Item{ID: it.ItemID, Kind: it.Kind, Name: it.Name}, it.RevNo, it.Body)
		}
	}
	return &out
}

// mappingUses lists the properties a mapping names: the attributes of every feed and the property components of every
// identity key, with the parents of the context components, each with the object type it is a property of.
func mappingUses(m ingest.Mapping) []model.MappingUse {
	var out []model.MappingUse
	for _, f := range m.Feeds {
		for _, a := range f.Attributes {
			out = append(out, model.MappingUse{ObjectType: f.ObjectType, Name: a.Attribute})
		}
		for _, im := range f.Identity {
			out = append(out, componentUses(f.ObjectType, im.Components)...)
		}
	}
	return out
}

func componentUses(objectType string, components []ingest.KeyComponent) []model.MappingUse {
	var out []model.MappingUse
	for _, c := range components {
		if c.Property != "" {
			out = append(out, model.MappingUse{ObjectType: objectType, Name: c.Property})
		}
		if c.Parent != nil {
			out = append(out, componentUses(c.Parent.ObjectType, c.Parent.Identity.Components)...)
		}
	}
	return out
}

// unusedOf is the judgement of one overlay item: a property of it is unused when no mapping of the history named it
// by any name or alias it has had. A nil history judges nothing unused.
func (h *defHistory) unusedOf(itemID string, target model.OverlayTarget) func(model.Property) bool {
	if h == nil {
		return nil
	}
	return func(p model.Property) bool {
		if h.broken[itemID] {
			return false
		}
		names := model.NamesInHistory(append(h.overlays[itemID], model.Overlay{Properties: []model.Property{p}}), p.ID)
		return !model.UsedInMappings(h.std, target, names, h.uses)
	}
}

// allOverlays are the overlays of every revision of every overlay item, in the order of the item IDs.
func (h *defHistory) allOverlays() []model.Overlay {
	if h == nil {
		return nil
	}
	ids := make([]string, 0, len(h.overlays))
	for id := range h.overlays {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []model.Overlay
	for _, id := range ids {
		out = append(out, h.overlays[id]...)
	}
	return out
}
