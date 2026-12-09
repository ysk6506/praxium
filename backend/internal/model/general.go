package model

import "github.com/ysk6506/praxium/backend/internal/kernel"

// The general rules of the bindings (ADR-0059 decision 3, REQ-422). A binding of the model is a "known combination".
// A link no known combination allows may still pass by one of three general rules, which are code and not model data:
// the model, its hash and the numbers stay as they are.
//
//  1. Anything can be a member of a group (member_of to a RedundancyGroup or one of its subtypes).
//  2. A group can be a member of a group; a cycle is forbidden (the check is made where the graph is at hand).
//  3. Where a link of the meanings runs_on, requires, supplied_by, realized_by or managed_by may go to a member of a
//     group, it may go to the group.
//
// The rules are used only when no known combination fits, so a link a binding allows is never judged by them.

// GeneralRule names the general rule a link passed by.
type GeneralRule string

// The general rules.
const (
	// RuleMemberOfAny is rule 1: anything is a member of a group.
	RuleMemberOfAny GeneralRule = "member_of_any"
	// RuleGroupInGroup is rule 2: a group is a member of a group. A link of it must not close a cycle.
	RuleGroupInGroup GeneralRule = "group_in_group"
	// RuleDependsOnGroup is rule 3: a dependency on a group where a dependency on a member is known.
	RuleDependsOnGroup GeneralRule = "depends_on_group"
)

// redundancyGroupID is the group type the general rules are about.
const redundancyGroupID = "ot.redundancy_group"

// groupType is the id of the group type, or false when the model has none.
func (r *Registry) groupType() (ObjectTypeID, bool) {
	id, err := kernel.ParseID[ObjectTypeKind](redundancyGroupID)
	if err != nil || r.info[id] == nil {
		return ObjectTypeID{}, false
	}
	return id, true
}

// IsGroupType reports whether a type is a group the general rules speak of: a RedundancyGroup or a subtype of it.
func (r *Registry) IsGroupType(id ObjectTypeID) bool {
	g, ok := r.groupType()
	return ok && r.IsSubtypeOf(id, g)
}

// GeneralRuleFor says which general rule lets a link of the link type run from an object of type from to one of type to.
// It does not ask the known combinations: GeneralBindingFor does.
func (r *Registry) GeneralRuleFor(from, to ObjectTypeID, lt LinkTypeID) (GeneralRule, bool) {
	i, ok := r.links[lt]
	if !ok || r.info[from] == nil || !r.IsGroupType(to) {
		return "", false
	}
	switch r.defs.LinkTypes[i].Meaning {
	case MeaningMemberOf:
		if r.IsGroupType(from) {
			return RuleGroupInGroup, true
		}
		return RuleMemberOfAny, true
	case MeaningRunsOn, MeaningRequires, MeaningSuppliedBy, MeaningRealizedBy, MeaningManagedBy:
		if r.dependsOnAMemberOf(from, to, lt) {
			return RuleDependsOnGroup, true
		}
	}
	return "", false
}

// dependsOnAMemberOf tells whether a link of the link type may go from an object of type from to a type that a
// known combination lets be a member of the group type: then it may go to the group too.
func (r *Registry) dependsOnAMemberOf(from, group ObjectTypeID, lt LinkTypeID) bool {
	for _, l := range r.defs.LinkTypes {
		if l.Meaning != MeaningMemberOf {
			continue
		}
		for _, b := range l.Bindings {
			if !r.matches(b.To, group) {
				continue
			}
			for _, m := range r.endTypes(b.From) {
				if _, known := r.BindingFor(from, m, lt); known {
					return true
				}
			}
		}
	}
	return false
}

// endTypes lists the types a binding end names: the type, or the types that carry the trait. An end that is any
// object names none, since "any member" says nothing a dependency can be matched against.
func (r *Registry) endTypes(e Endpoint) []ObjectTypeID {
	switch e.Kind {
	case EndpointType:
		if ref, err := kernel.ParseID[ObjectTypeKind](e.Ref); err == nil && r.info[ref] != nil {
			return []ObjectTypeID{ref}
		}
	case EndpointTrait:
		if ref, err := kernel.ParseID[TraitKind](e.Ref); err == nil {
			var out []ObjectTypeID
			for _, t := range r.TypesWithTrait(ref) {
				out = append(out, t.ID)
			}
			return out
		}
	}
	return nil
}

// GeneralBindingFor is the binding a link gets from a general rule: many to many, no narrowing of the parameters, so
// the parameters take the defaults of the meaning. It is false when no general rule fits. The binding has no id: it is
// not in the model.
func (r *Registry) GeneralBindingFor(from, to ObjectTypeID, lt LinkTypeID) (Binding, GeneralRule, bool) {
	rule, ok := r.GeneralRuleFor(from, to, lt)
	if !ok {
		return Binding{}, "", false
	}
	return Binding{
		From:        Endpoint{Kind: EndpointType, Ref: from.String()},
		To:          Endpoint{Kind: EndpointType, Ref: to.String()},
		Cardinality: CardManyToMany,
	}, rule, true
}

// BindingOrGeneral is the binding of a link: the known combination BindingFor picks, and when none fits, the one a
// general rule gives. The rule is empty for a known combination. It is false when neither allows the link.
func (r *Registry) BindingOrGeneral(from, to ObjectTypeID, lt LinkTypeID) (Binding, GeneralRule, bool) {
	if b, ok := r.BindingFor(from, to, lt); ok {
		return b, "", true
	}
	return r.GeneralBindingFor(from, to, lt)
}
