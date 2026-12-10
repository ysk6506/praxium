package proposalcheck

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// [REQ-182] An objective has a grade of its own: a new one only adds a judgement and changes nothing in the KG; a change or a removal may loosen what the
// health of its target is held to, so a person looks at it.
func TestGradesOfObjectives(t *testing.T) {
	cases := []struct {
		op    definitions.Op
		grade Grade
		code  string
	}{
		{definitions.OpAdd, R1, CodeObjectiveAdded},
		{definitions.OpModify, R2, CodeObjectiveChanged},
		{definitions.OpRemove, R2, CodeObjectiveChanged},
	}
	for _, c := range cases {
		r := Assess(Input{Entries: []definitions.BranchEntry{entry(definitions.KindObjective, c.op, `{}`)}})
		if r.Grade != c.grade || r.Reasons[0].Code != c.code || r.KGEffect || r.Floor != "" {
			t.Errorf("%s: want %s %s with no effect on the KG: %+v", c.op, c.grade, c.code, r)
		}
	}
}

// [REQ-1239] A rule of the alerts has a grade of its own: a new one only adds a way to tell and changes nothing in the KG (R1); a change, a removal, a rule that
// is turned off and one that takes the place of a rule the product brings may stop an alert from reaching its owner, so a person looks at it (R2); a body that
// is no rule is R3.
func TestGradesOfAlertRules(t *testing.T) {
	cases := []struct {
		name  string
		op    definitions.Op
		body  string
		grade Grade
		code  string
	}{
		{"new", definitions.OpAdd, `{"id":"inventory","kind":"run_failed","route":"oncall"}`, R1, CodeAlertRuleAdded},
		{"off", definitions.OpAdd, `{"id":"inventory","kind":"run_failed","enabled":false}`, R2, CodeAlertRuleOff},
		{"takes the place of the product's", definitions.OpAdd, `{"id":"default-no-data","kind":"no_data","route":"oncall"}`, R2, CodeAlertRuleChanged},
		{"changed", definitions.OpModify, `{"id":"inventory","kind":"run_failed"}`, R2, CodeAlertRuleChanged},
		{"removed", definitions.OpRemove, ``, R2, CodeAlertRuleChanged},
		{"unreadable", definitions.OpAdd, `{"id":"inventory","kind":"threshold"}`, R3, CodeUnreadable},
	}
	for _, c := range cases {
		r := Assess(Input{Entries: []definitions.BranchEntry{entry(definitions.KindAlertRule, c.op, c.body)}})
		if r.Grade != c.grade || r.Reasons[0].Code != c.code || c.grade != R3 && (r.KGEffect || r.Floor != "") {
			t.Errorf("%s: want %s %s with no effect on the KG: %+v", c.name, c.grade, c.code, r)
		}
	}
}
