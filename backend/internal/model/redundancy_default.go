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

// AssumedMinAlive is the default min_alive of a group of type group with the given number of members, and false when
// the product has no default for that kind of group (or a quorum group has no member to count). The grade of the value
// is GradeAssumed, always: callers put it on what they show.
func (r *Registry) AssumedMinAlive(group ObjectTypeID, members int) (int, bool) {
	is := func(id string) bool {
		t, err := kernel.ParseID[ObjectTypeKind](id)
		return err == nil && r.info[t] != nil && r.IsSubtypeOf(group, t)
	}
	switch {
	case is(groupQuorum):
		if members < 1 {
			return noDefaultMin, false
		}
		return members/2 + 1, true
	case is(groupHaPair), is(groupLag), is(groupEcmp):
		return 1, true
	}
	return noDefaultMin, false
}
