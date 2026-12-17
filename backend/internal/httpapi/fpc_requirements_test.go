package httpapi_test

import (
	"strings"
	"testing"
)

// The approvals a proposal still lacks, said in its answer and in the refusal of a caller who cannot give them (ADR-0252). Every helper starts with fpc.

// fpcMissing is the ids of the requirements the answer says are missing.
func fpcMissing(d map[string]any) []string {
	var ids []string
	req, _ := fpcRisk(d)["approval_requirements"].(map[string]any)
	for _, m := range req["missing"].([]any) {
		ids = append(ids, m.(map[string]any)["requirement"].(string))
	}
	return ids
}

// [REQ-1841] A proposal of grade R3 says what it asks of the approvals and what is still missing, and an admin who is not an approver is refused with the reason and
// told what to ask for.
func TestFpcTheMissingApprovalsAreSaidInTheAnswerAndInTheRefusal(t *testing.T) {
	e := fpcEnv(t)
	_, proposal, hash, _ := e.open("ed1", "needs", dfcPut("note", "one"))
	e.review("ed1", proposal)
	body := `{"content_hash":"` + hash + `"}`
	st, out := e.call("ap1", "GET", "/v1/proposals/"+proposal, "/v1/proposals/{proposal_id}", "")
	req, _ := fpcRisk(dfcData(out))["approval_requirements"].(map[string]any)
	if st != 200 || req["complete"] != false || len(req["required"].([]any)) != 2 {
		t.Fatalf("the requirements of an R3: %d %v", st, out)
	}
	people := req["required"].([]any)[0].(map[string]any)
	role := req["required"].([]any)[1].(map[string]any)
	if people["id"] != "approvals" || people["count"] != float64(2) || people["capability"] != "approve_proposals" || role["id"] != "role" || role["any_of_roles"].([]any)[0] != "admin" {
		t.Fatalf("what is required: %v", req["required"])
	}
	if got := strings.Join(fpcMissing(dfcData(out)), ","); got != "approvals,role" {
		t.Fatalf("nothing is given yet: %s", got)
	}

	e.call("ap1", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", body)
	st, out = e.call("both", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", body)
	if st != 200 || dfcStr(dfcData(out), "state") != "in_review" {
		t.Fatalf("two approvals without an admin: %d %v", st, out)
	}
	if got := strings.Join(fpcMissing(dfcData(out)), ","); got != "role" {
		t.Fatalf("after two approvals only the role is missing: %s %v", got, fpcRisk(dfcData(out))["approval_requirements"])
	}
	st, out = e.call("ed1", "GET", "/v1/proposals/"+proposal, "/v1/proposals/{proposal_id}", "")
	miss := fpcRisk(dfcData(out))["approval_requirements"].(map[string]any)["missing"].([]any)[0].(map[string]any)
	if st != 200 || !strings.Contains(miss["message"].(string), "admin") || !strings.Contains(miss["message"].(string), "approver") {
		t.Fatalf("the sentence says what to do: %d %v", st, miss)
	}
	// [REQ-1855] the sentence says the rule the table has, in which the admin may approve as the third (as it is done below) and not one of the two only
	if m := miss["message"].(string); !strings.Contains(m, "whichever of them it is") || !strings.Contains(m, "a further one included") || strings.Contains(m, "one of the two") {
		t.Fatalf("the sentence does not say the rule of the table: %s", m)
	}

	st, out = e.call("admin", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", body)
	params, _ := out["params"].(map[string]any)
	if st != 403 || dfcStr(out, "code") != "permission.role_missing" || params["ability"] != "approve_proposals" || params["held_roles"].([]any)[0] != "admin" ||
		len(params["required"].([]any)) == 0 || !strings.Contains(params["message"].(string), "does not approve by itself") {
		t.Fatalf("an admin who does not approve is told why: %d %v", st, out)
	}

	st, out = e.call("adminap", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", body)
	req, _ = fpcRisk(dfcData(out))["approval_requirements"].(map[string]any)
	if st != 200 || dfcStr(dfcData(out), "state") != "approved" || req["complete"] != true || len(req["missing"].([]any)) != 0 {
		t.Fatalf("the admin who approves completes it: %d %v", st, out)
	}
}
