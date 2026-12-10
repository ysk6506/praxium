package pgstore

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"testing"
)

// qscBrokenQuery is a planner whose query schema has a statement that PostgreSQL refuses.
func qscBrokenQuery(m SchemaModel, kgNo int64) (pgschema.Plan, error) {
	p, err := buildPlan(m, kgNo)
	if err != nil {
		return p, err
	}
	p.Query = append(p.Query, pgschema.Step{Phase: pgschema.InTx, What: pgschema.WhatView, Name: "broken", SQL: "CREATE VIEW broken_view AS SELECT * FROM no_such_table"})
	return p, nil
}

// [REQ-573]
func TestQscAStatementOfTheQuerySchemaThatFailsLeavesTheKGAsItWasForTheMakingAndForTheAdjustment(t *testing.T) {
	st, admin := sxOpen(t)
	ctx := context.Background()
	if _, err := st.createStorageSchema(ctx, sxKG(t, 5), qscModel(t), qscBrokenQuery); err == nil {
		t.Fatal("a KG was made with a query schema that cannot be made")
	}
	if n := sxInt(t, admin, `SELECT count(*) FROM kg_schema_state`); n != 0 {
		t.Errorf("%d records are left by the making that failed", n)
	}
	if _, err := st.CreateStorageSchema(ctx, sxKG(t, 5), qscModel(t)); err != nil {
		t.Fatal(err)
	}
	added := sxProp(t, "pr.machine.rack", "rack", 22, "vt.string", model.ChangeSlow)
	if _, err := st.adjustStorageSchema(ctx, sxKG(t, 5), qscModelNamed(t, "serial", added), qscBrokenQuery); err == nil {
		t.Fatal("a KG was adjusted with a query schema that cannot be made")
	}
	if _, err := st.AdjustStorageSchema(ctx, sxKG(t, 5), qscModelNamed(t, "serial", added)); err != nil {
		t.Fatalf("the adjustment that failed left the KG so that the next cannot be done: %v", err)
	}
}
