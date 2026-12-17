package httpapi_test

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The rule of who approves is one table, and what a reader is told of it is the table (ADR-0252). Every helper starts with fpr.

// fprWho are the roles of the people the test approves as (the names are the tokens of dfcNew).
var fprWho = map[string][]string{
	"viewer": {"viewer"}, "ed1": {"editor"}, "ap1": {"approver"}, "ms": {"model_steward"}, "steward": {"approver", "model_steward"},
	"admin": {"admin"}, "adminap": {"approver", "admin"}, "adminms": {"model_steward", "admin"}, "both": {"editor", "approver"},
}

// fprEnv grades an item by its name (r1..., r2..., r3...) and says that an item of the kind "org" is of the organization standard.
func fprEnv(t *testing.T) *dfcEnv {
	t.Helper()
	return dfcNew(t, false, func(ch *httpapi.DefinitionChanges) {
		ch.Assess = func(_ context.Context, entries []definitions.BranchEntry) (proposalcheck.Risk, error) {
			g := proposalcheck.R1
			for _, e := range entries {
				switch {
				case strings.HasPrefix(e.Name, "r3"):
					g = proposalcheck.R3
				case strings.HasPrefix(e.Name, "r2") && g != proposalcheck.R3:
					g = proposalcheck.R2
				}
			}
			return proposalcheck.Risk{Grade: g, Need: proposalcheck.NeedOf(g)}, nil
		}
		ch.Belongs = func(e definitions.BranchEntry) definitions.Belonging {
			return definitions.Belonging{OrgStandard: e.Kind == "org"}
		}
	})
}

// fprSets reads role_sets of a requirement of an answer.
func fprSets(req map[string]any) [][]string {
	var out [][]string
	for _, set := range req["role_sets"].([]any) {
		var roles []string
		for _, r := range set.([]any) {
			roles = append(roles, r.(string))
		}
		out = append(out, roles)
	}
	return out
}

// fprHolds says whether the roles hold every role of one of the sets.
func fprHolds(held []string, sets [][]string) bool {
	return slices.ContainsFunc(sets, func(set []string) bool {
		return !slices.ContainsFunc(set, func(r string) bool { return !slices.Contains(held, r) })
	})
}

// [REQ-1850]
// For every kind of proposal (an item of the organization standard and one that is not), every grade, and every set of roles, what the proposal says it asks of an approver
// (the combinations of roles of approval_requirements) is what the approval accepts and refuses: the people who are told they may approve are the ones that are accepted,
// and the requirement of a role of the need is met by the approval of exactly the people it says.
func TestFprWhatTheRequirementsSayIsWhatTheApprovalAccepts(t *testing.T) {
	for _, kind := range []string{"note", "org"} {
		for _, grade := range []string{"r1", "r2", "r3"} {
			e := fprEnv(t)
			name := grade + "x"
			_, proposal, _, _ := e.open("ed1", "shown", dfcPut(kind, name))
			e.review("ed1", proposal)
			st, out := e.call("ed1", "GET", "/v1/proposals/"+proposal, "/v1/proposals/{proposal_id}", "")
			req, _ := fpcRisk(dfcData(out))["approval_requirements"].(map[string]any)
			if st != 200 || req == nil {
				t.Fatalf("%s %s: the requirements: %d %v", kind, grade, st, out)
			}
			required := req["required"].([]any)
			people := required[0].(map[string]any)
			wantAbility := "approve_proposals"
			if kind == "org" {
				wantAbility = "approve_org_types"
			}
			if people["capability"] != wantAbility {
				t.Errorf("%s %s: the ability is %v, want %s", kind, grade, people["capability"], wantAbility)
			}
			if need, _ := fpcRisk(dfcData(out))["approvals_needed"].(map[string]any); fmt.Sprint(need["roles"]) != fmt.Sprint(people["any_of_roles"]) || len(people["any_of_roles"].([]any)) == 0 {
				t.Errorf("%s %s: approvals_needed.roles is %v and the requirement of the people names %v: they say the same roles", kind, grade, need["roles"], people["any_of_roles"])
			}
			peopleSets := fprSets(people)
			var roleSets [][]string
			if len(required) > 1 {
				roleSets = fprSets(required[1].(map[string]any))
			}
			tried := 0
			for who, held := range fprWho {
				tried++ // every try is another change: the same changes sent again by the same author are the proposal that is open (ADR-0252)
				_, p, hash, _ := e.open("ed1", "try-"+who, dfcPut(kind, name+strconv.Itoa(tried)))
				e.review("ed1", p)
				st, out := e.call(who, "POST", "/v1/proposals/"+p+":approve", dfcAction+"approve", `{"content_hash":"`+hash+`"}`)
				wantOK := fprHolds(held, peopleSets)
				if (st == 200) != wantOK {
					t.Errorf("%s %s as %v: the answer says a person who holds %v may approve = %v, and the approval answered %d %v", kind, grade, held, peopleSets, wantOK, st, out["code"])
					continue
				}
				if st != 200 {
					fprRefusalSays(t, kind+" "+grade+" as "+who, st, out, held)
					continue
				}
				if len(required) > 1 {
					after := fpcRisk(dfcData(out))["approval_requirements"].(map[string]any)["required"].([]any)[1].(map[string]any)
					if got, want := after["satisfied"] == true, fprHolds(held, roleSets); got != want {
						t.Errorf("%s %s as %v: the role is met = %v, the answer says %v meet it", kind, grade, held, got, roleSets)
					}
				}
			}
		}
	}
}

