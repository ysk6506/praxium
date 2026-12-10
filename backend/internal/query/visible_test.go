package query

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-1293]
// Which of some objects a caller may read is the judgement every read of an object makes: the type, and the values of the scope keys of the object. An
// object that is not there is not one of them.
func TestVisibleObjectsAreJudgedByTheTypeAndTheScopeKeys(t *testing.T) {
	label := func(t *testing.T, f *graph.Fixture) *model.Registry {
		return variantRegistry(t, f, func(p *model.Property) { p.ScopeKey = p.AttrNo == 35 })
	}
	r := newRigWith(t, label)
	b := r.world()
	rack, _ := r.reg.ObjectTypeByName("Rack")
	var alpha, all []graph.ObjectID
	for i, o := range b.Objects {
		id, err := graph.NewObjectID(o.Type, o.Key)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, id)
		if o.Type == rack.ID {
			l := []string{"alpha", "beta"}[i%2]
			b.Objects[i].Attrs[35] = graph.Attr{Value: l, Grade: model.GradeFact, Basis: model.BasisConfigured}
			if l == "alpha" {
				alpha = append(alpha, id)
			}
		}
	}
	r.apply(b)
	ctx := r.ctx
	gone := r.fx.ServerID("never-made")

	whole, err := r.eng.Visible(ctx, "main", AllowAll(), append([]graph.ObjectID{gone}, all...))
	if err != nil || len(whole) != len(all) {
		t.Fatalf("a caller that reads everything reads what is there and nothing else: %d of %d, %v", len(whole), len(all), err)
	}
	cond := NewGrants(r.reg, true, Grant{Types: []Selector{{Kind: "type", Ref: "Rack"}}, Conditions: map[string][]string{"domain_scope_label": {"alpha"}}})
	got, err := r.eng.Visible(ctx, "main", cond, all)
	if err != nil || len(got) != len(alpha) {
		t.Fatalf("a caller of one label reads the racks of it: %v of %v, %v", got, alpha, err)
	}
	for _, id := range got {
		if !containsObject(alpha, id) {
			t.Fatalf("%s is not an object of the label", id)
		}
	}
	typed := NewGrants(r.reg, false, Grant{Types: []Selector{{Kind: "type", Ref: "Site"}}})
	got, err = r.eng.Visible(ctx, "main", typed, all)
	if err != nil || len(got) == 0 || len(got) >= len(all) {
		t.Fatalf("a caller of one type reads the objects of it: %d of %d, %v", len(got), len(all), err)
	}
	if none, err := r.eng.Visible(ctx, "main", NewGrants(r.reg, true), all); err != nil || len(none) != 0 {
		t.Fatalf("no grant, no object: %v %v", none, err)
	}
}

func containsObject(list []graph.ObjectID, id graph.ObjectID) bool {
	for _, x := range list {
		if x == id {
			return true
		}
	}
	return false
}
