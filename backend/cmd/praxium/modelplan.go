package main

import (
	"bytes"
	"context"
	"slices"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// attrCounter is the counter of the ledger of the definitions that hands out the numbers of organization properties.
// Its value is the next number to give; it only goes up, and it goes up in the same write as the revision that
// uses the numbers, so a number is never given twice.
const attrCounter = "next_attr_no"

// modelPlan is what a file of organization properties would do to what is stored: the properties as they would be
// stored (with ids and numbers), what changes against the stored ones, and every error and warning found. Nothing is
// written to make it; check shows it and apply writes it.
type modelPlan struct {
	// wanted are the overlays of the file with ids and numbers filled in; final adds the stored overlays the file left
	// out, which is the model the stored definitions plus the file would make.
	base          model.Definitions
	wanted, final []model.Overlay
	// changed are the overlays whose stored content differs from the wanted one (all of the new ones).
	changed []model.Overlay
	// gone are the stored overlay items that leave the definitions: every property of them is removed (ADR-0163).
	gone     []model.Overlay
	changes  []planChange
	errs     []*kernel.Error
	warnings []model.OverlayWarning
	// nextNo is the value of the counter after the numbers this plan gives; issued is how many it gives.
	nextNo, issued int
}

// planChange is one change to one property of one overlay, in the words the output uses.
type planChange struct {
	Overlay  string           `json:"overlay"`
	Target   string           `json:"target"`
	Property string           `json:"property"`
	Name     string           `json:"name"`
	Kind     model.ChangeKind `json:"kind"`
	Field    string           `json:"field"`
	Detail   string           `json:"detail"`
}

// planModel works out what the file would do. A file that cannot be read at all is the only error returned; what is
// wrong with the contents is in the plan, all of it at once.
func planModel(st *modelState, data []byte) (*modelPlan, error) {
	wanted, err := model.ParseOrgModelFile(data, st.base)
	if err != nil {
		return nil, err
	}
	return planOverlays(st, wanted)
}

// planOverlays is planModel for the overlays the file said already: wanted is the whole model of organization properties the caller wants, the overlays
// the head holds that it leaves out being the ones it removes.
func planOverlays(st *modelState, wanted []model.Overlay) (*modelPlan, error) {
	next, err := st.nextNumber()
	if err != nil {
		return nil, err
	}
	p := &modelPlan{base: st.base, nextNo: next}
	storedBy := map[string]model.Overlay{}
	for _, o := range st.stored {
		storedBy[o.ItemID()] = o
	}
	wanted = withoutEmptyNew(wanted, storedBy)
	keepOldNames(wanted, storedBy)
	held, err := st.openProperties(context.Background())
	if err != nil {
		return nil, err
	}
	wanted = reuseOpenNumbers(wanted, storedBy, held)
	hist, err := planHistory(st)
	if err != nil {
		return nil, err
	}
	p.wanted = model.FillOverlaysAfter(st.base, st.stored, wanted, hist.allOverlays(), func() int {
		n := p.nextNo
		p.nextNo++
		p.issued++
		return n
	})
	p.final = append([]model.Overlay(nil), p.wanted...)
	p.classify(st, hist)
	_, p.errs = model.ComposeRegistry(st.base, p.final)
	p.warnings = model.OverlayWarnings(st.base, p.final)
	return p, nil
}

// keepOldNames makes a rename what it should be: a property of the file that has the id of a stored one and another name
// keeps the stored name as an alias, so the old name goes on working in mappings and in questions. The file does not
// have to say so.
func keepOldNames(wanted []model.Overlay, storedBy map[string]model.Overlay) {
	for _, o := range wanted {
		prev, had := storedBy[o.ItemID()]
		if !had {
			continue
		}
		for i := range o.Properties {
			p := &o.Properties[i]
			for _, old := range prev.Properties {
				if old.ID == p.ID && !p.ID.IsZero() && old.Name != p.Name && !slices.Contains(p.Aliases, old.Name) {
					p.Aliases = append(p.Aliases, old.Name)
				}
			}
		}
	}
}

// withoutEmptyNew drops an overlay that has no property and is not stored: it would add nothing.
func withoutEmptyNew(wanted []model.Overlay, storedBy map[string]model.Overlay) []model.Overlay {
	var out []model.Overlay
	for _, o := range wanted {
		if _, ok := storedBy[o.ItemID()]; ok || len(o.Properties) > 0 {
			out = append(out, o)
		}
	}
	return out
}

// planHistory reads the history of the definitions for the plan: a property without an id gets one that no revision
// had, and a stored property the file leaves out is removed when no mapping ever used it. A folder without definitions
// has no history.
func planHistory(st *modelState) (*defHistory, error) {
	if st.svc == nil || !st.hasHead {
		return nil, nil
	}
	return readDefHistory(context.Background(), st)
}

// anyPropertyGone says whether a property of stored is not in next, by its id.
func anyPropertyGone(stored, next []model.Overlay) bool {
	ids := map[string]bool{}
	for _, o := range next {
		for _, pr := range o.Properties {
			ids[pr.ID.String()] = true
		}
	}
	for _, o := range stored {
		for _, pr := range o.Properties {
			if !ids[pr.ID.String()] {
				return true
			}
		}
	}
	return false
}

// classify compares every wanted overlay with the stored one and every stored overlay the file leaves out with an
// empty one: the file says the whole state, so a property it does not mention is a property gone. A property gone
// that no mapping ever used is removed (hist judges); an overlay left out whose properties are all removed leaves.
func (p *modelPlan) classify(st *modelState, hist *defHistory) {
	compareOverlays(st.stored, p.wanted, hist.unusedOf, func(o, prev model.Overlay, had, left bool, changes []model.Change) {
		p.note(o, prev, changes)
		switch {
		case left && !model.HasBreaking(changes):
			p.gone = append(p.gone, prev)
		case left:
			p.final = append(p.final, prev)
		case !had || !sameBody(prev, o):
			p.changed = append(p.changed, o)
		}
	})
	sort.SliceStable(p.final, func(i, j int) bool { return p.final[i].ItemID() < p.final[j].ItemID() })
}

// compareOverlays compares every overlay of next with the stored one of its item (had says there is one) and every
// stored overlay that next leaves out (left) with an empty one, and gives each to visit with its changes. unusedOf gives
// the judgement of the properties that are gone of an item (defHistory.unusedOf; a nil history judges none). "model
// check", "model apply" and the check of a merged set (defcheck.go) judge with this one comparison.
func compareOverlays(stored, next []model.Overlay, unusedOf func(string, model.OverlayTarget) func(model.Property) bool,
	visit func(o, prev model.Overlay, had, left bool, changes []model.Change)) {
	storedBy := map[string]model.Overlay{}
	for _, o := range stored {
		storedBy[o.ItemID()] = o
	}
	seen := map[string]bool{}
	for _, o := range next {
		seen[o.ItemID()] = true
		prev, had := storedBy[o.ItemID()]
		visit(o, prev, had, false, model.ClassifyOverlayWith(prev, o, unusedOf(prev.ItemID(), prev.Target)))
	}
	for _, prev := range stored {
		if seen[prev.ItemID()] {
			continue
		}
		gone := prev.Clone()
		gone.Properties = nil
		visit(prev, prev, true, true, model.ClassifyOverlayWith(prev, gone, unusedOf(prev.ItemID(), prev.Target)))
	}
}

// note records the changes of an overlay, naming each property by its new name, or its old one when it is gone.
func (p *modelPlan) note(o, prev model.Overlay, changes []model.Change) {
	target := targetNameOf(p.base, o.Target)
	for _, c := range changes {
		name := c.Property.String()
		for _, pr := range append(append([]model.Property(nil), prev.Properties...), o.Properties...) {
			if pr.ID == c.Property {
				name = pr.Name
			}
		}
		p.changes = append(p.changes, planChange{Overlay: o.ItemID(), Target: target, Property: c.Property.String(), Name: name,
			Kind: c.Kind, Field: c.Field, Detail: c.Detail})
	}
}

// sameBody says whether two overlays are stored as the same bytes.
func sameBody(a, b model.Overlay) bool {
	x, errA := a.Body()
	y, errB := b.Body()
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// breaking returns the changes that apply refuses.
func (p *modelPlan) breaking() []planChange {
	var out []planChange
	for _, c := range p.changes {
		if c.Kind == model.ChangeBreaking {
			out = append(out, c)
		}
	}
	return out
}

// count returns how many properties are added and how many have a compatible change.
func (p *modelPlan) count() (added, modified int) {
	touched := map[string]bool{}
	for _, c := range p.changes {
		switch c.Kind {
		case model.ChangeAdded:
			added++
		case model.ChangeCompatible:
			touched[c.Overlay+"/"+c.Property] = true
		}
	}
	return added, len(touched)
}

// removed returns how many properties are removed because no mapping ever used them.
func (p *modelPlan) removed() int {
	n := 0
	for _, c := range p.changes {
		if c.Kind == model.ChangeRemoved {
			n++
		}
	}
	return n
}

// nextNumber is the number the next new property gets: the counter of the ledger, and never below the number after
// the highest one the stored model already uses, in case the ledger lags behind.
func (st *modelState) nextNumber() (int, error) {
	next := int64(model.OrgNumberBase)
	if st.svc != nil {
		var err error
		if next, err = st.svc.NextNumber(context.Background(), attrCounter, model.OrgNumberBase); err != nil {
			return 0, err
		}
	}
	if reg, errs := st.registry(); len(errs) == 0 && reg.NextOrgAttrNo() > int(next) {
		next = int64(reg.NextOrgAttrNo())
	}
	held, err := st.openAttrNos(context.Background())
	if err != nil {
		return 0, err
	}
	if held >= int(next) {
		next = int64(held) + 1
	}
	return int(next), nil
}

// openProperties are the properties that the open branches add or change in each overlay (by the id of the overlay item), in the order of their numbers.
func (st *modelState) openProperties(ctx context.Context) (map[string][]model.Property, error) {
	out := map[string][]model.Property{}
	if st.svc == nil {
		return out, nil
	}
	open, err := st.svc.Branches(ctx, definitions.BranchOpen)
	if err != nil {
		return nil, err
	}
	for _, b := range open {
		for _, e := range b.Entries {
			if e.Kind != model.OverlayKind || e.Op == definitions.OpRemove {
				continue
			}
			if o, err := model.ParseOverlay(e.Body); err == nil { // an entry that cannot be read holds no number; the check of the merge says what is wrong with it
				out[e.ItemID] = append(out[e.ItemID], o.Properties...)
			}
		}
	}
	for id := range out {
		slices.SortStableFunc(out[id], func(a, b model.Property) int { return a.AttrNo - b.AttrNo })
	}
	return out, nil
}

// reuseOpenNumbers gives a property that is new (no stored overlay of the target has it) the number that an open proposal already gave a property of the same name in the
// same overlay, so that the same change sent again is the same change, and a repeat of a command uses no further number (ADR-0252). The numbers are in the document that is
// approved, so they are given when the proposal is made and not at the merge; a property that no open proposal holds gets a new one above theirs, as before.
func reuseOpenNumbers(wanted []model.Overlay, storedBy map[string]model.Overlay, held map[string][]model.Property) []model.Overlay {
	out := make([]model.Overlay, len(wanted))
	for i, o := range wanted {
		o = o.Clone()
		old := storedBy[o.ItemID()]
		for j := range o.Properties {
			p := &o.Properties[j]
			if p.AttrNo != 0 {
				continue
			}
			if _, stored := findStoredName(old, p.Name); stored || slices.ContainsFunc(old.Properties, func(s model.Property) bool { return !p.ID.IsZero() && s.ID == p.ID }) {
				continue
			}
			for _, h := range held[o.ItemID()] {
				if (h.Name == p.Name || (!p.ID.IsZero() && h.ID == p.ID)) && h.AttrNo >= model.OrgNumberBase {
					p.AttrNo = h.AttrNo
					break
				}
			}
		}
		out[i] = o
	}
	return out
}

// findStoredName says whether the stored overlay has a property of the name (or with it as an alias).
func findStoredName(old model.Overlay, name string) (model.Property, bool) {
	for _, s := range old.Properties {
		if s.Name == name || slices.Contains(s.Aliases, name) {
			return s, true
		}
	}
	return model.Property{}, false
}

// openAttrNos is the highest number of an organization property that an open branch holds in the overlays it adds or changes, or 0 when none holds one (ADR-0232,
// which ADR-0222 left). The ledger raises its counter only when a proposal is merged, so two open proposals would both be given the next number of the head; a new
// number is given above the ones the open proposals hold. The check at the merge stays: it is the last defence, and a number a proposal that is closed or edited
// held is only left unused.
func (st *modelState) openAttrNos(ctx context.Context) (int, error) {
	if st.svc == nil {
		return 0, nil
	}
	open, err := st.svc.Branches(ctx, definitions.BranchOpen)
	if err != nil {
		return 0, err
	}
	highest := 0
	for _, b := range open {
		for _, e := range b.Entries {
			if e.Kind != model.OverlayKind || e.Op == definitions.OpRemove {
				continue
			}
			o, err := model.ParseOverlay(e.Body)
			if err != nil {
				continue // an entry that cannot be read holds no number; the check of the merge says what is wrong with it
			}
			for _, p := range o.Properties {
				if p.AttrNo >= model.OrgNumberBase && p.AttrNo > highest {
					highest = p.AttrNo
				}
			}
		}
	}
	return highest, nil
}

// targetNameOf is the name of the type or trait an overlay adds to, or its id when the model has no such target.
func targetNameOf(base model.Definitions, t model.OverlayTarget) string {
	switch t.Kind {
	case model.TargetObjectType:
		for _, ot := range base.ObjectTypes {
			if ot.ID.String() == t.ID {
				return ot.Name
			}
		}
	case model.TargetTrait:
		for _, tr := range base.Traits {
			if tr.ID.String() == t.ID {
				return tr.Name
			}
		}
	}
	return t.ID
}
