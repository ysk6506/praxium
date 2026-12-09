package pgschema_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// [REQ-600] The name of the view of an edge definition is its id with the hyphens turned into underscores, and a name that a type, a link type, a common
// view or another definition has is refused.
func TestEdgeViewNamesAreTheIdWithUnderscoresAndDoNotMeetOtherViews(t *testing.T) {
	reg := registry(t, smallDefs(t))
	if got, err := pgschema.EdgeViewName("power-path"); err != nil || got != "power_path" {
		t.Errorf("power-path: %q %v", got, err)
	}
	for _, id := range []string{"", "Power", "1a", "a b", "a.b", "a;b"} {
		if _, err := pgschema.EdgeViewName(id); err == nil {
			t.Errorf("the id %q was accepted", id)
		}
	}
	if err := pgschema.CheckEdgeViewNames(reg, []string{"power-path", "net-path"}); err != nil {
		t.Errorf("two names that are free: %v", err)
	}
	if err := pgschema.CheckEdgeViewNames(reg, []string{"a-b", "a_b"}); err == nil {
		t.Errorf("a-b and a_b make one name and were accepted")
	}
	for _, id := range []string{"object", "link", "reachable", "shortest-path", "model-type", "kg-version"} {
		if err := pgschema.CheckEdgeViewNames(reg, []string{id}); err == nil {
			t.Errorf("%s was accepted: it is the name of a common view or function", id)
		}
	}
	for _, td := range smallDefs(t).ObjectTypes {
		if err := pgschema.CheckEdgeViewNames(reg, []string{pgschema.TypeViewName(td.Name)}); err == nil {
			t.Errorf("the name of the view of the type %s was accepted", td.Name)
		}
	}
	for _, l := range smallDefs(t).LinkTypes {
		if err := pgschema.CheckEdgeViewNames(reg, []string{pgschema.LinkViewName(l.Name)}); err == nil {
			t.Errorf("the name of the view of the link type %s was accepted", l.Name)
		}
	}
}
