package pgschema_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// rvtPlanWithYear is the plan of the query schema of the standard model with two organization properties on the physical server,
// the department and the year, the year with the status given.
func rvtPlanWithYear(t *testing.T, status model.Status) []pgschema.Step {
	t.Helper()
	std, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	dept := prop(t, "pr.org.physical_server.department", "org.department", model.OrgNumberBase, "vt.string", model.ChangeSlow)
	year := prop(t, "pr.org.physical_server.year", "org.year", model.OrgNumberBase+1, "vt.integer", model.ChangeSlow)
	year.Status = status
	reg, errs := model.ComposeRegistry(std, []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{dept, year})})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	plan, err := pgschema.Build(reg, pgschema.Options{KGNo: 7, Search: pgschema.NewSearchSet(), InstallToken: qscToken})
	if err != nil {
		t.Fatal(err)
	}
	return plan.Query
}

// rvtSQLOf joins the statements of the steps of one kind and name, in every query schema (a step is named <schema>.<name>).
func rvtSQLOf(steps []pgschema.Step, what, name string) string {
	var out []string
	for _, s := range steps {
		if s.What == what && (s.Name == name || strings.HasSuffix(s.Name, "."+name)) {
			out = append(out, s.SQL)
		}
	}
	return strings.Join(out, "\n")
}

// [REQ-812]
// The views and the functions of the types leave a deprecated property out, with its comment and its entry of the provenance.
// The description of the model keeps it, so the common view attribute and the detail of an object
// still read its value, and an active property of the same overlay is a column as before.
func TestRvtTheQuerySchemaLeavesADeprecatedPropertyOutOfTheViewsOfTheTypes(t *testing.T) {
	active, retired := rvtPlanWithYear(t, model.StatusActive), rvtPlanWithYear(t, model.StatusDeprecated)
	view := pgschema.TypeViewName("PhysicalServer")
	for _, c := range []struct{ what, name string }{
		{pgschema.WhatView, view}, {pgschema.WhatFunction, pgschema.AtFunctionName(view)},
	} {
		before, after := rvtSQLOf(active, c.what, c.name), rvtSQLOf(retired, c.what, c.name)
		if before == "" || !strings.Contains(before, `"org.year"`) || !strings.Contains(before, `"org.department"`) {
			t.Fatalf("%s %s of the active year:\n%.300s", c.what, c.name, before)
		}
		if strings.Contains(after, `"org.year"`) || strings.Contains(after, "'org.year'") || !strings.Contains(after, `"org.department"`) {
			t.Errorf("%s %s keeps the deprecated year:\n%.300s", c.what, c.name, after)
		}
	}
	if comments := rvtSQLOf(retired, pgschema.WhatView, view); strings.Contains(comments, "COMMENT ON COLUMN") && strings.Contains(comments, "org.year") {
		t.Errorf("a comment of a column that is not there: %.300s", comments)
	}
	rows := rvtSQLOf(retired, pgschema.WhatRows, pgschema.TableModelAttribute)
	if !strings.Contains(rows, "'org.year'") || !strings.Contains(rows, "'org.department'") {
		t.Errorf("the description of the model keeps both:\n%.300s", rows)
	}
	for _, name := range []string{pgschema.ViewAttribute, pgschema.FuncObjectDetail} {
		if rvtSQLOf(active, pgschema.WhatView, name)+rvtSQLOf(active, pgschema.WhatFunction, name) !=
			rvtSQLOf(retired, pgschema.WhatView, name)+rvtSQLOf(retired, pgschema.WhatFunction, name) {
			t.Errorf("%s is the same for both, as it reads the description of the model", name)
		}
	}
	if rvtPlanHash(t, active) == rvtPlanHash(t, retired) {
		t.Errorf("the statements differ, so the query schema is made again")
	}
}

// rvtPlanHash is a hash of the statements of the steps, in their order.
func rvtPlanHash(t *testing.T, steps []pgschema.Step) kernel.Hash {
	t.Helper()
	var sql []string
	for _, s := range steps {
		sql = append(sql, s.What+" "+s.Name+" "+s.SQL)
	}
	h, err := kernel.ContentHash(sql)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// [REQ-812]
// The query schemas a KG has, which a reader of a view names, are the ones the plan makes, each once, in the order of the plan.
func TestRvtTheQuerySchemasOfAKGAreTheOnesThePlanMakes(t *testing.T) {
	var made []string
	for _, s := range rvtPlanWithYear(t, model.StatusDeprecated) {
		if s.What == pgschema.WhatSchema && (len(made) == 0 || made[len(made)-1] != s.Name) {
			made = append(made, s.Name)
		}
	}
	// The standard model has scope keys (ADR-0243), so the plan also makes the scoped schemas.
	names := append(pgschema.QuerySchemaNames(7), pgschema.ScopedSchemaNames(7)...)
	if strings.Join(made, ",") != strings.Join(names, ",") || len(names) != 12 || names[0] != pgschema.QuerySchemaName(7, model.SensitivityOpen, false) {
		t.Errorf("the plan makes %v, the names are %v", made, names)
	}
}
