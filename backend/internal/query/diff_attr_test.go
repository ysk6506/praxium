package query

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-130]
// An attribute that has a value in only one of the two states is added or removed, one whose value is the same but whose grade is
// not is flagged as a grade change, and one that is the same is left out.
func TestDiffAttributeChangesSayAddedRemovedAndGradeOnly(t *testing.T) {
	r := newRig(t, false)
	fact := func(v any) graph.Attr {
		return graph.Attr{Value: v, Grade: model.GradeFact, Basis: model.BasisConfigured}
	}
	assumed := graph.Attr{Value: "M1", Grade: model.GradeAssumed, Basis: model.BasisConfigured}
	old := map[int]graph.Attr{graph.AttrServerModel: fact("M1"), 59: fact(int64(1)), graph.AttrSiteAddress: fact("a")}
	now := map[int]graph.Attr{graph.AttrServerModel: assumed, 59: fact(int64(1)), 60: fact("x")}
	got := r.eng.attributeChanges(old, now, Decision{Visible: true, Cap: model.SensitivityConfidential})
	byName := map[string]DiffAttribute{}
	for _, a := range got {
		byName[a.Name] = a
	}
	if len(got) != 3 {
		t.Fatalf("the changes: %s", js(t, got))
	}
	if m := byName["model"]; m.Change != DiffChanged || !m.GradeChanged || m.BeforeGrade != "fact" || m.AfterGrade != "assumed" {
		t.Errorf("a grade only: %s", js(t, m))
	}
	removed := 0
	for _, a := range got {
		if a.Change == "removed" && a.After == nil && a.Before != nil {
			removed++
		}
	}
	if removed != 1 {
		t.Errorf("one attribute is removed: %s", js(t, got))
	}
}

// [REQ-1236]
// The change of an attribute above the limit of the caller says that it changed and nothing of the value: no before or after, no grade or basis, and no
// grade_changed, which would tell that the value stayed and its grade did not. The one at or below the limit is shown whole.
func TestDiffOfAnAttributeAboveTheLimitSaysNothingOfItsGrade(t *testing.T) {
	r := newRig(t, true) // the model of a server is above open here
	old := map[int]graph.Attr{
		graph.AttrServerModel: {Value: "M1", Grade: model.GradeFact, Basis: model.BasisConfigured},
		59:                    {Value: int64(1), Grade: model.GradeFact, Basis: model.BasisConfigured},
	}
	now := map[int]graph.Attr{
		graph.AttrServerModel: {Value: "M1", Grade: model.GradeAssumed, Basis: model.BasisConfigured},
		59:                    {Value: int64(1), Grade: model.GradeAssumed, Basis: model.BasisConfigured},
	}
	got := r.eng.attributeChanges(old, now, Decision{Visible: true, Cap: model.SensitivityOpen})
	if len(got) != 2 {
		t.Fatalf("the changes: %s", js(t, got))
	}
	for _, a := range got {
		if a.Name != "model" {
			if a.Masked || !a.GradeChanged || a.BeforeGrade != "fact" || a.AfterGrade != "assumed" {
				t.Errorf("an attribute within the limit is shown whole: %s", js(t, a))
			}
			continue
		}
		if !a.Masked || a.Change != DiffChanged || a.GradeChanged || a.BeforeGrade != "" || a.AfterGrade != "" || a.Before != nil || a.After != nil || a.BeforeBasis != "" || a.AfterBasis != "" {
			t.Errorf("a masked attribute carries nothing of the value: %s", js(t, a))
		}
	}
}
