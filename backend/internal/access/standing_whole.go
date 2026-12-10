package access

import "slices"

// CoversWhole says whether one of the roles that the subject holds covers every member (every source, type, layer and mapping): a role with no grant record
// does, and so does a role with an active grant that names no member. A subject whose grants name members only reads what they name, so what is told of
// the definitions as a whole (the events of the proposals and of the sets, ADR-0224) is not for it.
func (st Standing) CoversWhole(roles []Role) bool {
	for _, r := range roles {
		if !slices.Contains(st.roles, r) {
			continue
		}
		if !st.under(r) {
			return true
		}
		for _, g := range st.active(r) {
			if len(g.Scope.Members) == 0 {
				return true
			}
		}
	}
	return false
}
