package httpapi_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The tests of the risk, the reason, the dry run, the queue and the limits of the proposals (ADR-0187). Every helper starts with fpc.

func fpcEnv(t *testing.T) *dfcEnv {
	t.Helper()
	return dfcNew(t, false, func(ch *httpapi.DefinitionChanges) {
		// items of a kind the grade does not know are R3, which is what the tests need: two approvals, one of them an admin
		ch.Assess = func(_ context.Context, entries []definitions.BranchEntry) (proposalcheck.Risk, error) {
			return proposalcheck.Assess(proposalcheck.Input{Entries: entries}), nil
		}
	})
}

func fpcRisk(d map[string]any) map[string]any { r, _ := d["risk"].(map[string]any); return r }

// [REQ-220] The proposal says its grade and what the grade asks of the approvals; an R3 stays in review after one approval, and its merge is
// refused until an admin has approved as the second person.
func TestFpcARiskyProposalAsksTwoApprovalsAndAnAdmin(t *testing.T) {
	e := fpcEnv(t)
	_, proposal, hash, _ := e.open("ed1", "risky", dfcPut("note", "one"))
	e.review("ed1", proposal)
	st, out := e.call("ap1", "GET", "/v1/proposals/"+proposal, "/v1/proposals/{proposal_id}", "")
	risk := fpcRisk(dfcData(out))
	need, _ := risk["approvals_needed"].(map[string]any)
	if st != 200 || risk["grade"] != "R3" || need["count"] != float64(2) || len(need["roles"].([]any)) != 1 || risk["human_confirmation"] != true {
		t.Fatalf("the risk of an item of an unknown kind: %d %v", st, risk)
	}
	body := `{"content_hash":"` + hash + `"}`
	st, out = e.call("ap1", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", body)
	if st != 200 || dfcStr(dfcData(out), "state") != "in_review" || fpcRisk(dfcData(out))["approvals_given"] != float64(1) {
		t.Fatalf("one approval is not enough: %d %v", st, out)
	}
	if st, out = e.call("ap1", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", body); st != 409 {
		t.Fatalf("the same person approves once: %d %v", st, out)
	}
	if st, out = e.call("both", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", body); st != 200 || dfcStr(dfcData(out), "state") != "in_review" {
		t.Fatalf("two approvals without an admin are not enough: %d %v", st, out)
	}
	if st, out = e.call("ed1", "POST", "/v1/proposals/"+proposal+":merge", dfcAction+"merge", `{}`); st != 409 {
		t.Fatalf("a proposal in review is not merged: %d %v", st, out)
	}
	if st, out = e.call("adminap", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", body); st != 200 || dfcStr(dfcData(out), "state") != "approved" {
		t.Fatalf("the admin completes it: %d %v", st, out)
	}
	st, out = e.call("ed1", "GET", "/v1/merge-queue", "/v1/merge-queue", "")
	q, _ := dfcData(out)["queue"].([]any)
	if st != 200 || len(q) != 1 || q[0].(map[string]any)["ready"] != true || q[0].(map[string]any)["proposal_id"] != proposal {
		t.Fatalf("the queue: %d %v", st, out)
	}
	if st, out = e.call("ed1", "POST", "/v1/proposals/"+proposal+":merge", dfcAction+"merge", `{}`); st != 200 {
		t.Fatalf("merge: %d %v", st, out)
	}
}

// [REQ-219] The reason is written by the author, and the answer sets the declared intent against the dry run; what differs is listed.
func TestFpcTheDeclaredIntentIsSetAgainstTheDryRun(t *testing.T) {
	e := fpcEnv(t)
	_, proposal, _, _ := e.open("ed1", "why", dfcPut("note", "one"))
	if st, out := e.call("ed2", "POST", "/v1/proposals/"+proposal+":record-rationale", dfcAction+"record-rationale", `{"trigger_ref":"x"}`); st != 403 {
		t.Fatalf("another editor does not write the reason: %d %v", st, out)
	}
	reason := `{"trigger_ref":"PROB-7","evidence":[{"kg_version":"K-3","query":"servers without an owner"}],
	  "intent":{"summary":"nothing changes in the KG","kg_effect":"none","adds":2,"affects":["Server"]},
	  "alternatives":[{"option":"leave it","why_not":"the gap stays"}]}`
	st, out := e.call("ed1", "POST", "/v1/proposals/"+proposal+":record-rationale", dfcAction+"record-rationale", reason)
	if st != 200 {
		t.Fatalf("record: %d %v", st, out)
	}
	rat := dfcData(out)["rationale"].(map[string]any)
	if rat["trigger_ref"] != "PROB-7" || len(rat["alternatives"].([]any)) != 1 {
		t.Fatalf("the reason is kept: %v", rat)
	}
	check := dfcData(out)["intent_check"].(map[string]any)
	if check["declared"] != true || check["matches"] != false {
		t.Fatalf("the intent differs: %v", check)
	}
	fields := map[string]bool{}
	for _, d := range check["differences"].([]any) {
		fields[d.(map[string]any)["field"].(string)] = true
	}
	if !fields["kg_effect"] || !fields["adds"] || !fields["affects"] {
		t.Fatalf("the differences: %v", check["differences"])
	}
	st, out = e.call("ap1", "POST", "/v1/proposals/"+proposal+":dry-run", dfcAction+"dry-run", `{}`)
	d := dfcData(out)
	if st != 200 || d["adds"] != float64(1) || d["kg_effect"] != "change" || d["intent_check"].(map[string]any)["matches"] != false {
		t.Fatalf("dry run: %d %v", st, out)
	}
	if st, out = e.call("ed1", "POST", "/v1/proposals/"+proposal+":record-rationale", dfcAction+"record-rationale", `{"intent":{"kg_effect":"maybe"}}`); st != 422 {
		t.Fatalf("a wrong effect is refused: %d %v", st, out)
	}
}

// [REQ-221] A principal that has used its room is told so as a budget, and the policy table says the limits and that the automatic merge is off.
func TestFpcTheLimitsOfAPrincipalAreAnsweredAsABudget(t *testing.T) {
	dfcLimits = definitions.Limits{MaxOpenBranchesPerActor: 1}
	t.Cleanup(func() { dfcLimits = definitions.Limits{} })
	e := fpcEnv(t)
	if st, out := e.call("ed1", "POST", "/v1/branches", dfcBranches, `{"name":"one"}`); st != 201 {
		t.Fatalf("first: %d %v", st, out)
	}
	if st, out := e.call("ed1", "POST", "/v1/branches", dfcBranches, `{"name":"two"}`); st != 429 || dfcStr(out, "code") != "rate_limited.compute_budget" {
		t.Fatalf("the second is over the budget: %d %v", st, out)
	}
	if st, out := e.call("ed2", "POST", "/v1/branches", dfcBranches, `{"name":"two"}`); st != 201 {
		t.Fatalf("another principal has its own room: %d %v", st, out)
	}
	st, out := e.call("viewer", "GET", "/v1/merge-policies", "/v1/merge-policies", "")
	d := dfcData(out)
	if st != 200 || d["auto_merge"].(map[string]any)["enabled"] != false || d["limits"].(map[string]any)["open_branches_per_actor"] != float64(1) || len(d["grades"].([]any)) != 4 {
		t.Fatalf("policies: %d %v", st, out)
	}
}
