package query

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-793]
// The engine over another registry reads the same store with the types, the attributes and the links of that registry (ADR-0152): a
// find that filters on an organization property is refused by the engine of the standard model and answered by the one of the model
// that has it. The engine of its own registry, and of none, is the engine itself.
func TestHldAnEngineWithAnotherRegistryReadsTheSameStoreWithIt(t *testing.T) {
	r := newRig(t, false)
	r.world()
	id, err := kernel.ParseID[model.PropertyKind]("pr.org.physical_server.hld_owner")
	if err != nil {
		t.Fatal(err)
	}
	vt, err := kernel.ParseID[model.ValueTypeKind]("vt.string")
	if err != nil {
		t.Fatal(err)
	}
	doc := model.Property{ID: id, AttrNo: model.OrgNumberBase + 7, Name: "org.hld_owner", ValueType: vt, ChangeClass: model.ChangeSlow}
	org, errs := model.ComposeRegistry(r.reg.Definitions(), []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{doc})})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	in := FindInput{Common: r.common(), ObjectType: "PhysicalServer", Attributes: []AttrFilter{{Name: "org.hld_owner", Op: "equals", Values: []string{"x"}}}}
	if _, err := r.eng.Find(r.ctx, in, AllowAll()); kernel.CodeOf(err) != CodeFilterField {
		t.Fatalf("the engine of the standard model: %v", err)
	}
	other := r.eng.With(org)
	ans, err := other.Find(r.ctx, in, AllowAll())
	if err != nil || len(ans.Data.Items) != 0 || other == r.eng {
		t.Fatalf("the engine of the model with the property: %+v %v", ans.Data, err)
	}
	all, err := other.Find(r.ctx, FindInput{Common: r.common(), ObjectType: "PhysicalServer"}, AllowAll())
	if err != nil || len(all.Data.Items) != 12 {
		t.Fatalf("the same store read with the other model: %d %v", len(all.Data.Items), err)
	}
	if r.eng.With(r.reg) != r.eng || r.eng.With(nil) != r.eng {
		t.Error("the engine of its own registry is not the engine itself")
	}
}
