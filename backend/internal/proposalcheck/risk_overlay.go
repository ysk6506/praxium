package proposalcheck

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// propertyVerdict grades what happens to the properties an overlay had: one that is gone, less sensitive or newly a scope key is R3, one that is more sensitive
// or no longer a scope key is R2 (ADR-0208, ADR-0217). done is false when none of these happens.
func propertyVerdict(before, after model.Overlay) (v verdict, done bool) {
	now := map[model.PropertyID]model.Property{}
	for _, p := range after.Properties {
		now[p.ID] = p
	}
	raised, off := "", ""
	for _, p := range before.Properties {
		np, ok := now[p.ID]
		if v, done := propertyChange(p, np, ok); done {
			return v, true
		}
		if raised == "" && sensitivityRank(np.EffectiveSensitivity()) > sensitivityRank(p.EffectiveSensitivity()) {
			raised = fmt.Sprintf("the sensitivity of the property %s is raised from %s to %s", p.Name, p.EffectiveSensitivity(), np.EffectiveSensitivity())
		}
		if off == "" && p.ScopeKey && !np.ScopeKey {
			off = p.Name
		}
	}
	if name := newScopeKey(before, after); name != "" {
		return scopeKeyOn(name), true
	}
	return tighterVerdict(raised, off)
}

// newScopeKey is the name of a property that is new and a scope key from the start, which is as much a switch on as one that was switched on; "" when none is.
func newScopeKey(before, after model.Overlay) string {
	had := map[model.PropertyID]bool{}
	for _, p := range before.Properties {
		had[p.ID] = true
	}
	for _, p := range after.Properties {
		if !had[p.ID] && p.ScopeKey {
			return p.Name
		}
	}
	return ""
}

// propertyChange is the verdict of one property that was there before: R3 when it is gone, less sensitive or newly a scope key.
func propertyChange(p, np model.Property, ok bool) (verdict, bool) {
	switch {
	case !ok:
		return verdict{R3, CodePropertyGone, fmt.Sprintf("the property %s is removed", p.Name), true, true}, true
	case sensitivityRank(np.EffectiveSensitivity()) < sensitivityRank(p.EffectiveSensitivity()):
		return verdict{R3, CodeSensitivityDown, fmt.Sprintf("the sensitivity of the property %s is lowered from %s to %s", p.Name, p.EffectiveSensitivity(), np.EffectiveSensitivity()), true, true}, true
	case np.ScopeKey && !p.ScopeKey:
		return scopeKeyOn(p.Name), true
	}
	return verdict{}, false
}

// tighterVerdict is the R2 of what closes something: a raised sensitivity (raised says how) or a property that is no scope key any more (off names it).
func tighterVerdict(raised, off string) (verdict, bool) {
	if raised != "" {
		// R2 and not R1 (ADR-0208): what a caller below the new grade sees of the property is taken away (and a saved query that read it at the lower grade is
		// prepared again at a higher one), and a copy of the KG that is kept outside it keeps the values it took in while the property was less sensitive (the
		// server makes such a copy again at once, ADR-0217). A person looks at it, and the first run of what it reaches waits for its review.
		return verdict{R2, CodeSensitivityUp, raised + "; callers below the new grade stop seeing it, and the copies outside the KG are made again", false, true}, true
	}
	if off != "" {
		// R2 (ADR-0217): a grant that names the property as an object condition covers the type no more, so its holders lose every object of it, and one whose
		// only condition it was is refused outright by the scoped reads. That closes what was open (as a raised sensitivity does), so it is not R3, but it is an
		// outage for those holders that nothing else announces: a person looks at it.
		return verdict{R2, CodeScopeKeyOff, fmt.Sprintf("the property %s is no longer a scope key; grants with an object condition on it stop covering the type, and their holders lose its objects", off), false, true}, true
	}
	return verdict{}, false
}

// scopeKeyOn is the verdict of a property that becomes a scope key (or is one from the start). R3 and a floor (ADR-0217): a grant may name a property as an object
// condition before it is a scope key (it covers nothing then), so switching it on makes every grant that names it start to cover rows, which its holders read
// from then on and nobody was told of. That opens what was closed, as lowering a sensitivity does.
func scopeKeyOn(name string) verdict {
	return verdict{R3, CodeScopeKeyOn, fmt.Sprintf("the property %s becomes a scope key; grants with an object condition on it start to cover the objects whose value fits, so who reads what changes", name), true, true}
}

