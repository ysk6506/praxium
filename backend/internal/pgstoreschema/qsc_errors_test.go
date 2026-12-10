package pgstoreschema

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"testing"
)

// [REQ-573]
func TestQscATokenThatIsNotOneOfTheInstallationRefusesEveryWayToMakeAdjustOrDropTheQuerySchema(t *testing.T) {
	st, admin := pgstorerig.SxOpen(t)
	ctx := context.Background()
	if _, err := st.CreateStorageSchema(ctx, pgstorerig.SxKG(t, 1), pgstorerig.QscModel(t)); err != nil {
		t.Fatal(err)
	}
	pgstorerig.SxRun(t, admin, `ALTER TABLE install_token DROP CONSTRAINT install_token_token_check`)
	pgstorerig.SxRun(t, admin, `UPDATE install_token SET token = 'NOT-A-TOKEN'`)
	added := pgstorerig.SxProp(t, "pr.machine.rack", "rack", 22, "vt.string", model.ChangeSlow)
	if _, err := st.CreateStorageSchema(ctx, pgstorerig.SxKG(t, 2), pgstorerig.QscModel(t)); err == nil {
		t.Error("a KG is made with a token that is not one")
	}
	if _, err := st.AdjustStorageSchema(ctx, pgstorerig.SxKG(t, 1), pgstorerig.QscModelNamed(t, "serial", added)); err == nil {
		t.Error("a KG is adjusted with a token that is not one")
	}
	if err := st.DropStorageSchema(ctx, pgstorerig.SxKG(t, 1)); err == nil {
		t.Error("a schema is dropped with a token that is not one")
	}
	if err := st.DeleteKG(ctx, pgstorerig.SxKG(t, 1)); err == nil {
		t.Error("a KG is deleted with a token that is not one")
	}
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'q\_%'`); n == 0 {
		t.Error("the query schemas went away with the drop that was refused")
	}
}

// [REQ-573]
func TestQscTheStepsOfTheQuerySchemaFailInATransactionThatIsOverAndAPlanWithoutThemDoesNothing(t *testing.T) {
	_, admin := pgstorerig.SxOpen(t)
	ctx := context.Background()
	tx, err := admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pgstore.RunQuerySteps(ctx, tx, pgschema.Plan{}); err != nil {
		t.Errorf("a plan without a query schema: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := pgstore.ReadInstallToken(ctx, tx); err == nil {
		t.Error("the token is read in a transaction that is over")
	}
	if err := pgstore.EnsureQueryRoles(ctx, tx, []string{"pq_qsc_none"}); err == nil {
		t.Error("the roles are made in a transaction that is over")
	}
	if err := pgstore.DropQuerySchema(ctx, tx, 9); err == nil {
		t.Error("the schemas are dropped in a transaction that is over")
	}
	if err := pgstore.RunQuerySteps(ctx, tx, pgschema.Plan{Query: []pgschema.Step{{SQL: "SELECT 1"}}, Roles: []string{"pq_qsc_none"}}); err == nil {
		t.Error("the steps run in a transaction that is over")
	}
}
