package kgread_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-812]
// A find that filters on a deprecated property is refused with the code of the catalogue for it and the sentence of the
// reader (which refuses it: adapter.kgsql tests that); the description of a type gives every property its status.
func TestRvtAFilterOnADeprecatedPropertyIsTheProblemOfItsOwnCode(t *testing.T) {
	w := newWorld(t)
	id, err := kernel.ParseID[model.PropertyKind]("pr.org.rack.old_label")
	if err != nil {
		t.Fatal(err)
	}
	vt, err := kernel.ParseID[model.ValueTypeKind]("vt.string")
	if err != nil {
		t.Fatal(err)
	}
	old := model.Property{ID: id, AttrNo: model.OrgNumberBase, Name: "org.old_label", ValueType: vt, ChangeClass: model.ChangeSlow, Status: model.StatusDeprecated}
	reg, errs := model.ComposeRegistry(w.fx.Reg.Definitions(), []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.rack", []model.Property{old})})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	svc := *w.svc
	svc.Registry = reg
	_, p := svc.AskFind(context.Background(), w.req("main"), body(`{"object_type":"Rack","attributes":[{"name":"org.old_label","op":"equals","values":["x"]}]}`))
	if p == nil || p.Code != "invalid_input.filter_field_deprecated" || p.Params["detail"] == nil {
		t.Fatalf("the problem: %+v", p)
	}
	rack, _ := reg.ObjectTypeByName("Rack")
	statuses := map[string]string{}
	for _, v := range kgread.PropertiesOf(reg.EffectiveProperties(rack.ID)) {
		statuses[v.Name] = v.Status
	}
	if statuses["org.old_label"] != "deprecated" || statuses["name"] != "active" {
		t.Errorf("the statuses of the properties of the type: %v", statuses)
	}
	link, _ := reg.LinkTypeByName("MOUNTED_IN")
	if views := kgread.BindingsOf(link.Bindings); len(views) != len(link.Bindings) || len(views) == 0 || views[0].ID != link.Bindings[0].ID.String() {
		t.Errorf("the bindings of a link type: %+v", views)
	}
}
