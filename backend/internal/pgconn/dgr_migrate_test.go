package pgconn

import (
	"context"
	"database/sql"
	"testing"
)

// The test of a build that opens a database a newer build migrated further (ADR-0142 decision 21, ADR-0164). Its names start with dgr
// so that they never meet a name of the other tests of this unit; it declares no method.

// [REQ-815]
// A build opens a database on which a newer build ran shared migrations this build does not know: the runner compares only the steps it
// holds, and a shared step only adds (a table, a column that may be null), so the build starts and its steps are there once. What it
// cannot open is said by the number of the storage format: a newer one refuses the start.
func TestDgrABuildOpensADatabaseThatANewerBuildMigratedFurther(t *testing.T) {
	ctx := context.Background()
	dsn := NewMigratedTestDatabase(t)
	raw, err := sql.Open("postgres", dsn)
	noErr(t, "open", err)
	t.Cleanup(func() { _ = raw.Close() })
	for _, stmt := range []string{
		`CREATE TABLE dgr_newer_shared (kg_id text PRIMARY KEY)`,
		`ALTER TABLE kg_definition_event ADD COLUMN dgr_newer text`,
		`INSERT INTO schema_migrations (version, name, checksum) VALUES (9001, 'newer_shared', 'the checksum of a file this build has not')`,
	} {
		_, err := raw.ExecContext(ctx, stmt)
		noErr(t, stmt, err)
	}
	p, err := Open(ctx, Config{DSN: dsn})
	noErr(t, "a build older than the database", err)
	noErr(t, "close", p.Close())
	steps, err := embedded()
	noErr(t, "the steps of this build", err)
	var n int
	noErr(t, "count", raw.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&n))
	if n != len(steps)+1 {
		t.Fatalf("%d steps recorded, want the %d of this build and the newer one", n, len(steps))
	}

	_, err = raw.ExecContext(ctx, `UPDATE storage_format SET version = $1 WHERE id = 1`, StorageFormat+1)
	noErr(t, "a newer storage format", err)
	_, err = Open(ctx, Config{DSN: dsn})
	wantCode(t, "a database of a newer storage format", err, CodeStorageFormatTooNew)
}
