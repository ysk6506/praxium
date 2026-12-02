package pgschema_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The tests of the inclusion of manifests (ADR-0149). Their names start with cvr so that they never meet a name of the other tests
// of this unit.

// cvrWith is the small model changed by change.
func cvrWith(t *testing.T, change func(d *model.Definitions), search ...pgschema.SearchEntry) pgschema.Manifest {
	t.Helper()
	d := smallDefs(t)
	change(&d)
	return manifestOf(t, d, search...)
}

// cvrAddCPU adds a document attribute (number 15) to the server.
func cvrAddCPU(t *testing.T) func(d *model.Definitions) {
	return func(d *model.Definitions) {
		srv := typeOf(d, "ot.server")
		srv.Properties = append(srv.Properties, prop(t, "pr.server.sockets", "sockets", 15, "vt.integer", model.ChangeSlow))
	}
}

// cvrAddRackRow adds a document attribute (number 21) to the rack.
func cvrAddRackRow(t *testing.T) func(d *model.Definitions) {
	return func(d *model.Definitions) {
		rack := typeOf(d, "ot.rack")
		rack.Properties = append(rack.Properties, prop(t, "pr.rack.row", "row", 21, "vt.string", model.ChangeSlow))
	}
}

// The shape of a KG and the plan of a model are told apart by what places a value only: the types, the attributes with their
// value kinds and places, and the volatile attributes of every type. The search set, the generator, the number of the KG and the
// hashes do not count.
//
// [REQ-791]
func TestCvrRelateTellsHowAShapeAndAModelHoldOneAnother(t *testing.T) {
	base := manifestOf(t, smallDefs(t))
	wider := cvrWith(t, cvrAddCPU(t))
	other := cvrWith(t, cvrAddRackRow(t))
	both := cvrWith(t, func(d *model.Definitions) { cvrAddCPU(t)(d); cvrAddRackRow(t)(d) })
	kind := cvrWith(t, func(d *model.Definitions) {
		typeOf(d, "ot.server").Properties[1].ValueType = mustID[model.ValueTypeKind](t, "vt.string")
	})
	moved := cvrWith(t, func(d *model.Definitions) { typeOf(d, "ot.server").Properties[1].ChangeClass = model.ChangeDynamic })
	common := base
	common.CommonState = common.CommonState[:1]
	searched := manifestOf(t, smallDefs(t), pgschema.SearchEntry{TypeNo: 1, AttrNo: 10})
	oneType := base
	oneType.Types = oneType.Types[:1]
	ahead := base
	ahead.GeneratorVersion, ahead.KGNo, ahead.RegistryHash, ahead.NumberingHash = ahead.GeneratorVersion+1, 99, "x", "y"
	for _, c := range []struct {
		name        string
		shape, plan pgschema.Manifest
		want        pgschema.Relation
	}{
		{"the same model", base, base, pgschema.RelSame},
		{"another search set, both ways", searched, base, pgschema.RelSame},
		{"another search set, the other way", base, searched, pgschema.RelSame},
		{"another generator, KG and hashes", ahead, base, pgschema.RelSame},
		{"the shape has an attribute more", wider, base, pgschema.RelWider},
		{"the model has an attribute more", base, wider, pgschema.RelNarrower},
		{"a type more in the model", oneType, base, pgschema.RelNarrower},
		{"a type more in the shape", base, oneType, pgschema.RelWider},
		{"each has an attribute the other lacks", wider, other, pgschema.RelApart},
		{"the shape has both", both, other, pgschema.RelWider},
		{"a value kind differs", kind, base, pgschema.RelConflict},
		{"an attribute became volatile", base, moved, pgschema.RelConflict},
		{"the volatile attributes of every type differ", common, base, pgschema.RelConflict},
	} {
		got, err := pgschema.Relate(c.shape, c.plan)
		if got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
		if (got == pgschema.RelConflict) != (kernel.CodeOf(err) == pgschema.CodeNotAdditive) {
			t.Errorf("%s: the error %v does not go with %v", c.name, err, got)
		}
		if got == pgschema.RelConflict && got.String() != "in conflict" {
			t.Errorf("%s: the relation reads %q", c.name, got)
		}
	}
	if pgschema.RelApart.String() == pgschema.RelWider.String() || pgschema.RelSame.String() == pgschema.RelNarrower.String() {
		t.Error("two relations read the same")
	}
}

