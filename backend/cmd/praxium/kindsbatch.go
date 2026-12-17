package main

import (
	"context"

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
	plans := make([]httpapi.DefinitionPlan, len(items))
	var wanted []model.Overlay
	replaced := map[string]bool{}
	wrong := false
	for i, it := range items {
		plans[i].Name = it.Target
		if it.Remove {
			plans[i].Title = "remove the overlay of " + it.Target
			replaced[it.Target] = true
			continue
		}
		entry, problems, err := overlayOf(st, it.Target, it.Body)
		if err != nil {
			return nil, err
		}
		if len(problems) > 0 {
			plans[i].Problems, wrong = problems, true
			continue
		}
		plans[i].Name, plans[i].Title = entry.Target.ID, "overlay of "+entry.Target.ID
		replaced[entry.Target.ID] = true
		wanted = append(wanted, entry)
	}
	if wrong {
		return plans, nil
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
	for _, ch := range changes {
		for i := range plans {
			if ch.ItemID == "ov."+plans[i].Name {
				plans[i].Changes = append(plans[i].Changes, ch)
			}
		}
	}
	return plans, nil
}
