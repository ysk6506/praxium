package model_test

import (
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-811]
// A property gone that the judgement calls unused is removed, not breaking; one it calls used, and every one without a
// judgement, stays breaking as before.
func TestRvtAPropertyNoMappingUsedIsRemovedInsteadOfBroken(t *testing.T) {
	a, b := orgProp("server.a", "a", "vt.string", 100001), orgProp("server.b", "b", "vt.string", 100002)
	unusedA := func(p model.Property) bool { return p.ID == a.ID }
	got := model.ClassifyOverlayWith(serverOverlay(a, b), serverOverlay(), unusedA)
	if len(got) != 2 || got[0].Kind != model.ChangeRemoved || got[0].Property != a.ID || got[1].Kind != model.ChangeBreaking || got[1].Property != b.ID {
		t.Fatalf("one removed, one breaking: %+v", got)
	}
	if !strings.Contains(got[0].Detail, "no mapping") || !model.HasBreaking(got) || model.HasBreaking(got[:1]) {
		t.Errorf("a removal says why and is not breaking: %+v", got)
	}
	if plain := model.ClassifyOverlayWith(serverOverlay(a, b), serverOverlay(), nil); !reflect.DeepEqual(plain, model.ClassifyOverlay(serverOverlay(a, b), serverOverlay())) ||
		plain[0].Kind != model.ChangeBreaking {
		t.Errorf("without a judgement nothing changes: %+v", plain)
	}
	if kept := model.ClassifyOverlayWith(serverOverlay(a), serverOverlay(a), func(model.Property) bool { return true }); len(kept) != 0 {
		t.Errorf("a property that stays is no change: %+v", kept)
	}
}

// [REQ-811]
// A new property never gets an id that any revision of the overlay items had: the name of a removed property is
// given again, with _2 and a new number.
func TestRvtANewPropertyNeverGetsAnIdOfTheHistory(t *testing.T) {
	old := orgProp("server.dept", "dept", "vt.string", 100001)
	again := orgProp("server.dept", "dept", "vt.integer", 0)
	again.ID = model.PropertyID{}
	wanted := []model.Overlay{serverOverlay(again)}
	plain := model.FillOverlays(baseline(), nil, wanted, counter(100005))
	after := model.FillOverlaysAfter(baseline(), nil, wanted, []model.Overlay{serverOverlay(old)}, counter(100005))
	if plain[0].Properties[0].ID.String() != "pr.org.server.dept" {
		t.Fatalf("without a history the id is free: %+v", plain[0].Properties[0])
	}
	if got := after[0].Properties[0]; got.ID.String() != "pr.org.server.dept_2" || got.AttrNo != 100005 || got.Name != "org.dept" {
		t.Errorf("the id of the history is taken: %+v", got)
	}
	if !reflect.DeepEqual(model.FillOverlaysAfter(baseline(), nil, wanted, nil, counter(100005)), plain) {
		t.Errorf("a nil history is FillOverlays")
	}
}

