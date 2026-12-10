package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// [REQ-582] `praxium api harden` takes both flags and nothing else.
func TestHardenTakesTheDSNFileAndTheGranteeAndNothingElse(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-grantee", "praxium"}, "-store-dsn-file, or -print"},
		{[]string{"-store-dsn-file", "x", "-print", "-grantee", "praxium"}, "not both"},
		{[]string{"-store-dsn-file", "x"}, "-grantee"},
		{[]string{"-store-dsn-file", "x", "-grantee", "praxium", "extra"}, "flags only"},
		{[]string{"-store-dsn-file", "x", "-grantee", "praxium", "-nope"}, "unknown flag"},
	} {
		if _, err := parseHardenFlags(c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
	f, err := parseHardenFlags([]string{"-store-dsn-file", "x", "-grantee", "praxium"})
	if err != nil || f.dsnFile != "x" || f.grantee != "praxium" {
		t.Errorf("both flags: %+v %v", f, err)
	}
}

// [REQ-582] -print writes the statement, with the role quoted as a name, and opens nothing.
func TestHardenPrintWritesTheStatementAndOpensNothing(t *testing.T) {
	d, _, cancel := apiDeps(nil, nil)
	defer cancel()
	var out, errOut bytes.Buffer
	if code := execute([]string{"api", "harden", "-print", "-grantee", `app"; DROP ROLE x; --`}, &out, &errOut, d); code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	got := out.String()
	if !strings.HasPrefix(got, "DO $harden$") || !strings.Contains(got, `pg\_sleep`) || !strings.Contains(got, `quote_ident('app"; DROP ROLE x; --')`) {
		t.Errorf("the statement: %s", got)
	}
}

// [REQ-582] A superuser hardens the database once for the role the server logs in as: the database passes the check of the start of the queries and
// the role can still do what the server does with the functions it was refused as a member of the public.
func TestHardenForTheAccountOfTheServerLeavesItsRights(t *testing.T) {
	dsn := pgconn.NewTestDatabase(t)
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE ROLE harden_cli_app NOLOGIN`); err != nil {
		t.Fatal(err)
	}
	d, _, cancel := apiDeps(nil, nil)
	defer cancel()
	d.open = systemOpen
	files := d.env.ReadFile
	d.env.ReadFile = func(path string) ([]byte, error) {
		if data, err := files(path); err == nil {
			return data, nil
		}
		return os.ReadFile(path)
	}
	var out, errOut bytes.Buffer
	if code := execute([]string{"api", "harden", "-store-dsn-file", dsnFile(t, dsn), "-grantee", "harden_cli_app"}, &out, &errOut, d); code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "harden_cli_app") || !strings.Contains(out.String(), "-queries") {
		t.Errorf("the line: %q", out.String())
	}
	var ok bool
	if err := db.QueryRowContext(context.Background(), `SELECT has_function_privilege('harden_cli_app', 'pg_catalog.set_config(text,text,boolean)', 'EXECUTE')
		AND NOT has_function_privilege('public', 'pg_catalog.set_config(text,text,boolean)', 'EXECUTE')`).Scan(&ok); err != nil || !ok {
		t.Errorf("the role keeps set_config and the public lost it: %v %v", ok, err)
	}
	code := execute([]string{"api", "harden", "-store-dsn-file", dsnFile(t, dsn), "-grantee", "no_such_role_here"}, &out, &errOut, d)
	if code == exitOK || !strings.Contains(errOut.String(), "no_such_role_here") {
		t.Errorf("a role that does not exist: %d %s", code, errOut.String())
	}
}
