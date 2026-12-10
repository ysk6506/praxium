package httpapi_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// meta.allowed_actions of every answer about one mutable resource has one shape and says what the caller may do next, by its role and by the state of the
// resource (ADR-0224, REQ-1312). Every name here starts with act.

// actOf reads the entries of meta.allowed_actions of an answer by the name of the action: {allowed, reason_code}.
func actOf(t *testing.T, out map[string]any) map[string]map[string]any {
	t.Helper()
	meta, _ := out["meta"].(map[string]any)
	list, ok := meta["allowed_actions"].([]any)
	if !ok {
		t.Fatalf("no allowed_actions in the meta: %v", meta)
	}
	got := map[string]map[string]any{}
	for _, x := range list {
		e := x.(map[string]any)
		if len(e) != 3 {
			t.Errorf("an entry of allowed_actions has %d keys, want action, allowed and reason_code: %v", len(e), e)
		}
		got[e["action"].(string)] = e
	}
	return got
}

func actWant(t *testing.T, who string, got map[string]map[string]any, action string, allowed bool, reason string) {
	t.Helper()
	e, ok := got[action]
	if !ok {
		t.Errorf("%s: no entry %s in %v", who, action, got)
		return
	}
	var code string
	if r, ok := e["reason_code"].(string); ok {
		code = r
	}
	if e["allowed"] != allowed || code != reason {
		t.Errorf("%s: %s = allowed %v reason %q, want %v and %q", who, action, e["allowed"], code, allowed, reason)
	}
}