// Covers is what an addition says of the shape: Diff(want, have) follows it, and have covers want, for every addition of the tests of
// Diff; it is refused for what is not an addition, with the first thing have lacks. The search set does not count, either way.
//
// [REQ-791]
func TestCvrCoversIsWhatAnAdditionSaysOfTheShapeLessTheSearchSet(t *testing.T) {
	base := manifestOf(t, smallDefs(t))
	for name, change := range map[string]func(d *model.Definitions){
		"an attribute": cvrAddCPU(t),
		"a type": func(d *model.Definitions) {
			d.ObjectTypes = append(d.ObjectTypes, objType(t, "ot.site", 3, "Site", []string{"tr.common"},
				prop(t, "pr.site.code", "code", 30, "vt.string", model.ChangeSlow)))
		},
		"a volatile attribute": func(d *model.Definitions) {
			typeOf(d, "ot.rack").Properties = append(typeOf(d, "ot.rack").Properties, prop(t, "pr.rack.load", "load", 22, "vt.number", model.ChangeDynamic))
		},
		"a rename": func(d *model.Definitions) { typeOf(d, "ot.server").Properties[0].Name = "serial_no" },
	} {
		next := cvrWith(t, change)
		if _, err := pgschema.Diff(base, next); err != nil {
			t.Fatalf("%s: the case is not an addition: %v", name, err)
		}
		if err := pgschema.Covers(next, base); err != nil {
			t.Errorf("%s: the newer does not cover the older: %v", name, err)
		}
	}
	err := pgschema.Covers(base, cvrWith(t, cvrAddCPU(t)))
	if kernel.CodeOf(err) != pgschema.CodeNotAdditive || !strings.Contains(err.Error(), "the attribute 15 of the type 1") {
		t.Errorf("a shape that lacks an attribute: %v", err)
	}
	err = pgschema.Covers(cvrWith(t, cvrAddCPU(t)), cvrWith(t, func(d *model.Definitions) {
		cvrAddCPU(t)(d)
		typeOf(d, "ot.server").Properties[5].ValueType = mustID[model.ValueTypeKind](t, "vt.string")
	}))
	if kernel.CodeOf(err) != pgschema.CodeNotAdditive || !strings.Contains(err.Error(), "value kind") {
		t.Errorf("an attribute of another kind: %v", err)
	}
	searched := manifestOf(t, smallDefs(t), pgschema.SearchEntry{TypeNo: 1, AttrNo: 10}, pgschema.SearchEntry{TypeNo: 2, AttrNo: 20})
	if err := pgschema.Covers(base, searched); err != nil {
		t.Errorf("an index the shape lacks: %v", err)
	}
	if err := pgschema.Covers(searched, base); err != nil {
		t.Errorf("an index the model lacks: %v", err)
	}
}

// Keeping plans the physical addition to a model that left an attribute and an index: what only the shape has stays, Diff from the
// shape to it is an addition that adds the model's new attribute and drops no index, and the result covers both sides.
//
// [REQ-792]
func TestCvrKeepingHoldsWhatOnlyTheShapeHasSoAModelThatLeftAnAttributeIsAnAddition(t *testing.T) {
	idx := pgschema.SearchEntry{TypeNo: 1, AttrNo: 10}
	shape := cvrWith(t, cvrAddCPU(t), idx)
	next := cvrWith(t, cvrAddRackRow(t))
	if _, err := pgschema.Diff(shape, next); kernel.CodeOf(err) != pgschema.CodeNotAdditive {
		t.Fatalf("the plain plan of a model that left an attribute is an addition: %v", err)
	}
	kept, err := pgschema.Keeping(shape, next)
	if err != nil {
		t.Fatal(err)
	}
	if kept.RegistryHash != next.RegistryHash || kept.NumberingHash != next.NumberingHash || kept.SearchHash != next.SearchHash {
		t.Errorf("the hashes are not the model's: %+v", kept)
	}
	for name, side := range map[string]pgschema.Manifest{"the shape": shape, "the model": next} {
		if err := pgschema.Covers(kept, side); err != nil {
			t.Errorf("the plan does not cover %s: %v", name, err)
		}
	}
	delta, err := pgschema.Diff(shape, kept)
	if err != nil {
		t.Fatalf("the kept plan is not an addition: %v", err)
	}
	got := strings.Join(summary(delta.Steps), "|")
	if strings.Contains(got, "index") || !strings.Contains(got, "statistics") {
		t.Errorf("the steps %s", got)
	}
	for _, ty := range delta.Result.Types {
		if ty.TypeNo == 1 && (len(ty.Search) != 1 || ty.Search[0] != 10) {
			t.Errorf("the index of the shape is not kept: %+v", ty)
		}
	}
	again, err := pgschema.Keeping(kept, next)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := pgschema.Diff(kept, again); err != nil || len(d.Steps) != 0 {
		t.Errorf("keeping again is not a fixed point: %+v, %v", d.Steps, err)
	}
	gone := next
	gone.Types = gone.Types[:1]
	if k, err := pgschema.Keeping(shape, gone); err != nil || len(k.Types) != len(shape.Types) || k.Types[1].TypeNo != 2 {
		t.Errorf("a type the model lacks is not kept: %+v, %v", k.Types, err)
	}
	conflict := cvrWith(t, func(d *model.Definitions) {
		typeOf(d, "ot.server").Properties[1].ValueType = mustID[model.ValueTypeKind](t, "vt.string")
	})
	if _, err := pgschema.Keeping(shape, conflict); kernel.CodeOf(err) != pgschema.CodeNotAdditive {
		t.Errorf("a conflict is kept: %v", err)
	}
}

// ManifestOf is the manifest of the plan of the model, without the statements.
//
// [REQ-791]
func TestCvrManifestOfIsTheManifestOfThePlan(t *testing.T) {
	d := smallDefs(t)
	search := pgschema.NewSearchSet(pgschema.SearchEntry{TypeNo: 1, AttrNo: 10})
	got, err := pgschema.ManifestOf(registry(t, d), search, 5)
	if err != nil {
		t.Fatal(err)
	}
	want := manifestOf(t, d, search...)
	gh, err := got.Hash()
	if err != nil {
		t.Fatal(err)
	}
	wh, err := want.Hash()
	if err != nil {
		t.Fatal(err)
	}
	if gh != wh || got.KGNo != 5 || got.State != pgschema.StateOK {
		t.Errorf("the manifest %+v, want %+v", got, want)
	}
}
