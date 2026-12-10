package pgstoremake

import (
	"context"
	"database/sql"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"testing"
	"time"
)

// pxtExtendFits makes the KG of number no from the standard model and extends it to the model at the limits of the organisation
// properties (a hundred on each of nine object types and on the trait every type has, a thousand in all; ADR-0142 decision 25),
// counting the locks every transaction of the extension holds at its end, when it holds all it took: none may hold more than limit.
// Then it takes the marks of the query schemas away and extends the KG to the same model again, so that every query schema is made
// again, and logs how long each took: a query of SQL on a query schema waits for the transaction of that schema at most.
func pxtExtendFits(t *testing.T, st *pgstore.Store, admin *sql.DB, limit, no int) {
	t.Helper()
	ctx := context.Background()
	kg := pgstorerig.PgsrcKG(t, st, admin, no, 0)
	org := pgstorerig.PxtOrgOf(t, len(pgstorerig.PxtTargets), 100)
	if n := pxtOrgCount(org); n != model.MaxOrgProperties {
		t.Fatalf("the model at the limits has %d organisation properties", n)
	}
	steps := map[string]int{}
	most := map[string]int{}
	var took []time.Duration
	var last time.Time
	st.SchemaSeen = func(_ context.Context, step string, tx *sql.Tx) error {
		n := igrHeldLocks(t, tx)
		steps[step]++
		most[step] = max(most[step], n)
		if n > limit {
			t.Errorf("a transaction of the step %q of the extension holds %d locks, more than %d", step, n, limit)
		}
		now := pgstorerig.QscClock(t, tx)
		took, last = append(took, now.Sub(last)), now
		return nil
	}
	defer func() { st.SchemaSeen = nil }()
	last = pgstorerig.QscClock(t, admin)
	if _, err := st.ExtendStorageSchema(ctx, kg, org); err != nil {
		t.Fatal(err)
	}
	names := pgschema.QuerySchemaNames(int64(no))
	t.Logf("extending a KG to the model of 1000 organisation properties: the most locks a transaction held, by step: %v (transactions: %v); "+
		"the transactions took %v", most, steps, took)
	if steps[pgstore.SchemaStepAdjust] != 1 || steps[pgstore.SchemaStepQuery] != len(names) || steps[pgstore.SchemaStepFresh] != 0 {
		t.Errorf("extending a KG ran the transactions %v", steps)
	}
	for _, name := range names {
		pgstorerig.SxRun(t, admin, `COMMENT ON SCHEMA `+pgschema.QuoteIdent(name)+` IS NULL`)
	}
	clear(steps)
	clear(most)
	took = nil
	last = pgstorerig.QscClock(t, admin)
	if _, err := st.ExtendStorageSchema(ctx, kg, org); err != nil {
		t.Fatal(err)
	}
	t.Logf("making the query schemas of the same model again: the most locks a transaction held, by step: %v (transactions: %v); "+
		"the first transaction and each query schema took %v", most, steps, took)
	if steps[pgstore.SchemaStepQuery] != len(names) {
		t.Errorf("making the query schemas again ran the transactions %v", steps)
	}
}

// pxtOrgCount is the number of the organisation properties of a model: those the traits and the object types have of their own.
func pxtOrgCount(m pgstore.SchemaModel) int {
	defs := m.Registry.Definitions()
	n := 0
	for _, tr := range defs.Traits {
		for _, p := range tr.Properties {
			if p.AttrNo >= model.OrgNumberBase {
				n++
			}
		}
	}
	for _, o := range defs.ObjectTypes {
		for _, p := range o.Properties {
			if p.AttrNo >= model.OrgNumberBase {
				n++
			}
		}
	}
	return n
}
