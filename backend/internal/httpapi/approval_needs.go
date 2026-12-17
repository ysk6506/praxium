package httpapi

import (
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// What a proposal still lacks of its approvals, said as the contract says it (ADR-0252): the requirements of its risk grade, each with the approvals that satisfy it so
// far, and what is missing with a sentence that tells a person what to do. The rule is in definitions (ApprovalNeed); this says it.

// The rule of who approves, in one place (ADR-0252). What a proposal asks of its approvers is a table of roles: any one of the roles that hold the ability to approve
// gives an approval, and for a proposal that changes the organization standard only the roles that hold the ability to approve it do. The enforcement (the gate of the
// route, the policy the approval is judged by) and what a reader is told (approval_requirements, the refusals) take their roles from the two functions below, and a test
// puts every kind of proposal, every grade and every set of roles to the approval and to the view and compares what they say.

// approverRoleNames are the roles whose approval counts for a proposal: the ability to approve is the approver's, and the model steward approves the organization standard.
func approverRoleNames() []string {
	out := rolesOf(access.AbilityApprove)
	for _, r := range access.RolesFor(access.AbilityApproveOrgTypes) {
		if !slices.Contains(out, string(r)) {
			out = append(out, string(r))
		}
	}
	return out
}

// approverRolesFor are the roles of which a person holds one to give an approval to a proposal that has this need: the roles that approve, or, when an item of the proposal is of
// the organization standard, the roles that approve it. The same roles are the ones the policy of the approval lets through (approverHolds).
func approverRolesFor(need definitions.ApprovalNeed) []string {
	if need.OrgStandard {
		return rolesOf(access.AbilityApproveOrgTypes)
	}
	return approverRoleNames()
}

// approvalAbility is the ability that the people of a need hold.
func approvalAbility(need definitions.ApprovalNeed) access.Ability {
	if need.OrgStandard {
		return access.AbilityApproveOrgTypes
	}
	return access.AbilityApprove
}

// holdsOrgStandard says whether the subject holds a role that approves the organization standard: the one the policy of the approval says it by.
func (c *call) holdsOrgStandard() bool {
	for _, r := range access.RolesFor(access.AbilityApproveOrgTypes) {
		if c.subject.Holds(r) {
			return true
		}
	}
	return false
}

// approvalRequirementsView is the requirements of the need of a proposal and what is missing. An approval that the server let an author give to their own proposal
// (solo_approval) makes one approval enough, as it does at the merge.
func approvalRequirementsView(need definitions.ApprovalNeed, p definitions.Proposal) map[string]any {
	soloUsed := slices.ContainsFunc(p.Approvals, func(a definitions.Approval) bool { return a.Solo })
	reqs, complete := need.Requirements(p.Approvals, p.ContentHash, soloUsed)
	required, missing := []map[string]any{}, []map[string]any{}
	for _, r := range reqs {
		by := make([]map[string]any, len(r.SatisfiedBy))
		for i, a := range r.SatisfiedBy {
			by[i] = map[string]any{"by": actorView(a.By), "roles": nonNilStrings(a.Roles)}
		}
		entry := map[string]any{"id": r.ID, "count": r.Count, "satisfied": r.Missing() == 0, "satisfied_by": by}
		if r.ID == definitions.RequirementPeople {
			entry["capability"], entry["any_of_roles"] = string(approvalAbility(need)), approverRolesFor(need)
			entry["role_sets"] = roleSets(nil, approverRolesFor(need))
		} else {
			entry["capability"], entry["any_of_roles"] = nil, nonNilStrings(r.AnyOfRoles)
			entry["role_sets"] = roleSets(r.AnyOfRoles, approverRolesFor(need))
		}
		required = append(required, entry)
		if n := r.Missing(); n > 0 && !complete {
			missing = append(missing, map[string]any{"requirement": r.ID, "count": n, "message": missingMessage(need, r, n)})
		}
	}
	return map[string]any{"complete": complete, "required": required, "missing": missing}
}

// roleSets are the combinations of roles one person holds to meet a requirement: each of the roles that approve alone for the people, and for a role of the need
// that role together with one of the roles that approve (an approval is given by someone who approves, and carries the roles that person holds).
func roleSets(extra, approving []string) [][]string {
	out := [][]string{}
	for _, a := range approving {
		if len(extra) == 0 {
			out = append(out, []string{a})
			continue
		}
		for _, x := range extra {
			if x == a {
				out = append(out, []string{a})
				continue
			}
			out = append(out, []string{x, a})
		}
	}
	return out
}

// missingMessage says what a person does about a requirement that is not met.
func missingMessage(need definitions.ApprovalNeed, r definitions.Requirement, n int) string {
	approving := strings.Join(approverRolesFor(need), " or ")
	if r.ID == definitions.RequirementPeople {
		msg := strconv.Itoa(n) + " more approval(s) by a person who holds the role " + approving + ", other than the author and the people who approved"
		if need.OrgStandard {
			msg += " (the organization standard is approved by the model steward alone: the role approver does not approve it)"
		}
		return msg
	}
	roles := strings.Join(r.AnyOfRoles, " or ")
	return "at least one of the approvals, whichever of them it is (one given after the others counts, a further one included), has to be by a person who holds the role " + roles +
		" together with the role " + approving + "; the role " + roles + " alone does not approve, so a holder of " + roles + " who does not hold the role " + approving +
		" is granted it first (POST /v1/grants)"
}