// [REQ-1312]
// A proposal says what each caller may do with it now: an editor who wrote it may put it in review and close it but not approve it, an approver may approve it
// once it is in review, a viewer may do none of it, an administrator may close it, and what the state does not allow says conflict.state.
func TestActProposalActionsFollowTheRoleAndTheState(t *testing.T) {
	e := dfcNew(t, false, nil)
	_, proposal, hash, _ := e.open("ed1", "first", dfcPut("note", "one"))
	read := func(who string) map[string]map[string]any {
		st, out := e.call(who, "GET", "/v1/proposals/"+proposal, "/v1/proposals/{proposal_id}", "")
		if st != 200 {
			t.Fatalf("%s reads: %d %v", who, st, out)
		}
		return actOf(t, out)
	}
	author := read("ed1")
	actWant(t, "ed1 draft", author, "edit", true, "")
	actWant(t, "ed1 draft", author, "request_review", true, "")
	actWant(t, "ed1 draft", author, "approve", false, access.ReasonForbiddenRole)
	actWant(t, "ed1 draft", author, "merge", false, access.ReasonConflictState)
	actWant(t, "ed1 draft", author, "close", true, "")
	viewer := read("viewer")
	for _, a := range []string{"edit", "request_review", "merge", "close", "record_rationale"} {
		actWant(t, "viewer", viewer, a, false, access.ReasonForbiddenRole)
	}
	other := read("ed2")
	actWant(t, "ed2 is not the author", other, "close", false, access.ReasonForbiddenRole)
	actWant(t, "admin", read("admin"), "close", true, "")

	e.review("ed1", proposal)
	actWant(t, "ap1 in review", read("ap1"), "approve", true, "")
	actWant(t, "ed1 in review", read("ed1"), "request_review", false, access.ReasonConflictState)
	actWant(t, "ap1 in review", read("ap1"), "merge", false, access.ReasonConflictState)

	st, out := e.call("ap1", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", `{"content_hash":"`+hash+`"}`)
	if st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	after := actOf(t, out)
	actWant(t, "ap1 after approving", after, "approve", false, access.ReasonConflictState)
	actWant(t, "ed1 approved", read("ed1"), "merge", true, "")
	actWant(t, "viewer approved", read("viewer"), "merge", false, access.ReasonForbiddenRole)

	if st, out = e.call("ed1", "POST", "/v1/proposals/"+proposal+":merge", dfcAction+"merge", `{}`); st != 200 {
		t.Fatalf("merge: %d %v", st, out)
	}
	merged := read("admin")
	for _, a := range []string{"close", "record_rationale", "edit", "merge"} {
		actWant(t, "admin merged", merged, a, false, access.ReasonConflictState)
	}
	actWant(t, "ap1 merged", read("ap1"), "approve", false, access.ReasonConflictState)
}

// [REQ-1312]
// The answer that opens or edits a branch, and the answer of the branch, say the same of the proposal as the proposal does.
func TestActBranchAnswersCarryTheActionsOfTheProposal(t *testing.T) {
	e := dfcNew(t, false, nil)
	st, out := e.call("ed1", "POST", "/v1/branches", dfcBranches, `{"name":"mine"}`)
	if st != 201 {
		t.Fatalf("open: %d %v", st, out)
	}
	opened := actOf(t, out)
	actWant(t, "open", opened, "edit", true, "")
	actWant(t, "open", opened, "request_review", false, access.ReasonConflictState) // no entry yet: nothing to put in review
	branch := dfcStr(dfcData(out)["branch"].(map[string]any), "branch_id")
	st, out = e.call("ed1", "GET", "/v1/branches/"+branch, "/v1/branches/{branch_id}", "")
	if st != 200 {
		t.Fatalf("read: %d %v", st, out)
	}
	actWant(t, "branch", actOf(t, out), "close", true, "")
	st, out = e.call("ed1", "POST", "/v1/branches/"+branch+"/items:batch", dfcBatch, `{"expect_version":1,"changes":`+dfcPut("note", "one")+`}`)
	if st != 200 {
		t.Fatalf("edit: %d %v", st, out)
	}
	actWant(t, "edited", actOf(t, out), "request_review", true, "")
	st, out = e.call("viewer", "GET", "/v1/branches/"+branch, "/v1/branches/{branch_id}", "")
	actWant(t, "viewer", actOf(t, out), "edit", false, access.ReasonForbiddenRole)
}

// [REQ-1312]
// A grant says whether it may be revoked (an administrator, a grant in force) and a secret says what its writers may do; the same entries for a caller that
// may not are refused with forbidden.role.
func TestActGrantsAndSecretsSayWhatTheCallerMayDo(t *testing.T) {
	e := grNew(t, nil)
	body := `{"subject_id":"ap1","role":"approver","scope":{"kgs":["sales"]},"reason":"approves the sales"}`
	st, out := e.call("admin", "POST", "/v1/grants", "/v1/grants", body)
	if st != 201 {
		t.Fatalf("give: %d %v", st, out)
	}
	actWant(t, "admin gives", actOf(t, out), "revoke", true, "")
	id := dfcStr(dfcData(out), "id")
	e.ifMatch, _ = dfcData(out)["etag"].(string)
	st, out = e.call("admin", "POST", "/v1/grants/"+id+":revoke", "/v1/grants/{grant_id}:revoke", "")
	e.ifMatch = ""
	if st != 200 {
		t.Fatalf("revoke: %d %v", st, out)
	}
	actWant(t, "revoked", actOf(t, out), "revoke", false, access.ReasonConflictState)

	st, out = e.call("operator", "GET", "/v1/secrets/inventory_login", "/v1/secrets/{secret_id}", "")
	if st != 200 {
		t.Fatalf("secret: %d %v", st, out)
	}
	for _, a := range []string{"edit", "add_version", "delete"} {
		actWant(t, "operator", actOf(t, out), a, true, "")
	}
	st, out = e.call("viewer", "GET", "/v1/secrets/inventory_login", "/v1/secrets/{secret_id}", "")
	if st != 200 {
		t.Fatalf("secret as a viewer: %d %v", st, out)
	}
	for _, a := range []string{"edit", "add_version", "delete"} {
		actWant(t, "viewer", actOf(t, out), a, false, access.ReasonForbiddenRole)
	}
}

// [REQ-1312]
// An alert says that an operator may take it and hold it back while it is open, that nobody may let a silence go that does not hold it, and that a viewer
// may do none of it; after a silence the operator may let it go.
func TestActAlertActionsFollowTheRoleAndTheSilence(t *testing.T) {
	op := alertWorld(t, kgOptions{}, false, access.RoleOperator)
	viewer := alertWorld(t, kgOptions{}, false, access.RoleViewer)
	var keys idemKeys
	id := firstAlert(t, op, "src_servers")["issue_id"].(string)
	read := func(w *kgWorld) map[string]map[string]any { return actOf(t, okJSON(t, w.get("/v1/alerts/"+id))) }
	got := read(op)
	actWant(t, "operator", got, "acknowledge", true, "")
	actWant(t, "operator", got, "silence", true, "")
	actWant(t, "operator", got, "unsilence", false, access.ReasonConflictState)
	for _, a := range []string{"acknowledge", "silence", "unsilence"} {
		actWant(t, "viewer", read(viewer), a, false, access.ReasonForbiddenRole)
	}
	with := func() []string { return append(keys.next(), "If-Match", op.get("/v1/alerts/"+id).header.Get("ETag")) }
	silenced := okJSON(t, op.post("/v1/alerts/"+id+":silence", `{"until":"2030-01-03T00:00:00Z","reason":"maintenance"}`, with()...))
	actWant(t, "after the silence", actOf(t, silenced), "unsilence", true, "")
	actWant(t, "after the silence", read(op), "unsilence", true, "")
	ended := okJSON(t, op.post("/v1/alerts/"+id+":unsilence", `{}`, with()...))
	actWant(t, "after the end", actOf(t, ended), "unsilence", false, access.ReasonConflictState)
}

// [REQ-1312] [REQ-1320]
// A proposal says whether the caller may reject it: an approver may once it is in review, a viewer and an editor may not, and a rejected proposal says
// conflict.state to everyone; the answer of the rejection carries the actions of the closed proposal.
func TestActRejectFollowsTheRoleAndTheState(t *testing.T) {
	e := dfcNew(t, false, nil)
	_, proposal, hash, _ := e.open("ed1", "first", dfcPut("note", "one"))
	read := func(who string) map[string]map[string]any {
		st, out := e.call(who, "GET", "/v1/proposals/"+proposal, "/v1/proposals/{proposal_id}", "")
		if st != 200 {
			t.Fatalf("%s reads: %d %v", who, st, out)
		}
		return actOf(t, out)
	}
	actWant(t, "ap1 draft", read("ap1"), "reject", false, access.ReasonConflictState)
	e.review("ed1", proposal)
	actWant(t, "ap1 in review", read("ap1"), "reject", true, "")
	actWant(t, "steward in review", read("steward"), "reject", true, "")
	actWant(t, "ed1 in review", read("ed1"), "reject", false, access.ReasonForbiddenRole)
	actWant(t, "viewer in review", read("viewer"), "reject", false, access.ReasonForbiddenRole)
	st, out := e.call("ap1", "POST", "/v1/proposals/"+proposal+":reject", dfcAction+"reject", rejectBody(hash, "not now"))
	if st != 200 {
		t.Fatalf("reject: %d %v", st, out)
	}
	actWant(t, "ap1 after rejecting", actOf(t, out), "reject", false, access.ReasonConflictState)
	actWant(t, "ap1 closed", read("ap1"), "reject", false, access.ReasonConflictState)
}
