package definitions

import "testing"

// [REQ-1841] The parts of a need are told one by one and agree with Met: the people who approved the content, the one who approved with a role, and what is missing.
func TestRequirementsTellWhatIsMissingAndAgreeWithMet(t *testing.T) {
	need := ApprovalNeed{Count: 2, Roles: []string{"admin"}}
	ann := Actor{ID: "ann"}
	bob := Actor{ID: "bob"}
	cy := Actor{ID: "cy"}
	given := []Approval{
		{By: ann, ContentHash: "h1", Roles: []string{"approver"}},
		{By: ann, ContentHash: "h1", Roles: []string{"approver"}},  // the same person once
		{By: bob, ContentHash: "old", Roles: []string{"approver"}}, // another content
		{By: bob, ContentHash: "h1", Roles: []string{"approver"}},
	}
	reqs, complete := need.Requirements(given, "h1", false)
	if complete || len(reqs) != 2 || reqs[0].ID != RequirementPeople || len(reqs[0].SatisfiedBy) != 2 || reqs[0].Missing() != 0 ||
		reqs[1].ID != RequirementRole || reqs[1].Missing() != 1 || reqs[1].AnyOfRoles[0] != "admin" {
		t.Fatalf("two approvals without the role: %v %+v", complete, reqs)
	}
	given = append(given, Approval{By: cy, ContentHash: "h1", Roles: []string{"approver", "admin"}})
	reqs, complete = need.Requirements(given, "h1", false)
	if !complete || len(reqs[0].SatisfiedBy) != 3 || reqs[1].Missing() != 0 || complete != need.Met(given, "h1", false) {
		t.Fatalf("with the role: %v %+v", complete, reqs)
	}
	if reqs, complete = (ApprovalNeed{}).Requirements(nil, "h1", false); complete || len(reqs) != 1 || reqs[0].Count != 1 || reqs[0].Missing() != 1 {
		t.Fatalf("a need that names nothing asks one approval: %v %+v", complete, reqs)
	}
	if reqs, _ = need.Requirements(given[:1], "h1", true); reqs[0].Count != 1 {
		t.Fatalf("a solo approval makes one enough: %+v", reqs)
	}
}
