package observe_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/devload"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/memstore"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// synth is a small synthetic world for the tests of the second version of the standard model (ADR-0243): objects and links written
// through the real applier on a memory store, which refuses a link whose ends no binding allows, and a walk along link types that
// answers the questions of the decision ("which GPU runs which job for which service"). Every name is made up (example.test).
type synth struct {
	t     *testing.T
	reg   *model.Registry
	st    *memstore.Store
	app   *graph.Applier
	kg    graph.KGID
	batch graph.Batch
	ids   map[string]graph.ObjectID
}

func newSynth(t *testing.T) *synth {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	return newSynthWith(t, reg)
}

// newSynthWith is the synthetic world on a given model (the standard model with an organisation's overlays, for example).
func newSynthWith(t *testing.T, reg *model.Registry) *synth {
	t.Helper()
	store := memstore.New()
	clock := kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(7))
	kg, err := devload.NewKG(context.Background(), store, reg, ids, clock, "synth")
	if err != nil {
		t.Fatal(err)
	}
	app, err := graph.NewApplier(store, reg, graph.NewTestKeyProvider("v2"), clock, ids, graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	return &synth{t: t, reg: reg, st: store, app: app, kg: kg.ID, ids: map[string]graph.ObjectID{}}
}

// obj adds an object of the type with its name; the key is the first identity key whose parts can be given: the name for a name
// property, "ACME" for a manufacturer, the name for any other property, the context objects by the link type of the context.
// attrs are values by property name.
func (s *synth) obj(typeName, name string, ctx map[string]graph.ObjectID, attrs map[string]any) graph.ObjectID {
	s.t.Helper()
	ot, ok := s.reg.ObjectTypeByName(typeName)
	if !ok {
		s.t.Fatalf("no object type %s", typeName)
	}
	var key []graph.KeyPart
	for _, k := range s.reg.IdentityKeys(ot.ID) {
		parts, ok := s.keyParts(k, name, ctx)
		if ok {
			key = parts
			break
		}
	}
	if key == nil {
		s.t.Fatalf("no identity key of %s can be built for %q", typeName, name)
	}
	up := graph.ObjectUpsert{Type: ot.ID, Name: name, Key: key, Attrs: map[int]graph.Attr{}}
	var volatile []graph.VolatileWrite
	for prop, v := range attrs {
		ref, ok := s.propOf(ot.ID, prop)
		if !ok {
			s.t.Fatalf("%s has no property %s", typeName, prop)
		}
		if ref.ChangeClass == model.ChangeDynamic {
			volatile = append(volatile, graph.VolatileWrite{AttrNo: ref.AttrNo, Value: v, Grade: model.GradeFact, Basis: model.BasisConfigured, SeenAt: "2030-01-01T00:00:00Z"})
			continue
		}
		up.Attrs[ref.AttrNo] = graph.Attr{Value: v, Grade: model.GradeFact, Basis: model.BasisConfigured}
	}
	id, err := graph.NewObjectID(up.Type, up.Key)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, w := range volatile {
		w.Object = id
		s.batch.Volatile = append(s.batch.Volatile, w)
	}
	s.batch.Objects = append(s.batch.Objects, up)
	s.ids[name] = id
	return id
}

func (s *synth) propOf(id model.ObjectTypeID, name string) (model.Property, bool) {
	for _, p := range s.reg.EffectiveProperties(id) {
		if p.Name == name {
			return p, true
		}
	}
	return model.Property{}, false
}

func (s *synth) keyParts(k model.IdentityKey, name string, ctx map[string]graph.ObjectID) ([]graph.KeyPart, bool) {
	var parts []graph.KeyPart
	if len(k.Components) == 0 {
		if k.Scheme.String() == "" {
			return nil, false
		}
		return []graph.KeyPart{{Kind: graph.PartScheme, Ref: k.Scheme.String(), Value: "id-" + name}}, true
	}
	for _, c := range k.Components {
		switch {
		case c.Property.String() != "":
			value := name
			if p, ok := s.reg.Property(c.Property); ok && p.Property.Name == "manufacturer" {
				value = "ACME"
			}
			parts = append(parts, graph.KeyPart{Kind: graph.PartProperty, Ref: c.Property.String(), Value: value})
		case c.Context.String() != "":
			obj, ok := ctx[c.Context.String()]
			if !ok {
				return nil, false
			}
			parts = append(parts, graph.KeyPart{Kind: graph.PartContext, Ref: c.Context.String(), Objects: []graph.ObjectID{obj}})
		default:
			return nil, false
		}
	}
	return parts, true
}

