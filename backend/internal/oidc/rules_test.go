package oidc

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// [REQ-160] [REQ-1286] The rules turn the groups of a person into roles, each rule once, with the KGs and the grade of the rule, in the order of the file.
func TestRulesGiveWhatTheGroupsEarn(t *testing.T) {
	r, err := ParseRules([]byte(`{"rules": [
		{"group": "example-viewers", "role": "viewer", "kgs": ["prod", "lab"], "max_grade": "restricted"},
		{"group": "example-ops", "role": "operator"},
		{"group": "example-ops", "role": "operator"},
		{"group": "example-admins", "role": "admin"}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	got := r.Entitlements([]string{"example-ops", "example-viewers", "unrelated"})
	if len(got) != 2 || got[0].Role != access.RoleViewer || got[1].Role != access.RoleOperator {
		t.Fatalf("entitlements %+v", got)
	}
	if strings.Join(got[0].KGs, ",") != "lab,prod" || got[0].MaxGrade != access.GradeRestricted || got[1].MaxGrade != access.GradeOpen || len(got[1].KGs) != 0 {
		t.Fatalf("scope %+v", got)
	}
	if got[0].Key == "" || got[0].Key == got[1].Key {
		t.Fatalf("keys %q %q", got[0].Key, got[1].Key)
	}
	again, _ := ParseRules([]byte(`{"rules": [{"group": "example-viewers", "role": "viewer", "kgs": ["lab", "prod"], "max_grade": "restricted"}]}`))
	if k := again.Entitlements([]string{"example-viewers"})[0].Key; k != got[0].Key {
		t.Fatalf("the same rule has two keys: %q %q", k, got[0].Key)
	}
	if len(r.Entitlements(nil)) != 0 || len((*Rules)(nil).Entitlements([]string{"x"})) != 0 {
		t.Fatalf("no groups should give nothing")
	}
}

// [REQ-160] [REQ-1286] A file of rules that gives more than it says, or that no grant could hold, is refused before the server starts.
func TestRulesRefuseWhatCouldNotBeAGrant(t *testing.T) {
	for name, text := range map[string]string{
		"not JSON":          `rules`,
		"unknown field":     `{"rules": [{"group": "g", "role": "viewer", "kg": ["prod"]}]}`,
		"unknown top field": `{"rules": [], "extra": 1}`,
		"no group":          `{"rules": [{"role": "viewer"}]}`,
		"not a role":        `{"rules": [{"group": "g", "role": "superuser"}]}`,
		"ingester":          `{"rules": [{"group": "g", "role": "ingester"}]}`,
		"bad kg":            `{"rules": [{"group": "g", "role": "viewer", "kgs": ["a b"]}]}`,
		"bad grade":         `{"rules": [{"group": "g", "role": "viewer", "max_grade": "secret"}]}`,
		"two values":        `{"rules": []} {"rules": []}`,
		"control character": "{\"rules\": [{\"group\": \"a\\u0007b\", \"role\": \"viewer\"}]}",
		"too many":          `{"rules": [` + strings.Repeat(`{"group": "g", "role": "viewer"},`, MaxRules) + `{"group": "g", "role": "viewer"}]}`,
	} {
		if _, err := ParseRules([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if r, err := ParseRules([]byte(`{"rules": []}`)); err != nil || len(r.Entitlements([]string{"g"})) != 0 {
		t.Errorf("an empty list of rules: %v", err)
	}
}