// [REQ-811]
// The judgement of "used": a name or an alias the property ever had, on its type, a type below it or a type that has
// its trait; a type the registry does not know and a mapping that cannot be read count as any; another type does not.
func TestRvtWhetherAMappingUsedAPropertyByEveryNameItHad(t *testing.T) {
	reg := newBaseline(t)
	server := model.OverlayTarget{Kind: model.TargetObjectType, ID: "ot.server"}
	powered := model.OverlayTarget{Kind: model.TargetTrait, ID: "tr.powered"}
	renamed := orgProp("server.dept", "department", "vt.string", 100001)
	renamed.Aliases = []string{"org.dept"}
	history := []model.Overlay{serverOverlay(orgProp("server.dept", "dept", "vt.string", 100001)), serverOverlay(renamed),
		serverOverlay(orgProp("server.other", "other", "vt.string", 100002))}
	names := model.NamesInHistory(history, renamed.ID)
	if !reflect.DeepEqual(names, []string{"org.department", "org.dept"}) {
		t.Fatalf("the names of the history: %v", names)
	}
	use := func(typ, name string) model.MappingUses {
		return model.MappingUses{Uses: []model.MappingUse{{ObjectType: typ, Name: name}}}
	}
	for name, c := range map[string]struct {
		target model.OverlayTarget
		uses   model.MappingUses
		want   bool
	}{
		"the old name":               {server, use("Server", "org.dept"), true},
		"the new name":               {server, use("Server", "org.department"), true},
		"a type below":               {server, use("AcmeServer", "org.dept"), true},
		"the type above":             {server, use("Asset", "org.dept"), false},
		"another type":               {server, use("Rack", "org.dept"), false},
		"another name":               {server, use("Server", "org.other"), false},
		"no mapping":                 {server, model.MappingUses{}, false},
		"a type of another build":    {server, use("ServerOfTomorrow", "org.dept"), true},
		"a mapping that cannot read": {server, model.MappingUses{Unreadable: []string{"mapping m revision 2"}}, true},
		"a type with the trait":      {powered, use("AcmeServer", "org.dept"), true},
		"a type without the trait":   {powered, use("Rack", "org.dept"), false},
		"a trait the model lacks":    {model.OverlayTarget{Kind: model.TargetTrait, ID: "tr.nothing"}, use("Rack", "org.dept"), true},
		"a type the model lacks":     {model.OverlayTarget{Kind: model.TargetObjectType, ID: "ot.nothing"}, use("Rack", "org.dept"), true},
	} {
		if got := model.UsedInMappings(reg, c.target, names, c.uses); got != c.want {
			t.Errorf("%s: used = %v, want %v", name, got, c.want)
		}
	}
}

// [REQ-799]
// The adjustment of a restore, property by property: what goes back, what stays deprecated, what is removed, what the
// head keeps because going back breaks, what comes back with its id and number, and what does not because the head
// gives its name to another property.
func TestRvtTheAdjustmentOfARestoreProperty(t *testing.T) {
	back := orgProp("server.back", "back", "vt.string", 100001)
	backNow := back
	backNow.Description = "changed later"
	grade := orgProp("server.grade", "grade", "vt.enum", 100002)
	grade.EnumValues = []string{"gold"}
	gradeNow := grade
	gradeNow.EnumValues = []string{"gold", "silver"}
	usedLater := orgProp("server.used_later", "used_later", "vt.string", 100003)
	unusedLater := orgProp("server.unused_later", "unused_later", "vt.string", 100004)
	removed := orgProp("server.gone", "gone", "vt.string", 100005)
	clash := orgProp("server.taken", "taken", "vt.string", 100006)
	clashNow := orgProp("server.taken_2", "taken", "vt.integer", 100007)
	want := serverOverlay(back, grade, removed, clash)
	head := serverOverlay(backNow, gradeNow, usedLater, unusedLater, clashNow)
	used := func(p model.Property) bool { return p.ID != unusedLater.ID && p.ID != removed.ID }
	got, holds, notes := model.RestoreOverlay(&want, &head, used)
	if !holds {
		t.Fatal("the item stays")
	}
	byID := map[string]model.Property{}
	for _, p := range got.Properties {
		byID[p.ID.String()] = p
	}
	deprecated := func(p model.Property) model.Property {
		p.Status = model.StatusDeprecated
		return p
	}
	wantProps := serverOverlay(back, gradeNow, deprecated(usedLater), removed, deprecated(clashNow)).Properties
	for _, p := range wantProps {
		id := p.ID.String()
		if !reflect.DeepEqual(byID[id], p) {
			t.Errorf("%s = %+v, want %+v", id, byID[id], p)
		}
	}
	if len(got.Properties) != 5 {
		t.Errorf("the unused one and the one whose name is taken are not there: %+v", got.Properties)
	}
	whats := map[string]string{}
	for _, n := range notes {
		whats[n.Property.String()] = n.What
	}
	if !reflect.DeepEqual(whats, map[string]string{grade.ID.String(): model.RestoreKept, usedLater.ID.String(): model.RestoreDeprecated,
		unusedLater.ID.String(): model.RestoreRemoved, removed.ID.String(): model.RestoreRevived, clash.ID.String(): model.RestoreNotRevived,
		clashNow.ID.String(): model.RestoreDeprecated}) {
		t.Errorf("notes: %+v", notes)
	}
	// Going back to the set before the restore gives every property back as it was.
	again, _, _ := model.RestoreOverlay(&head, &got, used)
	headBody, _ := head.Body()
	if body, _ := again.Body(); string(body) != string(headBody) {
		t.Errorf("the restore of the restore is the head again:\n%s\n%s", body, headBody)
	}
}

