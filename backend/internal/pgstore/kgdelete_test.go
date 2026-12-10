package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"testing"
)

// errKgdStop is the error a test stops a delete with, as a server that dies there.
var errKgdStop = errors.New("the server stops here")

// kgdOpen opens a store of the light model (no query schema) on a new database the migrations ran on, and a connection to look
// at it; it returns the DSN too, for a second server.
func kgdOpen(t *testing.T) (*Store, *sql.DB, string) {
	t.Helper()
	dsn := pgconn.NewMigratedTestDatabase(t)
	st := kgdServer(t, dsn)
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	return st, admin, dsn
}

// kgdServer opens another store of the light model on the database.
func kgdServer(t *testing.T, dsn string) *Store {
	t.Helper()
	models, err := StandardModels(false)
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(context.Background(), Config{DSN: dsn, Models: models, LeaseClock: LeaseClockCaller})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// kgdSharedRows names the tables of the shared schema that hold a row of the KG, as table:count, and kgdKeyed is every table of the
// shared schema that has a column kg_id.
func kgdSharedRows(t *testing.T, admin *sql.DB, kg graph.KGID) []string {
	t.Helper()
	rows, err := admin.Query(`SELECT c.table_name FROM information_schema.columns c JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		WHERE c.table_schema = 'public' AND c.column_name = 'kg_id' AND t.table_type = 'BASE TABLE' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	noErr(t, "rows", rows.Err())
	_ = rows.Close()
	var held []string
	for _, n := range names {
		if c := sxInt(t, admin, `SELECT count(*) FROM public.`+n+` WHERE kg_id = $1`, kg.String()); c > 0 {
			held = append(held, n)
		}
	}
	return held
}

// [REQ-630]
func TestKgdTheChangeRecordsAreInTheStorageSchemaOfTheKGAndADeleteLeavesRowsOfThatKGInNoTableOfTheSharedSchema(t *testing.T) {
	r := v2wRigOf(t, graph.Options{ChunkRows: 7})
	r.v2wApply(t, r.fx.World(1, 1, 1))
	r.v2wApply(t, r.fx.World(1, 2, 2))
	schema := r.a.rec.Schema()
	for _, table := range []string{pgschema.TableChangeBatch, pgschema.TableChangeEntry, pgschema.TableLightChange, pgschema.TableObjectIdentifier,
		pgschema.TableIdentityEvent, pgschema.TableIngestOrder} {
		if sxInt(t, r.admin, `SELECT count(*) FROM pg_tables WHERE schemaname = $1 AND tablename = $2`, schema, table) != 1 {
			t.Errorf("the storage schema %s has no table %s", schema, table)
		}
		if sxInt(t, r.admin, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename = $1`, table) != 0 {
			t.Errorf("the shared schema has a table %s, whose rows grow with the rows of the KG", table)
		}
	}
	if n := sxInt(t, r.admin, `SELECT count(*) FROM `+r.v2wTable(pgschema.TableChangeEntry)); n == 0 {
		t.Fatal("the applies wrote no change entries")
	}
	held := kgdSharedRows(t, r.admin, r.kg.ID)
	if len(held) == 0 || len(held) > 6 {
		t.Fatalf("the KG has rows in %d tables of the shared schema (%v): a fixed small number is the rule", len(held), held)
	}
	noErr(t, "delete", r.st.DeleteKG(r.ctx, r.kg.ID))
	if sxInt(t, r.admin, `SELECT count(*) FROM pg_namespace WHERE nspname = $1`, schema) != 0 {
		t.Error("the storage schema of the KG is still there after the delete")
	}
	if left := kgdSharedRows(t, r.admin, r.kg.ID); len(left) != 0 {
		t.Errorf("rows of the deleted KG are left in %v", left)
	}
}
