package model

import (
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// The adjustment of a restore (ADR-0142 decision 19). Restoring a definition set D-N brings its sources and mappings
// back exactly, but the organisation properties go through this function, one overlay item at a time, because a
// property that was used keeps its values in the KGs and its number in the history: it cannot simply go away again.

// The words of a RestoreNote.
const (
	// RestoreRemoved is a property the set did not have and no mapping ever used: it is deleted (decision 6).
	RestoreRemoved = "removed"
	// RestoreDeprecated is a property the set did not have and a mapping used: it stays, marked deprecated.
	RestoreDeprecated = "deprecated"
	// RestoreKept is a property whose way back to the set is a breaking change: the head's stays.
	RestoreKept = "kept"
	// RestoreRevived is a property the set had and the head deleted: it comes back with its old id and number.
	RestoreRevived = "revived"
	// RestoreNotRevived is a property the set had and the head deleted whose name the head now gives another property.
	RestoreNotRevived = "not_revived"
)

// RestoreNote says what the adjustment did with one property and why, for what a revert shows.
type RestoreNote struct {
	Property PropertyID
	Name     string
	What     string
	Detail   string
}

// RestoreOverlay adjusts the overlay of one item in a restore: want is what the restored set D-N holds and head what
// the head holds (nil for none). used says whether a property was ever used (UsedInMappings). It returns the overlay
// the new set holds, whether it holds one (false: the item leaves the set) and a note for every property that does
// not simply go back to D-N.
//
//   - A property of both: D-N's when going back is an addition or a compatible change (ClassifyOverlay from the head to
//     D-N), else the head's (RestoreKept, with the breaking changes going back would be).
//   - A property only the head has: deleted when it was never used (RestoreRemoved), else kept and marked deprecated
//     (RestoreDeprecated); its values stay in the history and the next ingestion leaves them out of the current rows.
//   - A property only D-N has, which the head deleted (it was never used): back with its id and number
//     (RestoreRevived), unless a property of the result has its name or one of its aliases (RestoreNotRevived).
//
// The result is a pure function of the arguments; the properties are in the order of their ids. Restoring the
// restore again (the set before it) gives every property back as it was, so the two sets have the same content.
func RestoreOverlay(want, head *Overlay, used func(Property) bool) (Overlay, bool, []RestoreNote) {
	if want == nil && head == nil {
		return Overlay{}, false, nil
	}
	var out Overlay
	var wantBy, headBy map[string]Property
	if want != nil {
		out, wantBy = want.Clone(), byPropertyID(want.Properties)
	} else {
		out = head.Clone()
	}
	if head != nil {
		headBy = byPropertyID(head.Properties)
	}
	out.Properties = nil
	var notes []RestoreNote
	for _, id := range slices.Sorted(maps.Keys(headBy)) {
		p, keep, note := restoreHeadProperty(headBy[id], wantBy, used)
		if keep {
			out.Properties = append(out.Properties, p)
		}
		if note != nil {
			notes = append(notes, *note)
		}
	}
	notes = append(notes, reviveDeleted(&out, wantBy, headBy)...)
	sort.SliceStable(out.Properties, func(i, j int) bool { return out.Properties[i].ID.String() < out.Properties[j].ID.String() })
	holds := len(out.Properties) > 0 || (want != nil && len(want.Properties) == 0)
	return out, holds, notes
}

// reviveDeleted brings back into out the properties only the set has (the head deleted them), each unless a property of
// out already has its name or one of its aliases.
func reviveDeleted(out *Overlay, wantBy, headBy map[string]Property) []RestoreNote {
	var notes []RestoreNote
	for _, id := range slices.Sorted(maps.Keys(wantBy)) {
		if _, had := headBy[id]; had {
			continue
		}
		w := wantBy[id]
		if other, clash := nameTaken(w, out.Properties); clash {
			notes = append(notes, RestoreNote{w.ID, w.Name, RestoreNotRevived, "the head gives the name to " + other.Name + " (" + other.ID.String() + "), which stays"})
			continue
		}
		out.Properties = append(out.Properties, w.clone())
		notes = append(notes, RestoreNote{w.ID, w.Name, RestoreRevived, "comes back with its id and number " + strconv.Itoa(w.AttrNo)})
	}
	return notes
}

// restoreHeadProperty decides one property the head has.
func restoreHeadProperty(h Property, wantBy map[string]Property, used func(Property) bool) (Property, bool, *RestoreNote) {
	if w, ok := wantBy[h.ID.String()]; ok {
		back := ClassifyOverlay(NewOverlay(TargetObjectType, "", []Property{h}), NewOverlay(TargetObjectType, "", []Property{w}))
		if !HasBreaking(back) {
			return w.clone(), true, nil
		}
		var why []string
		for _, c := range back {
			if c.Kind == ChangeBreaking {
				why = append(why, strings.TrimSuffix(c.Detail, ": "+breakingAdvice))
			}
		}
		return h.clone(), true, &RestoreNote{h.ID, h.Name, RestoreKept, "going back would be a breaking change (" + strings.Join(why, "; ") + ")"}
	}
	if used == nil || used(h) {
		p := h.clone()
		if statusOf(p.Status) == StatusDeprecated {
			return p, true, nil
		}
		p.Status = StatusDeprecated
		return p, true, &RestoreNote{h.ID, h.Name, RestoreDeprecated, "the set did not have it and a mapping has used it, so it stays, deprecated; its values stay in the history"}
	}
	return Property{}, false, &RestoreNote{h.ID, h.Name, RestoreRemoved, "the set did not have it and no mapping has ever used it"}
}

// nameTaken finds a property of the list that has the name or an alias of p as its name or an alias.
func nameTaken(p Property, list []Property) (Property, bool) {
	names := append([]string{p.Name}, p.Aliases...)
	for _, other := range list {
		for _, n := range append([]string{other.Name}, other.Aliases...) {
			if slices.Contains(names, n) {
				return other, true
			}
		}
	}
	return Property{}, false
}
