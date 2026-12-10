package pgstoremake

import (
	"context"
	"database/sql"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"testing"
	"time"
)

func sxOps(st *pgstore.Store, kg graph.KGID, m pgstore.SchemaModel) map[string]func() error {
	ctx := context.Background()
	return map[string]func() error{
		"create": func() error { _, err := st.CreateStorageSchema(ctx, kg, m); return err },
		"adjust": func() error { _, err := st.AdjustStorageSchema(ctx, kg, m); return err },
		"stats":  func() error { _, err := st.FinishStorageStats(ctx, kg, m); return err },
		"drop":   func() error { return st.DropStorageSchema(ctx, kg) },
		"read":   func() error { _, err := st.StorageSchema(ctx, kg); return err },
		"check":  func() error { return st.CheckStorageSchema(ctx, kg, m) },
	}
}

func TestTheSchemaExecutorFailsWithAnErrorOnAClosedPoolAndOnDamagedRecords(t *testing.T) {
	ctx := context.Background()
	st, admin := pgstorerig.SxOpen(t)
	kg := pgstorerig.SxKG(t, 40)
	m := sxSmall(t, sxSearch(1, 10))
	if _, err := st.CreateStorageSchema(ctx, kg, m); err != nil {
		t.Fatal(err)
	}
	pgstorerig.SxRun(t, admin, `UPDATE kg_schema_state SET manifest = '[]'::jsonb`)
	for name, op := range sxOps(st, kg, m) {
		if err := op(); err == nil {
			t.Errorf("%s with a manifest that cannot be read: no error", name)
		}
	}
	pgstorerig.SxRun(t, admin, `UPDATE kg_schema_state SET manifest = '{}'::jsonb`)
	pgstorerig.SxRun(t, admin, `ALTER TABLE kg_schema_state RENAME TO kg_schema_state_away`)
	for name, op := range sxOps(st, kg, m) {
		if err := op(); err == nil || kernel.CodeOf(err) == kernel.CodeNotFound {
			t.Errorf("%s with the table of records gone: %v", name, err)
		}
	}
	pgstorerig.SxRun(t, admin, `ALTER TABLE kg_schema_state_away RENAME TO kg_schema_state`)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for name, op := range sxOps(st, kg, m) {
		if err := op(); err == nil {
			t.Errorf("%s on a closed pool: no error", name)
		}
	}
}

func TestARunThatCannotGetTheLockOfTheSchemaWorkGivesUpWithAnError(t *testing.T) {
	ctx := context.Background()
	dsn := pgstore.NewTestDatabase(t)
	st, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, Limits: map[pgstore.Role]pgstore.Limits{pgconn.RoleMigration: {Statement: time.Minute, LockWait: 30 * time.Millisecond, IdleInTx: time.Minute}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	kg := pgstorerig.SxKG(t, 41)
	m := sxSmall(t, sxSearch(1, 10))
	if _, err := st.CreateStorageSchema(ctx, kg, m); err != nil {
		t.Fatal(err)
	}
	holder, err := admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	if _, err := holder.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, pgstore.SchemaLockPrefix+kg.String()); err != nil {
		t.Fatal(err)
	}
	for name, op := range sxOps(st, kg, m) {
		if name == "read" || name == "check" {
			continue
		}
		if err := op(); err == nil {
			t.Errorf("%s got through a lock that another run holds", name)
		}
	}
}

func TestStatisticsThatCannotBeMadeAndATableThatIsInUseStopTheirRunWithAnError(t *testing.T) {
	ctx := context.Background()
	dsn := pgstore.NewTestDatabase(t)
	st, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, Limits: map[pgstore.Role]pgstore.Limits{pgconn.RoleMigration: {Statement: time.Minute, LockWait: 30 * time.Millisecond, IdleInTx: time.Minute}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	kg := pgstorerig.SxKG(t, 43)
	m := sxSmall(t, sxSearch(1, 10))
	m.WithStats = false
	rec, err := st.CreateStorageSchema(ctx, kg, m)
	if err != nil {
		t.Fatal(err)
	}
	table := pgschema.Qualified(rec.Schema(), "t_1")
	pgstorerig.SxRun(t, admin, `CREATE STATISTICS `+pgschema.Qualified(rec.Schema(), "t_1_st_1")+` ON (doc->'1'->>'v'), (doc->'10'->>'v') FROM `+table)
	before := pgstorerig.SxSnapshot(t, admin, rec.Schema())
	if _, err := st.FinishStorageStats(ctx, kg, m); err == nil {
		t.Fatal("statistics were made over a name that is taken")
	}
	if pgstorerig.SxSnapshot(t, admin, rec.Schema()) != before {
		t.Fatal("the failed run left something")
	}
	holder, err := admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	if _, err := holder.ExecContext(ctx, `LOCK TABLE `+table+` IN ACCESS SHARE MODE`); err != nil {
		t.Fatal(err)
	}
	if err := st.DropStorageSchema(ctx, kg); err == nil {
		t.Fatal("a schema was dropped under a table that is in use")
	}
}
