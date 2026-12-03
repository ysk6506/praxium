package model

import (
	"slices"
	"sort"
)

// Whether an organisation property was ever used (ADR-0142 decision 6). A value comes into a KG only through a compiled
// mapping, so a property that no mapping of any merged definition set has named has no value in any KG, and it can be
// deleted instead of deprecated. The judgement reads the history of the definition store only, never a KG: the
// caller reads every revision of every mapping item with the parser of ingestion and gives what they name here. This
// unit does not read mappings, so the judgement stays a pure function of what it is given.

// MappingUse is one place a mapping names a property of an object type: the object type as the feed (or the parent
// of a context component) writes it, a name or an alias, and the name it writes for the attribute or the component.
type MappingUse struct {
	ObjectType string
	Name       string
}

// MappingUses is what the mappings of a definition store name: Uses from every revision that was read, and
// Unreadable the revisions that could not be read. An unreadable revision might name anything, so any of them makes
// every property used: when in doubt, a property was used.
type MappingUses struct {
	Uses       []MappingUse
	Unreadable []string
}

// UsedInMappings reports whether the property of the target, which has had the names (every name and alias of every
// revision, NamesInHistory), was ever named by the mappings. A use counts when its name is one of the names and its
// type is the target, a type below it or, for a trait, a type that has the trait. A type the registry does not know
// (a name of another build) counts as any type, and so does a target the registry does not know. reg is the model
// the targets belong to; the standard registry does, since overlays add no types.
func UsedInMappings(reg *Registry, target OverlayTarget, names []string, uses MappingUses) bool {
	if len(uses.Unreadable) > 0 {
		return true
	}
	for _, u := range uses.Uses {
		if slices.Contains(names, u.Name) && useOnTarget(reg, target, u.ObjectType) {
			return true
		}
	}
	return false
}

// useOnTarget says whether a feed of the type could have filled a property of the target.
func useOnTarget(reg *Registry, target OverlayTarget, typeName string) bool {
	t, ok := reg.ObjectTypeByName(typeName)
	if !ok {
		return true
	}
	switch target.Kind {
	case TargetObjectType:
		if t.ID.String() == target.ID {
			return true
		}
		for _, a := range reg.Ancestors(t.ID) {
			if a.String() == target.ID {
				return true
			}
		}
		return !knownType(reg, target.ID)
	case TargetTrait:
		for _, tr := range reg.Traits() {
			if tr.ID.String() == target.ID {
				return reg.HasTrait(t.ID, tr.ID)
			}
		}
	}
	return true
}

func knownType(reg *Registry, id string) bool {
	for _, t := range reg.ObjectTypes() {
		if t.ID.String() == id {
			return true
		}
	}
	return false
}

// NamesInHistory gives every name and alias the property of the id has had in the overlays, which are the revisions
// of its overlay item, sorted and once each.
func NamesInHistory(history []Overlay, id PropertyID) []string {
	seen := map[string]bool{}
	for _, o := range history {
		for _, p := range o.Properties {
			if p.ID != id {
				continue
			}
			seen[p.Name] = true
			for _, a := range p.Aliases {
				seen[a] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
