package query

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// rvtRetiredOrg is the standard model with two organization properties on PhysicalServer: the department, deprecated, and
// the owner, active.
func rvtRetiredOrg(t *testing.T, fx *graph.Fixture) *model.Registry {
	t.Helper()
	prop := func(id, name string, no int, status model.Status) model.Property {
		pid, err := kernel.ParseID[model.PropertyKind](id)
		if err != nil {
			t.Fatal(err)
		}
		vt, err := kernel.ParseID[model.ValueTypeKind]("vt.string")
		if err != nil {
			t.Fatal(err)
		}
		return model.Property{ID: pid, AttrNo: no, Name: name, ValueType: vt, ChangeClass: model.ChangeSlow, Status: status}
	}
	reg, errs := model.ComposeRegistry(fx.Reg.Definitions(), []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{
		prop("pr.org.physical_server.department", "org.department", orgAttrNo, model.StatusDeprecated),
		prop("pr.org.physical_server.owner", "org.owner", orgAttrNo+1, ""),
	})})
	if len(errs) > 0 {
		t.Fatalf("the model of the test: %v", errs)
	}
	return reg
}

// [REQ-812]
// The value of a deprecated property is read with the object and marked deprecated; a filter on it is refused with its own
// code, and a text search does not look into it. An active property of the same overlay is as any other.
func TestRvtADeprecatedPropertyIsReadMarkedAndNotFilteredOn(t *testing.T) {
	r := newRigWith(t, rvtRetiredOrg)
	b := r.fx.World(2, 2, 3)
	server, _ := r.reg.ObjectTypeByName("PhysicalServer")
	for i := range b.Objects {
		if b.Objects[i].Type == server.ID {
			b.Objects[i].Attrs = map[int]graph.Attr{
				orgAttrNo:     {Value: "Infra Team 1", Grade: model.GradeFact, Basis: model.BasisConfigured, SourceTime: seenAt, SourceRef: "src"},
				orgAttrNo + 1: {Value: "Owner A", Grade: model.GradeFact, Basis: model.BasisConfigured, SourceTime: seenAt, SourceRef: "src"},
			}
		}
	}
	r.apply(b)
	got, err := r.get(GetInput{ObjectID: r.fx.ServerID("SN-000102").String(), Include: []string{IncludeAttributes}}, AllowAll())
	if err != nil {
		t.Fatal(err)
	}
	dept, ok := attrByName(got.Data.Attributes, "org.department")
	owner, ownerOK := attrByName(got.Data.Attributes, "org.owner")
	if !ok || dept.Value != "Infra Team 1" || !dept.Deprecated || !ownerOK || owner.Deprecated {
		t.Fatalf("the values with their marks: %+v", got.Data.Attributes)
	}
	if js(t, owner) == js(t, dept) || !strings.Contains(js(t, dept), `"deprecated":true`) || strings.Contains(js(t, owner), `"deprecated"`) {
		t.Errorf("the mark is in the answer of the deprecated one only: %s %s", js(t, dept), js(t, owner))
	}
	_, err = r.find(FindInput{Common: r.common(), ObjectType: "PhysicalServer", Attributes: []AttrFilter{{Name: "org.department", Op: OpEquals, Values: []string{"Infra Team 1"}}}}, AllowAll())
	if codeOf(err) != CodeDeprecatedFilter || !strings.Contains(err.Error(), "org.department") {
		t.Fatalf("a filter on the deprecated property: %v", err)
	}
	if m, ok := CodeMeaning(CodeDeprecatedFilter); !ok || m == "" {
		t.Errorf("the code has a meaning")
	}
	servers := r.mustFind(FindInput{ObjectType: "PhysicalServer", Attributes: []AttrFilter{{Name: "org.owner", Op: OpEquals, Values: []string{"Owner A"}}}})
	if len(servers.Data.Items) == 0 {
		t.Errorf("a filter on the active property finds the servers")
	}
	if all := r.mustFind(FindInput{Attributes: []AttrFilter{{Name: "org.owner", Op: OpEquals, Values: []string{"Owner A"}}}}); len(all.Data.Items) != len(servers.Data.Items) {
		t.Errorf("over every type, the objects of the types without the property are not matched: %d of %d", len(all.Data.Items), len(servers.Data.Items))
	}
	if a := r.mustFind(FindInput{ObjectType: "PhysicalServer", Text: "infra team"}); len(a.Data.Items) != 0 {
		t.Errorf("a text search does not look into a deprecated property: %v", names(a.Data.Items))
	}
	if a := r.mustFind(FindInput{ObjectType: "PhysicalServer", Text: "owner a"}); len(a.Data.Items) == 0 {
		t.Errorf("a text search looks into the active one")
	}
}
