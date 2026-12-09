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
