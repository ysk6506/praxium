package queryexec

import (
	"strings"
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

// [REQ-1849]
// The lists of the screen agree with the catalog of the server that runs the tests: no word of the language that may stand before a parenthesis is the name of a function
// of the system, except the two that are the functions behind an operator and tell nothing (so that a name on that list is never a call that goes unjudged); no function of
// the list takes a reg* type (the argument that turns a name into a fact about the server) or an oid or a name, except the three that can name nothing with it (an aggregate over
// the numbers of the rows, the length of a name); and no function of the system that is not named pg_ ends in _at (the shape that a query schema's own functions are let through by).
func TestAllowListsAgreeWithTheCatalogOfTheServer(t *testing.T) {
	w := newWorld(t)
	if got := w.text(`SELECT COALESCE(string_agg(DISTINCT proname, ', ' ORDER BY proname), '') FROM pg_proc WHERE pronamespace = 'pg_catalog'::regnamespace AND proname = ANY (string_to_array($1, ','))`,
		strings.Join(sortedWords(keywords), ",")); got != "like, overlaps" {
		t.Errorf("words of the language that are names of functions of the system: %q, want the two functions behind the operators", got)
	}
	if got := w.text(`SELECT COALESCE(string_agg(DISTINCT proname, ', ' ORDER BY proname), '') FROM pg_proc WHERE pronamespace = 'pg_catalog'::regnamespace AND proname = ANY (string_to_array($1, ','))
		AND proargtypes::oid[] && ARRAY['oid'::regtype, 'name'::regtype, 'regclass'::regtype, 'regproc'::regtype, 'regprocedure'::regtype, 'regoper'::regtype, 'regoperator'::regtype,
			'regtype'::regtype, 'regrole'::regtype, 'regnamespace'::regtype, 'regconfig'::regtype, 'regdictionary'::regtype, 'regcollation'::regtype]::oid[]`,
		strings.Join(AllowedFunctions(), ",")); got != "convert_from, length, max, min, phraseto_tsquery, plainto_tsquery, to_ascii, to_tsquery, to_tsvector, ts_headline, websearch_to_tsquery" {
		t.Errorf("functions of the list that take a name of something or an oid: %q, want only the ones that can name nothing with it (length, max, min; the name of an encoding: convert_from, to_ascii) and "+
			"the text search ones that take a configuration, whose constant the screen holds to the names of the database (configArgument)", got)
	}
	// the type that is written as a call is the cast to it: a function of that name that takes a name of something or an oid is the cast of an oid to a number or of a name to a
	// text, which the cast of the same value says too, and none gives a name from a number
	if got := w.text(`SELECT COALESCE(string_agg(DISTINCT proname || '(' || oidvectortypes(proargtypes) || ')', ', ' ORDER BY proname || '(' || oidvectortypes(proargtypes) || ')'), '') FROM pg_proc
		WHERE pronamespace = 'pg_catalog'::regnamespace AND proname = ANY (string_to_array($1, ',')) AND prorettype <> ALL (ARRAY['oid'::regtype, 'name'::regtype, 'regclass'::regtype,
			'regproc'::regtype, 'regprocedure'::regtype, 'regoper'::regtype, 'regoperator'::regtype, 'regtype'::regtype, 'regrole'::regtype, 'regnamespace'::regtype, 'regconfig'::regtype,
			'regdictionary'::regtype, 'regcollation'::regtype]::oid[]) AND proargtypes::oid[] && ARRAY['oid'::regtype, 'name'::regtype, 'regclass'::regtype, 'regproc'::regtype,
			'regprocedure'::regtype, 'regoper'::regtype, 'regoperator'::regtype, 'regtype'::regtype, 'regrole'::regtype, 'regnamespace'::regtype, 'regconfig'::regtype,
			'regdictionary'::regtype, 'regcollation'::regtype]::oid[]`, strings.Join(AllowedTypes(), ",")); got != "bpchar(name), int8(oid), text(name), varchar(name)" {
		t.Errorf("functions named like a type of the list that take a name of something or an oid: %q", got)
	}
	if got := w.text(`SELECT COALESCE(string_agg(DISTINCT proname, ', '), '') FROM pg_proc WHERE pronamespace = 'pg_catalog'::regnamespace AND proname LIKE '%\_at' AND proname NOT LIKE 'pg\_%'`); got != "" {
		t.Errorf("functions of the system that look like the function of the past of a type: %s", got)
	}
}
