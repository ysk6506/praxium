package main

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/model"
)

var _ httpapi.OverlayBatchPlanner = kindsDesk{}

// PlanOverlays implements httpapi.OverlayBatchPlanner: the overlays of the head with each target of the batch put in place of the stored one (or left out for a
// removal) are planned once, so that the new properties of all the changes are numbered one after the other and the set they make together is checked as one.
// A document that is wrong gives its problems at its own item; the problems of the set are on the first item.
func (k kindsDesk) PlanOverlays(_ context.Context, items []httpapi.OverlayPlanItem) ([]httpapi.DefinitionPlan, error) {
	st, err := checkState(k.dir, k.d)
	if err != nil {
		return nil, err
	}
	plans, wanted, wrong, err := batchDocuments(st, items)
	if err != nil {
		return nil, err
	}
	if wrong {
		return plans, nil
	}
	replaced := map[string]bool{}
	for _, p := range plans {
		replaced[p.Name] = true
	}
	for _, o := range st.stored {
		if !replaced[o.Target.ID] {
			wanted = append(wanted, o)
		}
	}
	p, err := planOverlays(st, wanted)
	if err != nil {
		return nil, err
	}
	if len(items) > 0 {
		if plans[0].Problems = planProblems(p); len(plans[0].Problems) > 0 {
			return plans, nil
		}
	}
	changes, err := overlayChanges(st, p)
	if err != nil {
		return nil, err
	}
	return splitChanges(plans, changes), nil
}

// splitChanges gives each plan the changes of its own overlay.
func splitChanges(plans []httpapi.DefinitionPlan, changes []definitions.Change) []httpapi.DefinitionPlan {
	for _, ch := range changes {
		for i := range plans {
			if ch.ItemID == "ov."+plans[i].Name {
				plans[i].Changes = append(plans[i].Changes, ch)
			}
		}
	}
	return plans
}

// batchDocuments reads the documents of the puts of a batch: one plan for each item, with its name and title or the problems of its document, and the overlays of the puts.
// wrong says a document is wrong, which stops the planning of the set.
func batchDocuments(st *modelState, items []httpapi.OverlayPlanItem) (plans []httpapi.DefinitionPlan, wanted []model.Overlay, wrong bool, err error) {
	plans = make([]httpapi.DefinitionPlan, len(items))
	for i, it := range items {
		plans[i].Name = it.Target
		if it.Remove {
			plans[i].Title = "remove the overlay of " + it.Target
			continue
		}
		entry, problems, err := overlayOf(st, it.Target, it.Body)
		if err != nil {
			return nil, nil, false, err
		}
		if len(problems) > 0 {
			plans[i].Problems, wrong = problems, true
			continue
		}
		plans[i].Name, plans[i].Title = entry.Target.ID, "overlay of "+entry.Target.ID
		wanted = append(wanted, entry)
	}
	return plans, wanted, wrong, nil
}
