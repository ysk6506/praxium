package model_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The general rules give a binding only where no known combination fits, and the model is not changed by them.
// [REQ-422]
func TestGeneralRulesApplyOnlyWhereNoKnownCombinationFits(t *testing.T) {
	r, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		from, to string
		lt       string
		rule     model.GeneralRule
		known    bool
	}{
		{"anything is a member of a group", "ot.physical_server", "ot.raid_group", "lt.member_of", model.RuleMemberOfAny, false},
		{"a group is a member of a group", "ot.ha_pair", "ot.quorum_group", "lt.member_of", model.RuleGroupInGroup, false},
		{"a dependency on a group where one on a member is known", "ot.physical_server", "ot.ha_pair", "lt.uplinked_via", model.RuleDependsOnGroup, false},
		{"a known combination is not judged by the rules", "ot.drive", "ot.raid_group", "lt.member_of", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			from, to, lt := otID(c.from), otID(c.to), ltID(c.lt)
			_, known := r.BindingFor(from, to, lt)
			if known != c.known {
				t.Fatalf("known combination = %v, want %v", known, c.known)
			}
			b, rule, ok := r.BindingOrGeneral(from, to, lt)
			if !ok || rule != c.rule {
				t.Fatalf("BindingOrGeneral = rule %q ok %v, want rule %q", rule, ok, c.rule)
			}
			if c.known && b.ID.IsZero() {
				t.Errorf("a known combination lost its binding id")
			}
			if !c.known && (!b.ID.IsZero() || b.Cardinality != model.CardManyToMany) {
				t.Errorf("a general binding has id %q and cardinality %q, want no id and N:M", b.ID, b.Cardinality)
			}
		})
	}
}

// A link no known combination and no general rule allows stays refused: a dependency on a non-group, a member of a
// non-group, and a dependency where no member could be depended on in that way.
// [REQ-422]
func TestGeneralRulesDoNotOpenWhatTheyDoNotCover(t *testing.T) {
	r, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ from, to, lt string }{
		{"ot.physical_server", "ot.rack", "lt.member_of"},
		{"ot.rack", "ot.physical_server", "lt.mounted_in"},
		{"ot.rack", "ot.raid_group", "lt.located_in"},
	} {
		if _, rule, ok := r.BindingOrGeneral(otID(c.from), otID(c.to), ltID(c.lt)); ok && rule != "" {
			t.Errorf("%s %s %s passed by general rule %s", c.from, c.lt, c.to, rule)
		}
	}
}
