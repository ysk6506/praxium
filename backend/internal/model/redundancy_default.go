package model

import "github.com/ysk6506/praxium/backend/internal/kernel"

// The default min_alive of a group the source gave no threshold for (ADR-0059 decision 8, REQ-432). The product gives it
// by the kind of the group, with the evidence grade "assumed", and a reader that uses it must say so: a response that asks
// for facts only does not use it, and the screen shows the value as an assumption. The kinds with no default here stay
// unknown, because a threshold that depends on the configuration (the level of a RAID group, the spare count of a power
// group) is not something to guess.
//
//   - a pair (HaPair): 1, one member is enough;
//   - a bundle (Lag, EcmpGroup): 1, the bundle carries traffic while one member is up;
//   - a quorum group (QuorumGroup): the majority of its members, members/2 + 1.
const (
	groupHaPair  = "ot.ha_pair"
	groupQuorum  = "ot.quorum_group"
	groupLag     = "ot.lag"
	groupEcmp    = "ot.ecmp_group"
	noDefaultMin = 0
)

// AssumedRule is how the default min_alive of a kind of group is worked out: a fixed number, or the majority of the members.
type AssumedRule struct {
	// Majority says the default is members/2 + 1; Fixed is the default when it is not.
	Majority bool
	Fixed    int
}

// For is the default for a group with the given number of members, and false when there is none (a majority of no members).
func (a AssumedRule) For(members int) (int, bool) {
	if !a.Majority {
		return a.Fixed, true
	}
	if members < 1 {
		return noDefaultMin, false
	}
	return members/2 + 1, true
}

// AssumedRuleOf is the rule that gives the default min_alive of a group of type group, and false when the product has no default for that
// kind of group. The query schema makes its evaluation of the groups from it (ADR-0199 decision 5), so the same table answers in Go and in SQL.
func (r *Registry) AssumedRuleOf(group ObjectTypeID) (AssumedRule, bool) {
	is := func(id string) bool {
		t, err := kernel.ParseID[ObjectTypeKind](id)
		return err == nil && r.info[t] != nil && r.IsSubtypeOf(group, t)
	}
	switch {
	case is(groupQuorum):
		return AssumedRule{Majority: true}, true
	case is(groupHaPair), is(groupLag), is(groupEcmp):
		return AssumedRule{Fixed: 1}, true
	}
	return AssumedRule{}, false
}

// AssumedMinAlive is the default min_alive of a group of type group with the given number of members, and false when
// the product has no default for that kind of group (or a quorum group has no member to count). The grade of the value
// is GradeAssumed, always: callers put it on what they show.
func (r *Registry) AssumedMinAlive(group ObjectTypeID, members int) (int, bool) {
	rule, ok := r.AssumedRuleOf(group)
	if !ok {
		return noDefaultMin, false
	}
	return rule.For(members)
}
