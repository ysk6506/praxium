package pgschema_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// scopedPlan is the plan of the standard model with the property domain_scope_label as a scope key on the types that have it, and of the model as it is.
func scopedPlan(t *testing.T, scoped bool) pgschema.Plan {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	if !scoped {
		// The standard model has scope keys since ADR-0243 (the types of the planning and the scheduler). A model with none is made by taking them off.
		defs := reg.Definitions().Clone()
		for i := range defs.ObjectTypes {
			for j := range defs.ObjectTypes[i].Properties {
				defs.ObjectTypes[i].Properties[j].ScopeKey = false
			}
		}
		if reg, err = model.NewRegistry(defs); err != nil {
			t.Fatal(err)
		}
	}
	if scoped {
		defs := reg.Definitions().Clone()
		for i := range defs.ObjectTypes {
			for j := range defs.ObjectTypes[i].Properties {
				defs.ObjectTypes[i].Properties[j].ScopeKey = false
			}
		}
		for i := range defs.Traits {
			for j := range defs.Traits[i].Properties {
				defs.Traits[i].Properties[j].ScopeKey = defs.Traits[i].Properties[j].AttrNo == 35
			}
		}
		if reg, err = model.NewRegistry(defs); err != nil {
			t.Fatal(err)
		}
	}
	search, err := pgschema.DefaultSearchSet(reg)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := pgschema.Build(reg, pgschema.Options{KGNo: 7, Search: search, InstallToken: qscToken})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// [REQ-165] A model with no scope key has no scoped schema: the plan is what it was. A model with one has the scoped sets, with the row scope in them and in no other schema.
func TestScopedSchemasExistOnlyWhereTheModelHasAScopeKey(t *testing.T) {
	plain := scopedPlan(t, false)
	for _, s := range plain.Query {
		if strings.Contains(s.SQL, pgschema.RowScopeSetting) || strings.HasSuffix(schemaOf(s.Name), "_r") || strings.HasSuffix(schemaOf(s.Name), "_r_w") {
			t.Fatalf("a model with no scope key has the row scope in %s %s", s.What, s.Name)
		}
	}
	scoped := scopedPlan(t, true)
	if len(scoped.Query) <= len(plain.Query) {
		t.Fatalf("the scoped sets add steps: %d against %d", len(scoped.Query), len(plain.Query))
	}
	want := map[string]bool{}
	for _, n := range pgschema.ScopedSchemaNames(7) {
		want[n] = false
	}
	usual := map[string]bool{}
	for _, n := range pgschema.QuerySchemaNames(7) {
		usual[n] = true
	}
	for _, s := range scoped.Query {
		if _, ok := want[schemaOf(s.Name)]; ok {
			want[schemaOf(s.Name)] = true
		}
	}
	for n, made := range want {
		if !made {
			t.Errorf("the scoped schema %s is not made", n)
		}
	}
	scopeSteps := 0
	for _, s := range scoped.Query {
		if !strings.Contains(s.SQL, pgschema.RowScopeSetting) {
			continue
		}
		scopeSteps++
		in := false
		for _, n := range pgschema.ScopedSchemaNames(7) {
			if schemaOf(s.Name) == n {
				in = true
			}
		}
		if !in {
			t.Errorf("a step of the usual set holds the row scope: %s %s", s.What, s.Name)
		}
		if strings.Contains(s.SQL, "CREATE VIEW") && !strings.Contains(s.SQL, "security_barrier") {
			t.Errorf("a view that reads the row scope is no security barrier: %s", s.Name)
		}
	}
	if scopeSteps == 0 {
		t.Error("no step reads the row scope")
	}
	// the usual views of the two plans are the same text: a caller with no scope pays nothing
	byName := map[string]string{}
	for _, s := range plain.Query {
		byName[s.What+" "+s.Name] = s.SQL
	}
	for _, s := range scoped.Query {
		if old, ok := byName[s.What+" "+s.Name]; ok && s.What == pgschema.WhatView && usual[schemaOf(s.Name)] && old != s.SQL {
			t.Errorf("the usual view %s differs by the scope key", s.Name)
		}
	}
}

// schemaOf is the schema of the name of a step ("schema.object"), or the name when it has no dot.
func schemaOf(name string) string {
	schema, _, _ := strings.Cut(name, ".")
	return schema
}