// [REQ-799]
// An item only the set has comes back as it is; one only the head has stays with its used properties deprecated, or
// leaves when none is left; with neither nothing is held.
func TestRvtTheAdjustmentOfAWholeOverlayItem(t *testing.T) {
	a := orgProp("server.a", "a", "vt.string", 100001)
	only := serverOverlay(a)
	if got, holds, notes := model.RestoreOverlay(&only, nil, nil); !holds || !reflect.DeepEqual(got.Properties, only.Properties) || len(notes) != 1 || notes[0].What != model.RestoreRevived {
		t.Errorf("an item only the set has: %+v %v %+v", got, holds, notes)
	}
	if _, holds, notes := model.RestoreOverlay(nil, &only, func(model.Property) bool { return false }); holds || len(notes) != 1 || notes[0].What != model.RestoreRemoved {
		t.Errorf("an item only the head has, never used: %v %+v", holds, notes)
	}
	got, holds, _ := model.RestoreOverlay(nil, &only, nil)
	if !holds || !got.Properties[0].IsDeprecated() || got.Target != only.Target {
		t.Errorf("without a judgement a property is used: %+v", got)
	}
	again, _, notes := model.RestoreOverlay(nil, &got, nil)
	if !reflect.DeepEqual(again, got) || len(notes) != 0 {
		t.Errorf("a property deprecated already stays without a note: %+v %+v", again, notes)
	}
	empty := serverOverlay()
	if _, holds, _ := model.RestoreOverlay(&empty, nil, nil); !holds {
		t.Errorf("an empty overlay of the set is held")
	}
	if _, holds, _ := model.RestoreOverlay(nil, nil, nil); holds {
		t.Errorf("nothing holds nothing")
	}
}

// [REQ-812]
// The registry says once which properties of a type are visible and which are deprecated, own and from a trait alike.
func TestRvtTheRegistryTellsTheVisibleAndTheDeprecatedProperties(t *testing.T) {
	retired := func(p model.Property) model.Property {
		p.Status = model.StatusDeprecated
		return p
	}
	reg, errs := model.ComposeRegistry(baseline(), []model.Overlay{
		serverOverlay(retired(orgProp("server.a", "a", "vt.string", 100001)), orgProp("server.b", "b", "vt.string", 100002)),
		model.NewOverlay(model.TargetTrait, "tr.powered", []model.Property{retired(orgProp("powered.c", "c", "vt.string", 100003))}),
	})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	names := func(ps []model.Property) []string {
		var out []string
		for _, p := range ps {
			out = append(out, p.Name)
		}
		sort.Strings(out)
		return out
	}
	all := names(reg.EffectiveProperties(otID("ot.server")))
	dep := names(reg.DeprecatedProperties(otID("ot.server")))
	vis := names(reg.VisibleProperties(otID("ot.server")))
	if !reflect.DeepEqual(dep, []string{"org.a", "org.c"}) || len(vis)+len(dep) != len(all) || !slices.Contains(vis, "org.b") {
		t.Fatalf("deprecated %v, visible %v of %v", dep, vis, all)
	}
	for _, n := range dep {
		if slices.Contains(vis, n) {
			t.Errorf("%s is both", n)
		}
	}
	if reg.VisibleProperties(otID("ot.nothing")) != nil || reg.DeprecatedProperties(otID("ot.nothing")) != nil {
		t.Errorf("a type that does not exist has none")
	}
}
