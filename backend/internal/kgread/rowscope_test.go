package kgread_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The row scope that the queries run in (ADR-0204) and the read filter of the snapshots are made of the same grants and must judge every object alike.

// scopedRegistry is the registry of the fixture with the property 35 (a label of a domain) as a scope key.
func scopedRegistry(t *testing.T, w *world) *model.Registry {
	t.Helper()
	defs := w.fx.Reg.Definitions().Clone()
	mark := func(props []model.Property) {
		for i := range props {
			props[i].ScopeKey = props[i].AttrNo == 35
		}
	}
	for i := range defs.ObjectTypes {
		mark(defs.ObjectTypes[i].Properties)
	}
	for i := range defs.Traits {
		mark(defs.Traits[i].Properties)
	}
	reg, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// [REQ-165] A subject whose grants cut the rows by conditions runs in the lowest cap of its grants with a row scope; one who reads some grant whole has none.
func TestQueryStandingOfConditionedGrants(t *testing.T) {
	w := newWorld(t)
	w.svc.Registry = scopedRegistry(t, w)
	ctx := context.Background()
	subject := w.req("main").Subject
	cond := access.Scope{Conditions: map[string][]string{"domain_scope_label": {"alpha"}}}

	w.withGrants(book{grants: []access.Grant{viewerGrant(cond, access.GradeRestricted)}})
	st, ok, p := w.svc.QueryStanding(ctx, subject, "main")
	if p != nil || !ok || st.Scope == nil || st.Grade != model.SensitivityRestricted {
		t.Fatalf("a conditioned grant runs in a scope: %+v %v %+v", st, ok, p)
	}
	if _, whole, _ := w.svc.QueryGrade(ctx, subject, "main"); whole {
		t.Error("a conditioned grant covers no object whole: there is no grade of the whole KG")
	}

	g2 := viewerGrant(access.Scope{}, access.GradeOpen)
	g2.ID = "g-2"
	w.withGrants(book{grants: []access.Grant{viewerGrant(cond, access.GradeConfidential), g2}})
	st, ok, p = w.svc.QueryStanding(ctx, subject, "main")
	if p != nil || !ok || st.Scope != nil || st.Grade != model.SensitivityOpen {
		t.Fatalf("a grant with no condition reads every row: %+v %v %+v", st, ok, p)
	}

	types := access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}
	w.withGrants(book{grants: []access.Grant{viewerGrant(types, access.GradeOpen)}})
	if _, ok, _ = w.svc.QueryStanding(ctx, subject, "main"); ok {
		t.Error("a grant of types alone runs no query: the snapshots serve it")
	}

	w.withGrants(book{grants: nil})
	if st, ok, _ = w.svc.QueryStanding(ctx, subject, "main"); !ok || st.Scope != nil {
		t.Errorf("an install with no grants reads as before: %+v %v", st, ok)
	}
}

// [REQ-165] The row scope and the read filter of the snapshots say the same of every type and value, for rules of types, layers, one condition and several grants.
func TestRowScopeAndReadFilterAreOneJudgement(t *testing.T) {
	w := newWorld(t)
	reg := scopedRegistry(t, w)
	w.svc.Registry = reg
	ctx := context.Background()
	subject := w.req("main").Subject
	rack, _ := reg.ObjectTypeByName("Rack")
	label := func(c ...string) access.Scope {
		return access.Scope{Conditions: map[string][]string{"domain_scope_label": c}}
	}
	typed := func(kind, id string, c ...string) access.Scope {
		s := label(c...)
		if len(c) == 0 {
			s = access.Scope{}
		}
		s.Members = []access.Member{{Kind: kind, ID: id}}
		return s
	}
	sets := map[string][]access.Scope{
		"one label":                {label("alpha")},
		"two labels":               {label("alpha", "beta")},
		"a label of a type":        {typed(access.MemberType, "Rack", "alpha")},
		"a label of a layer":       {typed(access.MemberLayer, string(rack.Layer), "beta")},
		"a type whole and a label": {typed(access.MemberType, "Site"), label("alpha")},
		"a key no type has":        {{Conditions: map[string][]string{"nope": {"alpha"}}}},
		"a type that is unknown":   {typed(access.MemberType, "Nope", "alpha")},
	}
	for name, scopes := range sets {
		var grants []access.Grant
		for i, sc := range scopes {
			g := viewerGrant(sc, access.GradeOpen)
			g.ID = string(rune('a' + i))
			grants = append(grants, g)
		}
		w.withGrants(book{grants: grants})
		st, ok, p := w.svc.QueryStanding(ctx, subject, "main")
		if p != nil || !ok {
			t.Fatalf("%s: %+v %v", name, p, ok)
		}
		filter, p := w.svc.ReadFilter(ctx, w.req("main"))
		if p != nil {
			t.Fatal(p)
		}
		sawAllowed, sawHidden := false, false
		for _, ot := range reg.ObjectTypes() {
			slots := reg.ScopeSlots(ot.ID)
			for _, v := range []string{"alpha", "beta", "gamma", ""} {
				var values []*string
				keys := map[string]string{}
				for range slots {
					if v == "" {
						values = append(values, nil)
					} else {
						vv := v
						values = append(values, &vv)
						keys["domain_scope_label"] = v
					}
				}
				var allowed bool
				if st.Scope != nil {
					allowed = st.Scope.Allows(ot.TypeNo, values)
				} else {
					allowed = true
				}
				sawAllowed, sawHidden = sawAllowed || allowed, sawHidden || !allowed
				if got := filter.Decide(query.Target{Type: ot, ScopeKeys: keys}).Visible; got != allowed {
					t.Errorf("%s: type %s value %q: the row scope says %v, the read filter %v", name, ot.Name, v, allowed, got)
				}
			}
		}
		if name == "one label" && !(sawAllowed && sawHidden) {
			t.Errorf("%s: the judgement was not tried both ways", name)
		}
	}
}
