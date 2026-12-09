package pgsource

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// rwaRole makes a role that can only read the table t of the test database, and a secret for it.
func rwaRole(t *testing.T, r *pgsRig) string {
	t.Helper()
	name := "rwa_" + strings.ToLower(kernel.NewToken(6))
	dsn, ok := kernel.LookupEnv("PRAXIUM_TEST_PG_DSN")
	if !ok || dsn == "" {
		t.Fatal("PRAXIUM_TEST_PG_DSN is not set: run the tests through scripts/with-postgres.sh")
	}
	super := pgsOpen(t, dsn) // the role of the tests cannot make roles
	t.Cleanup(func() { _ = super.Close() })
	if _, err := super.ExecContext(pgsCtx, `CREATE ROLE `+name+` LOGIN PASSWORD 'rwa-not-a-real-password'`); err != nil {
		t.Fatalf("cannot create the role: %v", err)
	}
	t.Cleanup(func() {
		_, _ = r.admin.ExecContext(pgsCtx, `DROP DATABASE IF EXISTS "`+r.dbName+`" WITH (FORCE)`)
		_, _ = super.ExecContext(pgsCtx, `DROP ROLE IF EXISTS `+name)
	})
	r.exec(`CREATE TABLE t (k int primary key, v text NOT NULL)`)
	r.exec(`CREATE TABLE secret_notes (a int, b int, c int, primary key (b, a))`)
	r.exec(`INSERT INTO t VALUES (1, 'a'), (2, 'b')`)
	r.exec(`GRANT USAGE ON SCHEMA public TO ` + name)
	r.exec(`GRANT SELECT ON t TO ` + name)
	r.secretID = "sec_ro"
	r.addSecret("sec_ro", name, "rwa-not-a-real-password")
	return name
}

func rwaNotes(res ingest.CheckResult) map[string]string {
	out := map[string]string{}
	for _, n := range res.Notes {
		if n.Code == ingest.NoteWriteAccess || n.Code == ingest.NoteWriteUnknown { // the note of the plain transport is not about the account
			out[n.Code] = n.Message
		}
	}
	return out
}

// [REQ-671] [REQ-111]
// A check asks the database what the account may write: an account that can only read gives no note, one that may change tables is told
// with how many, and the first page is read either way; an account that cannot even be asked is told as one that is not known.
func TestRwaTheCheckSaysWhenTheAccountMayWrite(t *testing.T) {
	r := pgsNewRig(t)
	role := rwaRole(t, r)
	rd, ds := r.one(pgsDS("ds", pgsTable("t"), "k", "k", "v"), "")
	res := rd.Check(pgsCtx, pgsSourceID, ds)
	if res.Kind != ingest.CheckOK || len(rwaNotes(res)) != 0 {
		t.Fatalf("an account that can only read: %+v", res)
	}
	r.exec(`GRANT INSERT, UPDATE ON t TO ` + role)
	res = rd.Check(pgsCtx, pgsSourceID, ds)
	if msg := rwaNotes(res)[ingest.NoteWriteAccess]; res.Kind != ingest.CheckOK || !strings.Contains(msg, "1 tables") {
		t.Fatalf("an account that may change a table: %+v", res)
	}
	// the account of the test (the owner of the database) may do everything
	r.secretID = pgsSecretID
	own, ownDS := r.one(pgsDS("ds", pgsTable("t"), "k", "k", "v"), "")
	if _, ok := rwaNotes(own.Check(pgsCtx, pgsSourceID, ownDS))[ingest.NoteWriteAccess]; !ok {
		t.Error("the account that owns the database gave no note")
	}
}

// [REQ-671]
// The structure is the tables and views the account may read (not the others), with their columns, whether each may be empty, and the
// columns of the primary key in the order of the key; it reads the catalog and gives no row.
func TestRwaTheStructureIsWhatTheAccountMayRead(t *testing.T) {
	r := pgsNewRig(t)
	rwaRole(t, r)
	rd, _ := r.one(pgsDS("ds", pgsTable("t"), "k", "k", "v"), "")
	tables, err := rd.Structure(pgsCtx, pgsSourceID, ingest.StructureOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 1 || tables[0].Schema != "public" || tables[0].Name != "t" || len(tables[0].Columns) != 2 {
		t.Fatalf("tables: %+v", tables)
	}
	if k, v := tables[0].Columns[0], tables[0].Columns[1]; k.Name != "k" || k.Type != "integer" || k.Nullable || v.Name != "v" || v.Type != "text" || v.Nullable {
		t.Errorf("columns: %+v", tables[0].Columns)
	}
	if got := strings.Join(tables[0].PrimaryKey, ","); got != "k" {
		t.Errorf("primary key: %q", got)
	}
}

// [REQ-671]
// The sql of a dataset has to begin with a word that reads; a statement that begins with another word is refused before any connection.
func TestRwaTheSqlOfADatasetBeginsWithAWordThatReads(t *testing.T) {
	for _, ok := range []string{"SELECT 1", "  select 1", "(SELECT 1)", "WITH x AS (SELECT 1) SELECT * FROM x", "TABLE t", "VALUES (1)", "\n\tSelect 1"} {
		if !readsOnly(ok) {
			t.Errorf("%q is refused", ok)
		}
	}
	for _, bad := range []string{"DELETE FROM t RETURNING k", "INSERT INTO t VALUES (1)", "UPDATE t SET v = 1", "DROP TABLE t", "CALL p()", "", "-- x\nSELECT 1", "SELECTED 1"} {
		if readsOnly(bad) {
			t.Errorf("%q is taken", bad)
		}
		if _, err := newPlan(ingest.Dataset{ID: "d", SQL: bad, NaturalKey: []string{"k"}, Columns: []ingest.Column{{Name: "k"}}}); err == nil && bad != "" {
			t.Errorf("a dataset with the sql %q is taken", bad)
		}
	}
}
