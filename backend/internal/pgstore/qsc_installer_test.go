package pgstore

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The test of the installer that only has the right to make roles (ADR-0113). Its name starts with Qsc.

// qscDropLeftInstallers drops the installer roles that earlier runs of this test left on the server (a run that was killed, or one from before the
// test dropped its role). The caller holds pgconn.HoldTestServerRoles, so no role of that name is of a run that is going on. One that still owns
// something in a database that was left too stays, and is only told.
func qscDropLeftInstallers(t *testing.T, root *sql.DB) {
	t.Helper()
	rows, err := root.Query(`SELECT rolname FROM pg_roles WHERE rolname LIKE 'qsc\_inst\_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var left []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		left = append(left, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, name := range left {
		if _, err := root.Exec(`DROP ROLE ` + pgschema.QuoteIdent(name)); err != nil {
			t.Logf("an installer role of an earlier run stays: %v", err)
		}
	}
}

// [REQ-573]
func TestQscAnInstallerThatMayMakeRolesButIsNoSuperuserMakesTheQuerySchemaAndCanSwitchToItsRoles(t *testing.T) {
	dsn := NewTestDatabase(t)
	root, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	// the role this test makes may make roles, and roles belong to the cluster: no test that looks for such roles runs while it is there
	pgconn.HoldTestServerRoles(t)
	qscDropLeftInstallers(t, root)
	installer := "qsc_inst_" + sxText(t, root, `SELECT substr(md5(random()::text), 1, 10)`)
	sxRun(t, root, `CREATE ROLE `+installer+` LOGIN CREATEROLE NOSUPERUSER`)
	// after the connections of the installer are closed, and whether the test passed or not: what it owns (the database) goes back, then it goes
	t.Cleanup(func() {
		for _, q := range []string{`REASSIGN OWNED BY ` + installer + ` TO CURRENT_USER`, `DROP OWNED BY ` + installer, `DROP ROLE ` + installer} {
			if _, err := root.Exec(q); err != nil {
				t.Errorf("%s: %v", q, err)
				return
			}
		}
	})
	sxRun(t, root, `ALTER DATABASE `+pgschema.QuoteIdent(sxText(t, root, `SELECT current_database()`))+` OWNER TO `+installer)
	own := strings.Replace(dsn, "user=praxium", "user="+installer, 1)
	if own == dsn {
		t.Fatalf("the DSN of the test server has no user to replace")
	}
	st, err := Open(context.Background(), Config{DSN: own})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rec, err := st.CreateStorageSchema(context.Background(), sxKG(t, 1), qscModel(t))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("postgres", own)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	token := sxText(t, conn, `SELECT token FROM install_token`)
	for _, grade := range qscGrades {
		tx, err := conn.BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		role := pgschema.QuoteIdent(pgschema.QueryRoleName(token, rec.KGNo, grade))
		if _, err := tx.Exec(`SET LOCAL ROLE ` + role); err != nil {
			t.Errorf("the installer cannot switch to the role of %s: %v", grade, err)
		}
		_ = tx.Rollback()
	}
	if err := st.DropStorageSchema(context.Background(), sxKG(t, 1)); err != nil {
		t.Fatalf("the installer cannot drop what it made: %v", err)
	}
	if n := sxInt(t, root, `SELECT count(*) FROM pg_roles WHERE rolname LIKE 'pq\_`+token+`\_%'`); n != 0 {
		t.Errorf("%d roles are left", n)
	}
}
