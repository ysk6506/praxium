package queryexec

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-1843]
// A caller who may write a query of its own (the editor, in every grade) is refused every question about the system of the database, although the account the server logs
// in as is a superuser: the names of the other databases, the accounts, the settings and the port, the version, and the name of the account. A query of the data runs as
// before, and what a refused query leaves in the audit is a refusal, not a run.
func TestCatalogsOfTheServerAreRefusedWhateverTheLoginIs(t *testing.T) {
	w := newWorld(t)
	if w.text(`SELECT rolsuper::text FROM pg_roles WHERE rolname = current_user`) != "true" {
		t.Fatal("the server of this test logs in as an account that is not a superuser; the test says nothing then")
	}
	queries := []string{
		"SELECT datname FROM pg_database",
		"SELECT datname FROM pg_catalog.pg_database",
		`SELECT "datname" FROM "pg_catalog"."pg_database"`,
		"TABLE pg_database",
		"SELECT usename FROM pg_user",
		"SELECT rolname FROM pg_roles",
		"SELECT rolname FROM pg_authid",
		"SELECT name, setting FROM pg_settings WHERE name IN ('port', 'data_directory')",
		"SELECT version()",
		"SELECT current_setting('port')",
		"SELECT inet_server_port()",
		"SELECT current_database()",
		"SELECT current_user",
		"SELECT schema_name FROM information_schema.schemata",
		"SELECT 'pg_database'::regclass::oid",
		"SELECT pg_database_size(oid) FROM pg_database",
	}
	before := len(w.audit.Events())
	for _, g := range grades {
		for _, q := range queries {
			r, err := w.ask(g, q)
			if err == nil {
				t.Errorf("%q (%s) ran and gave %d rows", q, g, len(r.Rows))
				continue
			}
			if reasonOf2(err) != ReasonRejected {
				t.Errorf("%q (%s): %v, want the screen to refuse it", q, g, err)
			}
		}
	}
	if got := len(w.audit.Events()) - before; got != len(queries)*len(grades) {
		t.Errorf("the audit holds %d lines of the refusals, want %d", got, len(queries)*len(grades))
	}
	if r, err := w.ask(model.SensitivityOpen, "SELECT pg_typeof(1) AS t, 1 + 1 AS two"); err != nil || len(r.Rows) != 1 {
		t.Fatalf("a query that is no question about the system: %v %v", r, err)
	}
}
