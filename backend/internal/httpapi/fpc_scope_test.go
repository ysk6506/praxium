package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What a caller who cannot read the KG of a decision about two objects is told of its proposal (ADR-0252). Every name these tests add starts with fps.

// fpsFlow is a decision "same" that is proposed and approved, and an approver whose read is of another KG.
func fpsFlow(t *testing.T) (*dfwFlow, string) {
	t.Helper()
	at := time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)
	store := &grStore{clock: kernel.NewManualClock(at.Add(time.Hour))}
	store.grants = append(store.grants, access.Grant{ID: "g-1", SubjectID: "ap-other", SubjectKind: access.SubjectPerson, Role: access.RoleApprover, MaxGrade: access.GradeOpen,
		Scope: access.Scope{KGs: []string{"other"}}, GrantedBy: "root", GrantedAt: at})
	f := dfwNewWith(t, store, dfcAuthn{"ap-other": dfcWho{access.SubjectPerson, []access.Role{access.RoleApprover}}})
	st, out := f.call("ed1", "POST", "/v1/kgs/main/duplicate-candidates/"+f.cand+":propose", "", `{"verdict":"same","reason":"one chassis seen by two sources"}`)
	if st != http.StatusAccepted {
		t.Fatalf("propose: %d %v", st, out)
	}
	return f, dfcStr(dfcData(out), "proposal_id")
}

// [REQ-1854]
// A decision about two objects of a KG that the caller does not read is not the caller's to see: its proposal and its branch are not listed, are answered as one that is not
// there (the same 404 as an id that does not exist) by every read and every step, the merge included, and nothing the caller is told holds the name of the type or of an object.
func TestFpsAProposalOfAKGTheCallerDoesNotReadIsAProposalThatIsNotThere(t *testing.T) {
	f, id := fpsFlow(t)
	st, out := f.call("ap1", "GET", "/v1/proposals/"+id, "", "")
	hash, branch := dfcStr(dfcData(out), "content_hash"), dfcStr(dfcData(out), "branch_id")
	if st != 200 || hash == "" || branch == "" {
		t.Fatalf("the approver who reads: %d %v", st, out)
	}
	if st, out = f.call("ap1", "POST", "/v1/proposals/"+id+":approve", dfcAction+"approve", `{"content_hash":"`+hash+`"}`); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	_, missing := f.call("ap-other", "GET", "/v1/proposals/P-999999", "", "")
	steps := [][3]string{
		{"GET", "/v1/proposals/" + id, ""}, {"GET", "/v1/proposals/" + id + "/entries", ""}, {"GET", "/v1/branches/" + branch, ""}, {"GET", "/v1/branches/" + branch + "/conflicts", ""},
		{"POST", "/v1/proposals/" + id + ":merge", `{}`}, {"POST", "/v1/proposals/" + id + ":approve", `{"content_hash":"` + hash + `"}`},
		{"POST", "/v1/proposals/" + id + ":reject", `{"reason":"no"}`}, {"POST", "/v1/proposals/" + id + ":dry-run", `{}`},
	}
	for _, c := range steps {
		st, out := f.call("ap-other", c[0], c[1], "", c[2])
		text := fmt.Sprint(out)
		if st != http.StatusNotFound || dfcStr(out, "code") != dfcStr(missing, "code") || strings.Contains(text, "PhysicalServer") || strings.Contains(text, "obj_") || strings.Contains(text, "main") {
			t.Errorf("%s %s by a caller who does not read the KG: %d %v, want the answer of a proposal that is not there (%v)", c[0], c[1], st, out, missing)
		}
	}
	for _, list := range []string{"/v1/proposals", "/v1/branches"} {
		_, out := f.call("ap-other", "GET", list, "", "")
		if rows, _ := out["data"].([]any); len(rows) != 0 || strings.Contains(fmt.Sprint(out), "PhysicalServer") {
			t.Errorf("%s lists what the caller does not read: %v", list, out)
		}
		if _, out = f.call("ap1", "GET", list, "", ""); len(out["data"].([]any)) != 1 {
			t.Errorf("%s does not list it to the caller who reads: %v", list, out)
		}
	}
	if _, out = f.call("ap-other", "GET", "/v1/merge-queue", "", ""); len(dfcData(out)["queue"].([]any)) != 0 {
		t.Errorf("the queue lists it: %v", out)
	}
	if _, out = f.call("ap1", "GET", "/v1/merge-queue", "", ""); len(dfcData(out)["queue"].([]any)) != 1 {
		t.Errorf("the queue does not list it to the caller who reads: %v", out)
	}
	if st, out = f.call("ed1", "POST", "/v1/proposals/"+id+":merge", dfcAction+"merge", `{}`); st != 200 {
		t.Errorf("the merge by the caller who reads: %d %v", st, out)
	}
}

