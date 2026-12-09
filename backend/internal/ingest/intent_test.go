package ingest

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-106]
func TestAConflictBetweenAConfiguredAndAnObservedValueIsAnIntentMismatch(t *testing.T) {
	line := func(text, feed string, basis model.Basis) *valueLine {
		return &valueLine{attr: &attrPlan{valueSpec: valueSpec{prop: model.Property{Name: "model"}}}, text: text, value: text, feedID: feed, basis: basis, dataset: "ds", key: "k"}
	}
	conflict := func(winBasis, lostBasis model.Basis) string {
		win, lost := line("M1", "f_win", winBasis), line("M2", "f_lost", lostBasis)
		ch := &chosen{nos: []int{7}, winners: map[int]*valueLine{7: win}, name: "srv"}
		probs := conflictsOf(&RecomputeObject{Ref: "obj-1"}, ch, map[int][]*valueLine{7: {win, lost}})
		if len(probs) != 1 || probs[0].Kind != ProblemSourceConflict {
			t.Fatalf("problems %+v", probs)
		}
		return probs[0].Reason
	}
	for _, c := range []struct {
		win, lost model.Basis
		mismatch  bool
	}{
		{model.BasisConfigured, model.BasisObserved, true},
		{model.BasisObserved, model.BasisConfigured, true},
		{model.BasisConfigured, model.BasisConfigured, false},
		{model.BasisObserved, model.BasisDeclared, false},
		{model.BasisDerived, model.BasisObserved, false},
	} {
		reason := conflict(c.win, c.lost)
		if IsIntentMismatch(reason) != c.mismatch {
			t.Errorf("%s against %s: %q", c.win, c.lost, reason)
		}
		if !strings.Contains(reason, `"M2" from f_lost lost to "M1" from f_win`) {
			t.Errorf("the sentence lost what it said: %q", reason)
		}
	}
}
