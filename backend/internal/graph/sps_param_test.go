package graph

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// strengthRegistry is the standard model with one more property on DEPENDS_ON that sets the strength, which the standard
// model does not have yet (it is frozen for the closed beta, REQ-999).
func strengthRegistry(t *testing.T) (*model.Registry, model.LinkType) {
	t.Helper()
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	for i := range defs.LinkTypes {
		if defs.LinkTypes[i].Name != "DEPENDS_ON" {
			continue
		}
		id, err := kernel.ParseID[model.PropertyKind]("pr.depends_on.strength")
		if err != nil {
			t.Fatal(err)
		}
		defs.LinkTypes[i].Properties = append(defs.LinkTypes[i].Properties, model.Property{ID: id, Name: "strength", ValueType: model.ValueTypeID(mustValueType(t)),
			ChangeClass: model.ChangeSlow, EnumValues: []string{"hard", "soft"}, SetsParam: "strength"})
	}
	reg, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	lt, ok := reg.LinkTypeByName("DEPENDS_ON")
	if !ok {
		t.Fatal("no DEPENDS_ON")
	}
	return reg, lt
}

func mustValueType(t *testing.T) kernel.ID[model.ValueTypeKind] {
	t.Helper()
	id, err := kernel.ParseID[model.ValueTypeKind]("vt.enum")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// [REQ-437]
// A link that states a value of a parameter inside what its binding allows is taken; one outside it makes the batch invalid.
func TestSpsAGraphWriteRefusesALinkWithAParameterValueTheBindingDoesNotAllow(t *testing.T) {
	_, lt := strengthRegistry(t)
	bind := model.Binding{Cardinality: model.CardManyToMany, ParamConstraints: map[string][]string{"strength": {"soft"}}}
	no := lt.Properties[len(lt.Properties)-1].AttrNo
	link := func(v any) plannedLink {
		return plannedLink{typ: lt, upsert: LinkUpsert{Attrs: map[int]Attr{no: {Value: v, Grade: model.GradeFact}}}}
	}
	if err := statedParams(link("soft"), bind); err != nil {
		t.Fatalf("a value the binding allows: %v", err)
	}
	if err := statedParams(link(nil), bind); err != nil {
		t.Fatalf("no value: %v", err)
	}
	for _, v := range []any{"hard", "firm", int64(3)} {
		if err := statedParams(link(v), bind); kernel.CodeOf(err) != CodeBatchInvalid {
			t.Fatalf("value %v outside the binding: %v", v, err)
		}
	}
	if err := statedParams(plannedLink{typ: lt, upsert: LinkUpsert{Attrs: map[int]Attr{no + 1000: {Value: "x"}}}}, bind); err != nil {
		t.Fatalf("an attribute that sets no parameter: %v", err)
	}
}