// [REQ-1855]
// The refusals of the steps of a proposal for who the caller is say the same things: what the caller holds, what the step asks, and a sentence. Closing the proposal of another
// person is one of them.
func TestFpsTheRefusalToCloseTheProposalOfAnotherSaysWhatIsAsked(t *testing.T) {
	f := dfwNewWith(t, nil, dfcAuthn{"ed2": dfcWho{access.SubjectPerson, []access.Role{access.RoleEditor}}})
	st, out := f.call("ed1", "POST", "/v1/kgs/main/duplicate-candidates/"+f.cand+":propose", "", `{"verdict":"same","reason":"one chassis seen by two sources"}`)
	if st != http.StatusAccepted {
		t.Fatalf("propose: %d %v", st, out)
	}
	id := dfcStr(dfcData(out), "proposal_id")
	st, out = f.call("ed2", "POST", "/v1/proposals/"+id+":close", dfcAction+"close", `{"close_reason":"abandoned"}`)
	params, _ := out["params"].(map[string]any)
	held, _ := params["held_roles"].([]any)
	required, _ := params["required"].([]any)
	if st != http.StatusForbidden || dfcStr(out, "code") != "permission.role_missing" || len(held) != 1 || held[0] != "editor" || len(required) == 0 ||
		!strings.Contains(dfcStr(params, "message"), "wrote") || !strings.Contains(dfcStr(params, "message"), "editor") {
		t.Errorf("the refusal to close the proposal of another: %d %v", st, out)
	}
}

// [REQ-1854]
// The scope of an approver is the scope of what the approver approves, not of who merges: a merge carries out what the people with the right scope approved, so an approver whose
// grant names another type, and an editor, merge an approved proposal of an item that is not in their scope. It is the rule and not a gap (ADR-0252, access-control.md); the
// approval of the proposal is what was judged by scope, and a merge that has no approval is refused.
func TestFpsAMergeCarriesOutWhatWasApprovedWhoeverMergesIt(t *testing.T) {
	belongs := func(en definitions.BranchEntry) definitions.Belonging {
		return definitions.Belonging{Scopes: []definitions.ScopeRef{{Kind: "type", ID: en.Name}}}
	}
	e := grNew(t, belongs)
	if st, out := e.call("admin", "POST", "/v1/grants", "", `{"subject_id":"ap1","role":"approver","scope":{"members":[{"kind":"type","id":"server"}]}}`); st != 201 {
		t.Fatalf("give: %d %v", st, out)
	}
	approved := func(name string) string {
		_, p, h, _ := e.open("ed1", name, dfcPut("note", name))
		e.review("ed1", p)
		if st, out := e.call("ap2", "POST", "/v1/proposals/"+p+":approve", "", `{"content_hash":"`+h+`"}`); st != 200 {
			t.Fatalf("the approval by the approver of the whole scope: %d %v", st, out)
		}
		return p
	}
	first := approved("rack")
	if st, out := e.call("ap1", "POST", "/v1/proposals/"+first+":merge", "", `{}`); st != 200 {
		t.Fatalf("an approver of another type merges what was approved: %d %v", st, out)
	}
	_, p, h, _ := e.open("ed1", "switch", dfcPut("note", "switch"))
	e.review("ed1", p)
	if st, out := e.call("ed1", "POST", "/v1/proposals/"+p+":merge", "", `{}`); st != 409 {
		t.Fatalf("a merge of what nobody approved is refused: %d %v", st, out)
	}
	if st, out := e.call("ap2", "POST", "/v1/proposals/"+p+":approve", "", `{"content_hash":"`+h+`"}`); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	if st, out := e.call("ed1", "POST", "/v1/proposals/"+p+":merge", "", `{}`); st != 200 {
		t.Fatalf("an editor merges what was approved: %d %v", st, out)
	}
}
