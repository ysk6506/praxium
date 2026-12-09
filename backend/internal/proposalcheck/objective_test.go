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
