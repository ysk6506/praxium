package model_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

func rowScopeRegistry(t *testing.T) *model.Registry {
	t.Helper()
	reg, err := model.NewRegistry(baseline())
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func typeNoOf(t *testing.T, reg *model.Registry, name string) int {
	t.Helper()
	ot, ok := reg.ObjectTypeByName(name)
	if !ok {
		t.Fatalf("no type %s", name)
	}
	return ot.TypeNo
}

func sp(s string) *string { return &s }

// [REQ-165] The rules of the grants are worked out for each type: a type with no scope key has no rule that cuts by one, the types below a type inherit its keys.
func TestRowScopeJudgesByTypeAndSlot(t *testing.T) {
	reg := rowScopeRegistry(t)
	asset, server, rack := typeNoOf(t, reg, "Asset"), typeNoOf(t, reg, "Server"), typeNoOf(t, reg, "Rack")
	rs := model.NewRowScope(reg, []model.ScopeRule{{Conditions: map[string][]string{"site": {"tokyo", "osaka"}}}})
	for _, c := range []struct {
		name   string
		typeNo int
		values []*string
		want   bool
	}{
		{"a value of the list", asset, []*string{sp("tokyo")}, true},
		{"the other value of the list", asset, []*string{sp("osaka")}, true},
		{"a value off the list", asset, []*string{sp("kyoto")}, false},
		{"no value is no match", asset, []*string{nil}, false},
		{"no slot is no match", asset, nil, false},
		{"a type below the type has the key", server, []*string{sp("tokyo")}, true},
		{"a type below, off the list", server, []*string{sp("kyoto")}, false},
		{"a type with no key is not covered by a condition on one", rack, []*string{sp("tokyo")}, false},
	} {
		if got := rs.Allows(c.typeNo, c.values); got != c.want {
			t.Errorf("%s: Allows = %v, want %v", c.name, got, c.want)
		}
	}
	if rs.Whole(asset) || !rs.Covers(asset) || rs.Covers(rack) {
		t.Errorf("Whole/Covers: %v %v %v", rs.Whole(asset), rs.Covers(asset), rs.Covers(rack))
	}
}

// [REQ-165] A rule with no condition covers the types it names whole, and swallows the rules of the same type that cut by a value.
func TestRowScopeWholeRuleSwallowsTheOthers(t *testing.T) {
	reg := rowScopeRegistry(t)
	asset, rack := typeNoOf(t, reg, "Asset"), typeNoOf(t, reg, "Rack")
	rs := model.NewRowScope(reg, []model.ScopeRule{
		{Conditions: map[string][]string{"site": {"tokyo"}}},
		{Types: []model.ScopeSelector{{Kind: "type", Ref: "Asset"}}},
	})
	if !rs.Whole(asset) || !rs.Allows(asset, []*string{nil}) || !rs.Allows(asset, nil) {
		t.Error("a rule with no condition covers every object of the type")
	}
	if rs.Covers(rack) {
		t.Error("the rule of the Asset does not cover the Rack")
	}
	layer := model.NewRowScope(reg, []model.ScopeRule{{Types: []model.ScopeSelector{{Kind: "layer", Ref: string(model.LayerFacility)}}}})
	if !layer.Whole(rack) || layer.Covers(asset) {
		t.Error("a layer selects the types of the layer")
	}
}

// [REQ-165] Rules that name nothing the model has cover nothing, and the scope of no rule reads nothing: a mistake never widens what is read.
func TestRowScopeUnknownNamesCoverNothing(t *testing.T) {
	reg := rowScopeRegistry(t)
	asset := typeNoOf(t, reg, "Asset")
	for name, rules := range map[string][]model.ScopeRule{
		"no rules":             nil,
		"an unknown key":       {{Conditions: map[string][]string{"nope": {"x"}}}},
		"a condition of none":  {{Conditions: map[string][]string{"site": {}}}},
		"an unknown type":      {{Types: []model.ScopeSelector{{Kind: "type", Ref: "Nope"}}}},
		"an unknown selector":  {{Types: []model.ScopeSelector{{Kind: "tag", Ref: "Asset"}}}},
		"a key a type lacks":   {{Types: []model.ScopeSelector{{Kind: "type", Ref: "Rack"}}, Conditions: map[string][]string{"site": {"x"}}}},
		"a key that is no key": {{Conditions: map[string][]string{"serial_number": {"x"}}}},
	} {
		rs := model.NewRowScope(reg, rules)
		if rs.Covers(asset) || rs.Allows(asset, []*string{sp("x")}) {
			t.Errorf("%s: the scope covers the Asset", name)
		}
		if rs.Setting() != "{}" {
			t.Errorf("%s: the setting is %s", name, rs.Setting())
		}
	}
}

// [REQ-165] The slots of a type are the attribute numbers of its scope keys, and a model with no scope key has no scoped schemas.
func TestScopeSlots(t *testing.T) {
	reg := rowScopeRegistry(t)
	if !reg.HasScopeKeys() {
		t.Fatal("the model has a scope key")
	}
	asset, _ := reg.ObjectTypeByName("Asset")
	rack, _ := reg.ObjectTypeByName("Rack")
	if got := reg.ScopeSlots(asset.ID); len(got) != 1 {
		t.Errorf("ScopeSlots(Asset) = %v", got)
	}
	if got := reg.ScopeSlots(rack.ID); len(got) != 0 {
		t.Errorf("ScopeSlots(Rack) = %v", got)
	}
	d := baseline()
	for i := range d.ObjectTypes {
		for j := range d.ObjectTypes[i].Properties {
			d.ObjectTypes[i].Properties[j].ScopeKey = false
		}
	}
	plain, err := model.NewRegistry(d)
	if err != nil {
		t.Fatal(err)
	}
	if plain.HasScopeKeys() {
		t.Error("a model with no scope key says it has one")
	}
}

// [REQ-165] The setting of the database holds the values of a rule once for all the types it is the rule of: its size does not grow with the number of types.
func TestRowScopeSettingIsOneRuleForTheTypesThatShareIt(t *testing.T) {
	reg := rowScopeRegistry(t)
	rs := model.NewRowScope(reg, []model.ScopeRule{{Conditions: map[string][]string{"site": {"tokyo"}}}})
	got := rs.Setting()
	if strings.Count(got, "tokyo") != 1 {
		t.Errorf("the values of the rule are written once: %s", got)
	}
	asset, server := typeNoOf(t, reg, "Asset"), typeNoOf(t, reg, "Server")
	for _, no := range []int{asset, server} {
		if !strings.Contains(got, fmt.Sprint(no)) {
			t.Errorf("the type %d is in a rule: %s", no, got)
		}
	}
	if got != rs.Setting() {
		t.Error("the setting is the same text each time")
	}
}
