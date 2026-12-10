package pgstoreschema

import (
	"context"
	"database/sql"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"strings"
	"testing"
)

// [REQ-573]
func TestQscAnInstallerThatMayMakeRolesButIsNoSuperuserMakesTheQuerySchemaAndCanSwitchToItsRoles(t *testing.T) {
	dsn := pgstore.NewTestDatabase(t)
	root, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	installer := "qsc_inst_" + pgstorerig.SxText(t, root, `SELECT substr(md5(random()::text), 1, 10)`)
	pgstorerig.SxRun(t, root, `CREATE ROLE `+installer+` LOGIN CREATEROLE NOSUPERUSER`)
	pgstorerig.SxRun(t, root, `ALTER DATABASE `+pgschema.QuoteIdent(pgstorerig.SxText(t, root, `SELECT current_database()`))+` OWNER TO `+installer)
	own := strings.Replace(dsn, "user=praxium", "user="+installer, 1)
	if own == dsn {
		t.Fatalf("the DSN of the test server has no user to replace")
	}
	st, err := pgstore.Open(context.Background(), pgstore.Config{DSN: own})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rec, err := st.CreateStorageSchema(context.Background(), pgstorerig.SxKG(t, 1), pgstorerig.QscModel(t))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("postgres", own)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	token := pgstorerig.SxText(t, conn, `SELECT token FROM install_token`)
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
	if err := st.DropStorageSchema(context.Background(), pgstorerig.SxKG(t, 1)); err != nil {
		t.Fatalf("the installer cannot drop what it made: %v", err)
	}
	if n := pgstorerig.SxInt(t, root, `SELECT count(*) FROM pg_roles WHERE rolname LIKE 'pq\_`+token+`\_%'`); n != 0 {
		t.Errorf("%d roles are left", n)
	}
}
