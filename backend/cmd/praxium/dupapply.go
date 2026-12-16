package main

import (
	"context"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The part of the server that gives the job dupapply (ADR-0242 decision 4) what the definitions say: the rows of the exceptions at the head, and the order of the sources
// the values of two merged objects are ordered by. Both are read from the head once for a pass, so the job decides on one state of the definitions.

// dupHead reads the head of the definitions of the data folder.
type dupHead struct {
	dir string
	d   deps
	reg func() *model.Registry

	mu     sync.Mutex
	placer duplicates.Placer
}

var _ duplicates.Decisions = (*dupHead)(nil)

// Rows implements duplicates.Decisions: the rows of every item of the exceptions of the head, and the order of the sources of the head is kept for the pass.
func (h *dupHead) Rows(ctx context.Context) ([]duplicates.Decision, error) {
	st, err := openModelState(h.dir, true, h.d)
	if err != nil || !st.hasHead {
		return nil, err
	}
	items, err := st.svc.SetItems(ctx, st.head.No)
	if err != nil {
		return nil, err
	}
	plans, err := setCheck{st: st}.compiled(ctx, items)
	if err != nil {
		plans = nil // the order of the sources is not known: the values of two merged objects are ordered by the id of the source alone
	}
	h.mu.Lock()
	h.placer = h.placerOf(plans)
	h.mu.Unlock()
	return h.rowsOf(items, int(st.head.No)), nil
}

// rowsOf are the rows of the items of the exceptions, each with the type it is about; an item whose type the model does not have has no rows to apply.
func (h *dupHead) rowsOf(items []definitions.ResolvedItem, set int) []duplicates.Decision {
	reg := h.reg()
	var out []duplicates.Decision
	for _, it := range items {
		if it.Kind != definitions.KindIdentityExceptions {
			continue
		}
		doc, problems := duplicates.ParseExceptions(it.Body)
		ot, ok := reg.ObjectTypeByName(doc.Type)
		if len(problems) > 0 || !ok {
			continue
		}
		for _, row := range doc.Rows {
			out = append(out, duplicates.Decision{TypeID: ot.ID.String(), TypeName: ot.Name, Set: set, Row: row})
		}
	}
	return out
}

// Placer is the order of the sources of the pass that read the rows last.
func (h *dupHead) Placer() duplicates.Placer {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.placer
}

// placerOf puts the value of a record at the place its source has for the attribute: the rank of the attribute in its feeds, the rank of the source, the id of the source.
func (h *dupHead) placerOf(plans []*ingest.Plan) duplicates.Placer {
	rank := ingest.SourceRankOf(plans)
	reg := h.reg()
	return func(typeNo, attrNo int, ref string) duplicates.Place {
		source := duplicates.SourceOf(ref)
		ot, ok := reg.ObjectTypeByNo(typeNo)
		if !ok {
			return duplicates.Place{SourceID: source}
		}
		for _, p := range reg.EffectiveProperties(ot.ID) {
			if p.AttrNo == attrNo {
				srank, arank := rank(ot.Name, p.Name, source)
				return duplicates.Place{AttrRank: arank, SourceRank: srank, SourceID: source}
			}
		}
		return duplicates.Place{SourceID: source}
	}
}
