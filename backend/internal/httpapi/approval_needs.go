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
			entry["capability"], entry["any_of_roles"] = string(access.AbilityApprove), approverRoleNames()
		} else {
			entry["capability"], entry["any_of_roles"] = nil, nonNilStrings(r.AnyOfRoles)
		}
		required = append(required, entry)
		if n := r.Missing(); n > 0 && !complete {
			missing = append(missing, map[string]any{"requirement": r.ID, "count": n, "message": missingMessage(r, n)})
		}
	}
	return map[string]any{"complete": complete, "required": required, "missing": missing}
}

// missingMessage says what a person does about a requirement that is not met.
func missingMessage(r definitions.Requirement, n int) string {
	if r.ID == definitions.RequirementPeople {
		return strconv.Itoa(n) + " more approval(s) by a person who may approve (the role approver, or model_steward for the organization standard), other than the author and the people who approved"
	}
	roles := strings.Join(r.AnyOfRoles, " or ")
	return "one of the approvals has to be given by a person who holds the role " + roles + " as well as the role that approves; the role " + roles +
		" alone does not approve, so an " + roles + " who is not an approver is granted the role approver first (POST /v1/grants)"
}
