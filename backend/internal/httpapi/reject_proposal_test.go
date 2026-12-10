package httpapi_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
)

const rejectTemplate = "/v1/proposals/{proposal_id}:reject"

// rejectBody is the body of a rejection of a content with a reason.
func rejectBody(hash, reason string) string {
	return fmt.Sprintf(`{"content_hash":%q,"reason":%q}`, hash, reason)
}

// [REQ-1320]
// A reviewer sends back a proposal that is in review or approved, with the reason that the authors read; the proposal and its branch are closed as rejected, the
// state is final, and the list and the read of the proposal say who rejected it and why. The answers fit the contract.
func TestAReviewerRejectsAProposalWithAReason(t *testing.T) {
	e := dfcNew(t, false, nil)
	branch, p, h, _ := e.open("ed1", "to-reject", dfcPut("note", "one"))
	if st, out := e.call("ap1", "POST", "/v1/proposals/"+p+":reject", "", rejectBody(h, "no owner")); st != 409 || dfcStr(out, "code") != "conflict.state_not_allowed" {
		t.Fatalf("a draft is not in review yet, so it is not rejected: %d %v", st, out)
	}
	e.review("ed1", p)
	st, out := e.call("ap1", "POST", "/v1/proposals/"+p+":reject", dfcAction+"reject", rejectBody(h, "  The property would be read by no one.  "))
	d := dfcData(out)
	if st != 200 || d["state"] != "closed" || d["close_reason"] != "rejected" || d["closed_by"] != "ap1" || d["close_note"] != "The property would be read by no one." {
		t.Fatalf("reject: %d %v", st, out)
	}
	if st, out = e.call("viewer", "GET", "/v1/branches/"+branch, "/v1/branches/{branch_id}", ""); st != 200 || dfcData(out)["state"] != "closed" {
		t.Fatalf("the branch is closed with it: %d %v", st, out)
	}
	if st, out = e.call("viewer", "GET", "/v1/proposals/"+p, "/v1/proposals/{proposal_id}", ""); st != 200 || dfcData(out)["close_note"] != "The property would be read by no one." {
		t.Fatalf("read: %d %v", st, out)
	}
	if st, out = e.call("viewer", "GET", "/v1/proposals?filter[state][equals]=closed&fields=proposal_id,close_reason,close_note", "", ""); st != 200 ||
		out["data"].([]any)[0].(map[string]any)["close_note"] == nil {
		t.Fatalf("list: %d %v", st, out)
	}
	if st, out = e.call("ap1", "POST", "/v1/proposals/"+p+":reject", "", rejectBody(h, "again")); st != 409 {
		t.Fatalf("a rejection is final: %d %v", st, out)
	}
	if st, out = e.call("ap1", "POST", "/v1/proposals/"+p+":approve", "", `{"content_hash":"`+h+`"}`); st != 409 {
		t.Fatalf("a rejected proposal is not approved: %d %v", st, out)
	}
	if !strings.Contains(e.logs.String(), `"event":"definition_proposal_rejected"`) {
		t.Fatalf("the rejection is not in the audit log:\n%s", e.logs.String())
	}
	if strings.Contains(e.logs.String(), "read by no one") {
		t.Fatalf("the text of the reason is not a line of the log")
	}

	// an approved proposal is sent back too, by another approver, and the merge then has nothing to merge
	_, p2, h2, _ := e.open("ed1", "approved-then-rejected", dfcPut("note", "two"))
	e.review("ed1", p2)
	if st, out = e.call("ap1", "POST", "/v1/proposals/"+p2+":approve", "", `{"content_hash":"`+h2+`"}`); st != 200 || dfcData(out)["state"] != "approved" {
		t.Fatalf("approve: %d %v", st, out)
	}
	if st, out = e.call("steward", "POST", "/v1/proposals/"+p2+":reject", "", rejectBody(h2, "the approval was a mistake")); st != 200 || dfcData(out)["close_reason"] != "rejected" {
		t.Fatalf("an approved proposal is rejected: %d %v", st, out)
	}
	if st, out = e.call("ed1", "POST", "/v1/proposals/"+p2+":merge", "", `{}`); st != 409 {
		t.Fatalf("a rejected proposal is not merged: %d %v", st, out)
	}
}

// [REQ-1320]
// A rejection names the reason and the content that was looked at: no reason (or one that is only blanks) is a missing field, a long one a wrong field, and
// another content than the one read is not rejected.
func TestARejectionNeedsItsReasonAndTheContentThatWasRead(t *testing.T) {
	e := dfcNew(t, false, nil)
	_, p, h, _ := e.open("ed1", "needs-reason", dfcPut("note", "one"))
	e.review("ed1", p)
	for _, body := range []string{`{"content_hash":"` + h + `"}`, rejectBody(h, ""), rejectBody(h, " \n\t ")} {
		st, out := e.call("ap1", "POST", "/v1/proposals/"+p+":reject", dfcAction+"reject", body)
		errs, _ := out["errors"].([]any)
		if st != 422 || dfcStr(out, "code") != "invalid_input.field_required" || len(errs) != 1 || errs[0].(map[string]any)["pointer"] != "/reason" {
			t.Fatalf("%s: %d %v", body, st, out)
		}
	}
	st, out := e.call("ap1", "POST", "/v1/proposals/"+p+":reject", dfcAction+"reject", rejectBody(h, strings.Repeat("あ", 2001)))
	if errs, _ := out["errors"].([]any); st != 422 || len(errs) != 1 || errs[0].(map[string]any)["pointer"] != "/reason" {
		t.Fatalf("a reason that is too long: %d %v", st, out)
	}
	if st, out = e.call("ap1", "POST", "/v1/proposals/"+p+":reject", "", rejectBody(strings.Repeat("0", 64), "wrong content")); st != 409 || dfcStr(out, "code") != "conflict.state_not_allowed" {
		t.Fatalf("another content than the one read: %d %v", st, out)
	}
	if st, out = e.call("ap1", "POST", "/v1/proposals/"+p+":reject", dfcAction+"reject", rejectBody(h, strings.Repeat("あ", 2000))); st != 200 {
		t.Fatalf("a reason of 2000 characters is taken: %d %v", st, out)
	}
	if st, out = e.call("ap1", "POST", "/v1/proposals/P-999999:reject", "", rejectBody(h, "no such proposal")); st != 404 {
		t.Fatalf("a proposal that is not there: %d %v", st, out)
	}
}

