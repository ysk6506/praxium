package pgstore

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"testing"
)

func TestAStorageSchemaThatFailsHalfWayLeavesNoSchemaAndNoRecord(t *testing.T) {
	ctx := context.Background()
	st, admin := sxOpen(t)
	m := sxSmall(t, sxSearch(1, 10))
	whole, err := buildPlan(m, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []int{1, len(whole.Steps) / 2, len(whole.Steps) - 1} {
		broken := func(m SchemaModel, no int64) (pgschema.Plan, error) {
			p, err := buildPlan(m, no)
			p.Steps[at].SQL = "CREATE TABLE (("
			return p, err
		}
		kg := sxKG(t, 100+at)
		if _, err := st.createStorageSchema(ctx, kg, m, broken); err == nil {
			t.Fatalf("a broken step %d went through", at)
		}
		if n := sxInt(t, admin, `SELECT count(*) FROM pg_namespace WHERE nspname ~ '^s_[0-9]+$'`); n != 0 {
			t.Fatalf("step %d: %d storage schemas are left", at, n)
		}
		if n := sxInt(t, admin, `SELECT count(*) FROM kg_schema_state`); n != 0 {
			t.Fatalf("step %d: %d records are left", at, n)
		}
	}
	failing := func(SchemaModel, int64) (pgschema.Plan, error) {
		return pgschema.Plan{}, kernel.Errorf(kernel.CodeInternal, "no plan")
	}
	if _, err := st.createStorageSchema(ctx, sxKG(t, 5), m, failing); err == nil {
		t.Fatal("a plan that failed made a schema")
	}
	late := func(m SchemaModel, no int64) (pgschema.Plan, error) {
		p, err := buildPlan(m, no)
		p.Steps[0].Phase = pgschema.Concurrent
		return p, err
	}
	if _, err := st.createStorageSchema(ctx, sxKG(t, 6), m, late); err == nil {
		t.Fatal("a step of the wrong phase ran")
	}
	if _, err := st.CreateStorageSchema(ctx, sxKG(t, 8), m); err != nil {
		t.Fatalf("a good one after the broken ones: %v", err)
	}
}
