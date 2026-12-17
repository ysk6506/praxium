package definitions

import "slices"

// The ids of the two things a need holds (ADR-0252): the people who approve, and, when the need names roles, the role one of them approved with.
const (
	RequirementPeople = "approvals"
	RequirementRole   = "role"
)

// Requirement is one thing a need asks of the approvals, with the approvals of the content that satisfy it so far.
type Requirement struct {
	// ID is RequirementPeople or RequirementRole.
	ID string
	// Count is how many approvals it asks for: the people, or one with a role.
	Count int
	// AnyOfRoles are the roles of which one has to be on the approval (empty for the people).
	AnyOfRoles []string
	// SatisfiedBy are the distinct approvals of the content that count towards it, in the order they were given.
	SatisfiedBy []Approval
}

// Missing is how many approvals the requirement still lacks.
func (r Requirement) Missing() int { return max(r.Count-len(r.SatisfiedBy), 0) }

// Requirements tells, for the approvals of one content, what the need asks and how far each part is: the same rule as Met, taken apart so that a caller can say
// what is still missing. The two parts are not separate approvals: the approval with a role counts among the people. complete is Met.
func (n ApprovalNeed) Requirements(approvals []Approval, contentHash string, solo bool) (reqs []Requirement, complete bool) {
	count := max(n.Count, 1)
	if solo {
		count = 1
	}
	var seen []Actor
	var people, withRole []Approval
	for _, a := range approvals {
		if a.ContentHash != contentHash {
			continue
		}
		if slices.ContainsFunc(seen, func(o Actor) bool { return sameParty(o, a.By) }) {
			continue
		}
		seen = append(seen, a.By)
		people = append(people, a)
		if slices.ContainsFunc(a.Roles, func(r string) bool { return slices.Contains(n.Roles, r) }) {
			withRole = append(withRole, a)
		}
	}
	reqs = append(reqs, Requirement{ID: RequirementPeople, Count: count, SatisfiedBy: people})
	if len(n.Roles) > 0 {
		reqs = append(reqs, Requirement{ID: RequirementRole, Count: 1, AnyOfRoles: slices.Clone(n.Roles), SatisfiedBy: withRole})
	}
	return reqs, n.Met(approvals, contentHash, solo)
}