// fprRefusalSays checks that a refusal of an approval for a role says what every such refusal says: the roles the caller holds, the roles that may, and a sentence.
func fprRefusalSays(t *testing.T, who string, st int, out map[string]any, held []string) {
	t.Helper()
	params, _ := out["params"].(map[string]any)
	gotHeld, _ := params["held_roles"].([]any)
	required, _ := params["required"].([]any)
	msg, _ := params["message"].(string)
	if st != 403 || len(gotHeld) != len(held) || len(required) == 0 || msg == "" {
		t.Errorf("%s: the refusal does not say what it should (held_roles, required, message): %d %v", who, st, out)
	}
	if slices.Contains(required, any("admin")) && !strings.Contains(msg, "admin") {
		t.Errorf("%s: the refusal names the admin as one that approves and says nothing of it: %v", who, out)
	}
}

// [REQ-1850]
// A caller that the route refuses (the viewer, the editor) is told the same as one that the step refuses: the roles it holds, the ability it lacks, the roles that approve (the admin
// is not one of them: the route lets the admin in to tell it so), and a sentence. The refusals for the organization standard and for approving one's own proposal say it too.
func TestFprEveryRefusalOfAnApprovalSaysWhatTheCallerHoldsAndWhatItLacks(t *testing.T) {
	e := fprEnv(t)
	_, proposal, hash, _ := e.open("both", "mine", dfcPut("org", "r1y"))
	e.review("both", proposal)
	body := `{"content_hash":"` + hash + `"}`
	for _, who := range []string{"viewer", "ed1", "admin", "ap1"} {
		st, out := e.call(who, "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", body)
		params, _ := out["params"].(map[string]any)
		if st != 403 || dfcStr(out, "code") != "permission.role_missing" {
			t.Fatalf("%s: %d %v", who, st, out)
		}
		fprRefusalSays(t, who, st, out, fprWho[who])
		if who == "ap1" && (params["ability"] != "approve_org_types" || params["reason"] != "org_standard_role" || len(params["required"].([]any)) != 1) {
			t.Errorf("an approver who is not the model steward is told who approves the organization standard: %v", params)
		}
		if who != "ap1" && (params["ability"] != "approve_proposals" || slices.Contains(params["required"].([]any), any("admin"))) {
			t.Errorf("%s: the roles that approve are told, and the admin is not one: %v", who, params)
		}
	}
	// the author who approves their own proposal
	st, out := e.call("both", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", body)
	if params, _ := out["params"].(map[string]any); st != 403 || dfcStr(out, "code") != "permission.self_approval" || params["reason"] != "self_approval" {
		t.Fatalf("an author approving: %d %v", st, out)
	}
	fprRefusalSays(t, "an author", st, out, fprWho["both"])
}