// [REQ-1320]
// Who may reject: a person who holds the approver role (or the model steward), not the author of the proposal, not an agent, not an editor or a viewer; an admin
// rejects only an emergency revert, as an admin approves only that.
func TestOnlyAPersonWhoMayApproveRejects(t *testing.T) {
	e := dfcNew(t, false, nil)
	_, p, h, _ := e.open("both", "mine", dfcPut("note", "one"))
	e.review("both", p)
	denied := func(who, code string) {
		t.Helper()
		if st, out := e.call(who, "POST", "/v1/proposals/"+p+":reject", "", rejectBody(h, "no")); st != 403 || dfcStr(out, "code") != code {
			t.Fatalf("%s: %d %v", who, st, out)
		}
	}
	denied("viewer", "permission.role_missing")
	denied("ed2", "permission.role_missing")
	denied("bot", "permission.role_missing")
	denied("both", "permission.self_approval") // the author closes the proposal, as before
	if st, out := e.call("admin", "POST", "/v1/proposals/"+p+":reject", "", rejectBody(h, "an admin without the approver role")); st != 403 {
		t.Fatalf("an admin does not reject what is not an emergency revert: %d %v", st, out)
	}
	if st, out := e.call("both", "POST", "/v1/proposals/"+p+":close", "", `{"close_reason":"abandoned"}`); st != 200 {
		t.Fatalf("the author closes: %d %v", st, out)
	}
	// an agent that writes does not reject what a person wrote
	_, p2, h2, _ := e.open("ed1", "by-ed1", dfcPut("note", "two"))
	e.review("ed1", p2)
	if st, out := e.call("bot", "POST", "/v1/proposals/"+p2+":reject", "", rejectBody(h2, "no")); st != 403 {
		t.Fatalf("an agent: %d %v", st, out)
	}
}

// [REQ-1320] [REQ-163]
// A reviewer whose grant names a scope rejects what is in it and is refused for the rest, and the refusal is a line of the audit record; the rejection is a
// line of it too, with the proposal and without the text of the reason.
func TestARejectionIsJudgedByTheScopeOfTheReviewerAndIsInTheRecord(t *testing.T) {
	belongs := func(en definitions.BranchEntry) definitions.Belonging {
		return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "type", ID: en.Name}}, OrgStandard: true, LowersSensitivity: true}
	}
	e := grNew(t, belongs)
	if st, out := e.call("admin", "POST", "/v1/grants", "", `{"subject_id":"ap1","role":"approver","scope":{"members":[{"kind":"type","id":"server"}]}}`); st != 201 {
		t.Fatalf("give: %d %v", st, out)
	}
	_, in, hIn, _ := e.open("ed1", "in-scope", dfcPut("note", "server"))
	e.review("ed1", in)
	_, out1, hOut, _ := e.open("ed1", "out-of-scope", dfcPut("note", "rack"))
	e.review("ed1", out1)
	if st, out := e.call("ap1", "POST", "/v1/proposals/"+out1+":reject", "", rejectBody(hOut, "not mine")); st != 403 || dfcStr(out, "code") != "permission.not_in_scope" {
		t.Fatalf("an item out of the scope: %d %v", st, out)
	}
	if lines := e.lines(access.ActionRejectionRefused); len(lines) != 1 || lines[0].Actor != "ap1" || lines[0].Outcome != access.OutcomeDenied || lines[0].TargetID != out1 {
		t.Fatalf("the refusal is in the record: %+v", lines)
	}
	// the rules of the organization standard and of the sensitivity are for approving: the approver of this scope, who may not approve this item, rejects it
	if st, out := e.call("ap1", "POST", "/v1/proposals/"+in+":approve", "", `{"content_hash":"`+hIn+`"}`); st != 403 {
		t.Fatalf("the item is of the standard, so ap1 does not approve it: %d %v", st, out)
	}
	if st, out := e.call("ap1", "POST", "/v1/proposals/"+in+":reject", rejectTemplate, rejectBody(hIn, "send it back")); st != 200 {
		t.Fatalf("a reviewer who may not approve an item rejects it: %d %v", st, out)
	}
	lines := e.lines("definition_proposal_rejected")
	if len(lines) != 1 || lines[0].Actor != "ap1" || lines[0].Outcome != access.OutcomeOK || lines[0].TargetID != in || strings.Contains(fmt.Sprint(lines[0].Detail), "send it back") {
		t.Fatalf("the rejection is in the record: %+v", lines)
	}
	if st, out := e.call("ap2", "POST", "/v1/proposals/"+out1+":reject", "", rejectBody(hOut, "an approver with no grant rejects as before")); st != 200 {
		t.Fatalf("a reviewer of the whole scope: %d %v", st, out)
	}
}
