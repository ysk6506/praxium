package pgstore

import (
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"strings"
	"testing"
)

// [REQ-921]
func TestKgmTheStepsOfTheQuerySchemaAreCutIntoItsSchemasAndAPlanThatMixesThemIsRefused(t *testing.T) {
	m := qscModel(t)
	m.Token = "0123456789ab"
	p, err := buildPlan(m, 7)
	if err != nil {
		t.Fatal(err)
	}
	parts, err := queryParts(p)
	if err != nil {
		t.Fatal(err)
	}
	names := pgschema.QuerySchemaNames(7)
	marks := map[string]bool{}
	steps := 0
	for i, part := range parts {
		if i >= len(names) || part.Name != names[i] || !strings.HasPrefix(part.Mark, queryMarkPrefix) {
			t.Fatalf("the part %d is %s with the mark %q", i, part.Name, part.Mark)
		}
		first := part.steps[0]
		if i > 0 && (first.What != pgschema.WhatSchema || !strings.HasPrefix(first.SQL, "DROP SCHEMA")) {
			t.Errorf("the part %s starts with %s %s", part.Name, first.What, first.Name)
		}
		if last := part.steps[len(part.steps)-1]; last.What != pgschema.WhatGrant || last.Name != part.Name {
			t.Errorf("the part %s ends with %s %s", part.Name, last.What, last.Name)
		}
		marks[part.Mark] = true
		steps += len(part.steps)
	}
	if len(parts) != len(names) || len(marks) != len(names) || steps != len(p.Query) || parts[0].steps[0].What != pgschema.WhatRows {
		t.Errorf("%d parts, %d marks, %d of %d steps, the first part starts with %s", len(parts), len(marks), steps, len(p.Query), parts[0].steps[0].What)
	}
	again, _ := queryParts(p)
	for i := range again {
		if again[i].Mark != parts[i].Mark {
			t.Errorf("the mark of %s is not the same the second time", parts[i].Name)
		}
	}
	schema := func(name string) pgschema.Step {
		return pgschema.Step{What: pgschema.WhatSchema, Name: name, SQL: "CREATE SCHEMA " + name}
	}
	for _, c := range []struct {
		what  string
		query []pgschema.Step
	}{
		{"no schema", []pgschema.Step{{What: pgschema.WhatRows, Name: "model_type", SQL: "SELECT 1"}}},
		{"a schema twice", []pgschema.Step{schema("q_a"), schema("q_b"), schema("q_a")}},
		{"a step at first", []pgschema.Step{{What: pgschema.WhatView, Name: "v", SQL: "SELECT 1"}}},
	} {
		if _, err := queryParts(pgschema.Plan{Query: c.query}); kernel.CodeOf(err) != kernel.CodeInternal {
			t.Errorf("%s: %v", c.what, err)
		}
	}
}