// firstScopeKey is the name of the first property of an overlay that is a scope key, or "".
func firstScopeKey(o model.Overlay) string {
	for _, p := range o.Properties {
		if p.ScopeKey {
			return p.Name
		}
	}
	return ""
}

// scopeKeysTouched are the names of the properties whose use as an object condition changes with an entry of organization properties: a scope key that is
// switched on or off, added or removed with its type's properties, or renamed (both names, since a grant that names the old one stops covering and one that names
// the new one starts to). Sorted, each once. A property that is no scope key before and after is not one of them: no grant covers anything by it.
func scopeKeysTouched(e definitions.BranchEntry, old *definitions.ResolvedItem) []string {
	before, after, ok := overlaysAround(e, old)
	if !ok {
		return nil
	}
	set := map[string]bool{}
	for _, name := range scopeKeyChanges(before, after) {
		set[name] = true
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// overlaysAround is the overlay an entry changes from and the one it changes to; the one that does not exist (an add has no before, a remove no after)
// is empty. It is false when a body that is there cannot be read.
func overlaysAround(e definitions.BranchEntry, old *definitions.ResolvedItem) (before, after model.Overlay, ok bool) {
	if old != nil && e.Op != definitions.OpAdd {
		o, err := model.ParseOverlay(old.Body)
		if err != nil {
			return before, after, false
		}
		before = o
	}
	if e.Op != definitions.OpRemove {
		a, err := model.ParseOverlay(e.Body)
		if err != nil {
			return before, after, false
		}
		after = a
	}
	return before, after, true
}

// scopeKeyChanges are the names (with repeats) of the properties whose use as a scope key differs between two overlays, matched by property id.
func scopeKeyChanges(before, after model.Overlay) []string {
	var names []string
	now := map[model.PropertyID]model.Property{}
	for _, p := range after.Properties {
		now[p.ID] = p
	}
	had := map[model.PropertyID]bool{}
	for _, p := range before.Properties {
		had[p.ID] = true
		np, found := now[p.ID]
		names = append(names, scopeKeyChange(p, np, found)...)
	}
	for _, p := range after.Properties {
		if !had[p.ID] && p.ScopeKey {
			names = append(names, p.Name)
		}
	}
	return names
}

// scopeKeyChange is the names of one property that was there before, with np its form after when found: switched off or removed, renamed, or switched on.
func scopeKeyChange(p, np model.Property, found bool) []string {
	switch {
	case p.ScopeKey && (!found || !np.ScopeKey):
		return []string{p.Name}
	case p.ScopeKey && np.Name != p.Name:
		return []string{p.Name, np.Name}
	case !p.ScopeKey && found && np.ScopeKey:
		return []string{np.Name}
	}
	return nil
}

// withScopeGrants adds to the verdict of an entry of organization properties the grants that name a scope key it changes (ADR-0232, which ADR-0217 left): the
// number of them goes into the reason, and when there is one the grade is R3 at least (it is a floor: who reads what changes whatever the KG says). A change of a
// scope key that no grant names keeps the grade it had.
func withScopeGrants(c verdict, e definitions.BranchEntry, old *definitions.ResolvedItem, count func([]string) int) verdict {
	names := scopeKeysTouched(e, old)
	if len(names) == 0 {
		return c
	}
	n := count(names)
	if n == 0 {
		return c
	}
	told := fmt.Sprintf("%d grant(s) that hold now name %s as an object condition, so who reads what changes", n, strings.Join(names, ", "))
	c.floor, c.effect = true, true
	if c.grade.Rank() < R3.Rank() {
		if c.code == CodeOverlayChange {
			// a rename of a scope key, which the grade of the kind alone does not see
			c.code, c.msg = CodeScopeKeyGrants, fmt.Sprintf("the scope key %s is changed", strings.Join(names, ", "))
		}
		c.grade = R3
	}
	c.msg += "; " + told
	return c
}