// link adds a link by its link type name.
func (s *synth) link(linkName string, src, dst graph.ObjectID) {
	s.t.Helper()
	lt, ok := s.reg.LinkTypeByName(linkName)
	if !ok {
		s.t.Fatalf("no link type %s", linkName)
	}
	s.batch.Links = append(s.batch.Links, graph.LinkUpsert{Type: lt.ID, Src: src, Dst: dst, Grade: model.GradeFact, Basis: model.BasisConfigured})
}

// apply writes what was added; a link no binding allows is an error.
func (s *synth) apply() *synth {
	s.t.Helper()
	ctx := context.Background()
	lease, err := s.app.Acquire(ctx, s.kg)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = s.app.Release(ctx, lease) }()
	if _, err := s.app.Apply(ctx, s.kg, lease, s.batch); err != nil {
		s.t.Fatalf("the synthetic world is refused: %v", err)
	}
	s.batch = graph.Batch{}
	return s
}

// walk follows link types from an object. A step "NAME" follows the links that leave the object, "<NAME" the links that arrive at it.
// It gives the names of the objects at the end of the walk.
func (s *synth) walk(from graph.ObjectID, steps ...string) []string {
	s.t.Helper()
	ctx := context.Background()
	snap, err := s.st.Snapshot(ctx, graph.ReadPoint{KG: s.kg, Kind: graph.ReadLatest})
	if err != nil {
		s.t.Fatal(err)
	}
	cur := []graph.ObjectID{from}
	for _, step := range steps {
		dir, name := graph.Out, step
		if step[0] == '<' {
			dir, name = graph.In, step[1:]
		}
		lt, ok := s.reg.LinkTypeByName(name)
		if !ok {
			s.t.Fatalf("no link type %s", name)
		}
		var next []graph.ObjectID
		for _, id := range cur {
			rows, err := snap.LinksOf(ctx, id, dir)
			if err != nil {
				s.t.Fatal(err)
			}
			for _, r := range rows {
				if r.TypeNo != lt.LinkTypeNo {
					continue
				}
				if dir == graph.Out {
					next = append(next, r.Dst)
				} else {
					next = append(next, r.Src)
				}
			}
		}
		cur = next
	}
	var names []string
	for _, id := range cur {
		row, ok, err := snap.Object(ctx, id)
		if err != nil || !ok {
			s.t.Fatalf("object %v: %v", id, err)
		}
		names = append(names, row.Name)
	}
	return names
}

// want checks that a walk ends at exactly the named objects.
func (s *synth) want(what string, got []string, names ...string) {
	s.t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(names) {
		s.t.Errorf("%s: %v, want %v", what, got, names)
	}
}

// attr reads the value of a property of an object at the latest state.
func (s *synth) attr(id graph.ObjectID, prop string) any {
	s.t.Helper()
	ctx := context.Background()
	snap, err := s.st.Snapshot(ctx, graph.ReadPoint{KG: s.kg, Kind: graph.ReadLatest})
	if err != nil {
		s.t.Fatal(err)
	}
	row, ok, err := snap.Object(ctx, id)
	if err != nil || !ok {
		s.t.Fatalf("object %v: %v", id, err)
	}
	ot, _ := s.reg.ObjectTypeByNo(row.TypeNo)
	p, ok := s.propOf(ot.ID, prop)
	if !ok {
		s.t.Fatalf("%s has no property %s", ot.Name, prop)
	}
	return row.Attrs[p.AttrNo].Value
}
