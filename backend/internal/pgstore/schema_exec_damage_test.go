package pgstore

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"testing"
)

func TestAnAdjustmentThatCannotMakeATableOrBuildAnIndexLeavesTheSchemaUsable(t *testing.T) {
	ctx := context.Background()
	st, admin := sxOpen(t)
	kg := sxKG(t, 42)
	rec, err := st.CreateStorageSchema(ctx, kg, sxSmall(t, sxSearch(1, 10)))
	if err != nil {
		t.Fatal(err)
	}
	sxRun(t, admin, `CREATE TABLE `+pgschema.Qualified(rec.Schema(), "t_3")+` (a int)`)
	before := sxSnapshot(t, admin, rec.Schema())
	if _, err := st.AdjustStorageSchema(ctx, kg, sxSmall(t, sxSearch(1, 10), "type")); err == nil {
		t.Fatal("a table that is in the way was made")
	}
	if sxSnapshot(t, admin, rec.Schema()) != before {
		t.Fatal("the failed adjustment left something")
	}
	failing := func(SchemaModel, int64) (pgschema.Plan, error) {
		return pgschema.Plan{}, kernel.Errorf(kernel.CodeInternal, "no plan")
	}
	if _, err := st.adjustStorageSchema(ctx, kg, sxSmall(t, sxSearch(1, 10)), failing); err == nil {
		t.Fatal("a plan that failed adjusted a schema")
	}
	sxRow(t, admin, rec.Schema(), "t_1", 1, `{"11":{"v":"not a number"}}`)
	more := sxSmall(t, sxSearch(1, 10, 1, 11))
	for i := 0; i < 2; i++ {
		if _, err := st.AdjustStorageSchema(ctx, kg, more); err == nil {
			t.Fatalf("run %d built an index on text that is not a number", i)
		}
		if sxText(t, admin, `SELECT state FROM kg_schema_state`) != "index_pending" {
			t.Fatalf("run %d: the state is not index_pending", i)
		}
	}
	if _, err := st.FinishStorageStats(ctx, kg, more); err != nil {
		t.Fatalf("a schema whose statistics are made: %v", err)
	}
}
