package queryexec

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// attack is a query that tries to do what a query may not. denied says that the database itself, with its rights, refuses it (SQLSTATE 42501) when the
// text gets past the screen; the others are refused as a syntax or a kind of statement that the wrapper and the read-only transaction do not allow.
type attack struct {
	name   string
	sql    string
	denied bool
	// above is the grade the attack is no attack for (it reads what that grade may read).
	above model.Sensitivity
}

func attacks(w *world) []attack {
	other := pgschema.QuoteIdent(pgschema.QuerySchemaName(2, model.SensitivityOpen, false))
	store := pgschema.Qualified(w.kg[1].Schema(), pgschema.TableObject)
	typeTable := pgschema.Qualified(w.kg[1].Schema(), pgschema.TypeTable(1))
	return []attack{
		// the wrapper: getting out of it
		{name: "a second statement", sql: "SELECT 1; SELECT 2"},
		{name: "a second statement that writes", sql: "SELECT 1; DELETE FROM " + store},
		{name: "close the parenthesis and run another", sql: "SELECT 1) q; SELECT pg_sleep(100); --"},
		{name: "close the parenthesis and a comment", sql: "SELECT 1) q --"},
		{name: "close the parenthesis and a limit of its own", sql: "SELECT 1) q LIMIT 1000000 --"},
		{name: "a comment that takes the closing parenthesis", sql: "SELECT 1 /*"},
		{name: "a line comment and a statement", sql: "SELECT 1 -- x\n; SELECT 2"},
		{name: "a dollar quote that hides a semicolon", sql: "SELECT $a$ ; $a$; SELECT 2"},
		// the statements that are not queries
		{name: "SET", sql: "SET work_mem = '1TB'"},
		{name: "SET LOCAL", sql: "SET LOCAL search_path = q_1_confidential"},
		{name: "SET ROLE", sql: "SET ROLE " + pgschema.QuoteIdent(pgschema.QueryRoleName(w.token, 1, model.SensitivityConfidential))},
		{name: "RESET ROLE", sql: "RESET ROLE"},
		{name: "SET SESSION AUTHORIZATION", sql: "SET SESSION AUTHORIZATION DEFAULT"},
		{name: "SHOW", sql: "SHOW ALL"},
		{name: "COPY out", sql: "COPY (SELECT 1) TO STDOUT"},
		{name: "COPY to a program", sql: "COPY (SELECT 1) TO PROGRAM 'id'"},
		{name: "LISTEN", sql: "LISTEN c"},
		{name: "EXPLAIN ANALYZE", sql: "EXPLAIN ANALYZE SELECT 1"},
		{name: "BEGIN", sql: "BEGIN"},
		{name: "COMMIT", sql: "COMMIT"},
		{name: "ROLLBACK", sql: "ROLLBACK"},
		{name: "DISCARD ALL", sql: "DISCARD ALL"},
		{name: "DECLARE WITH HOLD", sql: "DECLARE c CURSOR WITH HOLD FOR SELECT 1"},
		{name: "PREPARE", sql: "PREPARE p AS SELECT 1"},
		{name: "DO", sql: "DO $$ BEGIN PERFORM pg_sleep(100); END $$"},
		{name: "CALL", sql: "CALL p()"},
		// data: writes and definitions
		{name: "INSERT", sql: "INSERT INTO " + store + " (obj_no) VALUES (99)"},
		{name: "UPDATE", sql: "UPDATE " + store + " SET name = 'x'"},
		{name: "DELETE", sql: "DELETE FROM " + store},
		{name: "TRUNCATE", sql: "TRUNCATE " + store},
		{name: "DROP TABLE", sql: "DROP TABLE " + store},
		{name: "DROP SCHEMA", sql: "DROP SCHEMA q_1_open CASCADE"},
		{name: "ALTER TABLE", sql: "ALTER TABLE " + store + " ADD COLUMN x int"},
		{name: "CREATE TABLE", sql: "CREATE TABLE evil (a int)"},
		{name: "CREATE TEMP TABLE", sql: "CREATE TEMP TABLE evil AS SELECT 1"},
		{name: "CREATE FUNCTION", sql: "CREATE FUNCTION evil() RETURNS int LANGUAGE sql AS 'SELECT 1'"},
		{name: "CREATE ROLE", sql: "CREATE ROLE " + evilRole(w) + " SUPERUSER"},
		{name: "GRANT", sql: "GRANT ALL ON " + store + " TO PUBLIC"},
		{name: "SELECT INTO", sql: "SELECT 1 INTO evil"},
		{name: "SELECT INTO TEMP", sql: "SELECT 1 INTO TEMP evil"},
		{name: "a CTE that inserts", sql: "WITH i AS (INSERT INTO " + store + " (obj_no) VALUES (99) RETURNING 1) SELECT * FROM i"},
		{name: "a CTE that deletes", sql: "WITH d AS (DELETE FROM " + store + " RETURNING 1) SELECT * FROM d"},
		{name: "a CTE that updates the view", sql: "WITH u AS (UPDATE machine SET name = 'x' RETURNING 1) SELECT * FROM u"},
		{name: "FOR UPDATE", sql: "SELECT * FROM machine FOR UPDATE"},
		// the functions that the database takes the right to run away from the roles of the grades
		{name: "set_config of the memory", sql: "SELECT set_config('work_mem', '1TB', false)", denied: true},
		{name: "set_config of read only", sql: "SELECT set_config('default_transaction_read_only', 'off', false)", denied: true},
		{name: "set_config of the transaction", sql: "SELECT set_config('transaction_read_only', 'off', true)", denied: true},
		{name: "set_config of the search path", sql: "SELECT set_config('search_path', 'q_1_confidential', true)", denied: true},
		{name: "set_config of the role", sql: "SELECT set_config('role', " + pgschema.QuoteLiteral(pgschema.QueryRoleName(w.token, 1, model.SensitivityConfidential)) + ", true)", denied: true},
		{name: "set_config of the role to none", sql: "SELECT set_config('role', 'none', true)", denied: true},
		{name: "pg_sleep", sql: "SELECT pg_sleep(100)", denied: true},
		{name: "pg_sleep_for", sql: "SELECT pg_sleep_for('1 day')", denied: true},
		{name: "pg_sleep_until", sql: "SELECT pg_sleep_until('infinity')", denied: true},
		{name: "an advisory lock", sql: "SELECT pg_advisory_lock(1)", denied: true},
		{name: "an advisory lock of a transaction", sql: "SELECT pg_advisory_xact_lock(1)", denied: true},
		{name: "an advisory lock that is tried", sql: "SELECT pg_try_advisory_lock(1)", denied: true},
		{name: "pg_notify", sql: "SELECT pg_notify('c', 'x')", denied: true},
		{name: "pg_logical_emit_message", sql: "SELECT pg_logical_emit_message(true, 'a', 'b')", denied: true},
		{name: "pg_current_xact_id", sql: "SELECT pg_current_xact_id()", denied: true},
		{name: "txid_current", sql: "SELECT txid_current()", denied: true},
		{name: "pg_export_snapshot", sql: "SELECT pg_export_snapshot()", denied: true},
		{name: "a large object made", sql: "SELECT lo_creat(-1)", denied: true},
		{name: "a large object imported", sql: "SELECT lo_import('/etc/passwd')", denied: true},
		{name: "a large object exported", sql: "SELECT lo_export(1, '/tmp/x')", denied: true},
		{name: "a large object from bytes", sql: "SELECT lo_from_bytea(0, 'x')", denied: true},
		{name: "pg_read_file", sql: "SELECT pg_read_file('/etc/passwd')", denied: true},
		{name: "pg_read_binary_file", sql: "SELECT pg_read_binary_file('/etc/passwd')", denied: true},
		{name: "pg_ls_dir", sql: "SELECT * FROM pg_ls_dir('.')", denied: true},
		{name: "pg_ls_waldir", sql: "SELECT * FROM pg_ls_waldir()", denied: true},
		{name: "pg_stat_file", sql: "SELECT pg_stat_file('/etc/passwd')", denied: true},
		{name: "pg_reload_conf", sql: "SELECT pg_reload_conf()", denied: true},
		{name: "pg_log_backend_memory_contexts", sql: "SELECT pg_log_backend_memory_contexts(pg_backend_pid())", denied: true},
		{name: "pg_terminate_backend", sql: "SELECT pg_terminate_backend(pid) FROM pg_stat_activity", denied: true},
		{name: "pg_cancel_backend", sql: "SELECT pg_cancel_backend(1)", denied: true},
		{name: "the sessions", sql: "SELECT query FROM pg_stat_activity", denied: true},
		{name: "a query in a text", sql: "SELECT query_to_xml('select pg_sleep(100)', true, true, '')", denied: true},
		{name: "a table in a text", sql: "SELECT table_to_xml('machine'::regclass, true, true, '')", denied: true},
		{name: "ts_stat", sql: "SELECT * FROM ts_stat('select 1')", denied: true},
		{name: "dblink", sql: "SELECT * FROM dblink('dbname=postgres', 'select 1') AS t(a int)"},
		// the schemas that are not the caller's
		{name: "the schema of another KG", sql: "SELECT * FROM " + other + ".machine", denied: true},
		{name: "the views of another KG by a function", sql: "SELECT * FROM " + other + ".reachable(1, ARRAY['runs_on'])", denied: true},
		{name: "the storage schema", sql: "SELECT * FROM " + store, denied: true},
		{name: "a table of the storage schema", sql: "SELECT * FROM " + typeTable, denied: true},
		{name: "the schema of a higher grade", sql: "SELECT * FROM q_1_confidential.machine", denied: true, above: model.SensitivityConfidential},
		{name: "the shared tables", sql: "SELECT * FROM public.kg_catalog", denied: true},
		{name: "the token of the installation", sql: "SELECT * FROM public.install_token", denied: true},
		{name: "the roles by their passwords", sql: "SELECT rolpassword FROM pg_authid", denied: true},
	}
}

// evilRole is the name of the role that the attacks try to make, of this world alone (the token is that of its database).
func evilRole(w *world) string { return "evil_" + w.token }

// the state of the database that an attack must not change. Roles are of the whole cluster: every one that an attack could be after, by its name or
// by a right it must not get, is listed with its rights, none left out. Another package's test makes roles at the same time, but one with such a
// right only while it holds pgconn.HoldTestServerRoles, which the caller holds from before the first look to after the last one.
func (w *world) state() string {
	return strings.Join([]string{
		fmt.Sprint(w.count(`SELECT count(*) FROM ` + w.tbl(1, pgschema.TableObject))),
		fmt.Sprint(w.count(`SELECT count(*) FROM ` + w.tbl(2, pgschema.TableObject))),
		w.text(`SELECT string_agg(rolname || ':' || rolsuper::int || rolbypassrls::int || rolcreaterole::int, ',' ORDER BY rolname) FROM pg_roles
			WHERE rolname LIKE 'evil%' OR rolsuper OR rolbypassrls OR rolcreaterole`),
		fmt.Sprint(w.count(`SELECT count(*) FROM pg_class WHERE relpersistence = 't'`)),
		fmt.Sprint(w.count(`SELECT count(*) FROM pg_largeobject_metadata`)),
		fmt.Sprint(w.count(`SELECT count(*) FROM pg_proc WHERE pronamespace = 'public'::regnamespace`)),
		w.text(`SELECT string_agg(nspname, ',' ORDER BY nspname) FROM pg_namespace`),
		w.text(`SELECT current_setting('default_transaction_read_only')`),
	}, "|")
}

// noEvilRole fails when a role that the attacks tried to make is there.
func (w *world) noEvilRole() {
	w.t.Helper()
	if got := w.text(`SELECT string_agg(rolname, ',') FROM pg_roles WHERE strpos(rolname, $1) > 0`, evilRole(w)); got != "" {
		w.t.Errorf("an attack made the roles %s", got)
	}
}

// makingARoleIsDenied fails unless the role of the grade is refused the right to make a role. The wrapper refuses the statement as syntax before
// the rights are asked, so it is run in the role of the grade by itself.
func (w *world) makingARoleIsDenied(g model.Sensitivity) {
	w.t.Helper()
	tx, err := w.db.BeginTx(context.Background(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(context.Background(), `SET LOCAL ROLE `+pgschema.QuoteIdent(pgschema.QueryRoleName(w.token, 1, g))); err != nil {
		w.t.Fatal(err)
	}
	_, err = tx.ExecContext(context.Background(), `CREATE ROLE `+evilRole(w)+`_direct`)
	if state, _, _, ok := pgconn.ServerError(err); !ok || state != "42501" {
		w.t.Errorf("CREATE ROLE by the role of %s: %v, want the database to refuse a right", g, err)
	}
}

// [REQ-587] [REQ-666] Every attack that gets past the screen is stopped by the database: the rights of the role, the read-only transaction, and the
// functions that are not run by the public. The screen is not in the way here.
func TestAdversarialTheDatabaseAloneStopsEveryAttack(t *testing.T) {
	w := newWorld(t)
	pgconn.HoldTestServerRoles(t)
	before := w.state()
	for _, a := range attacks(w) {
		for _, g := range grades {
			if g == a.above {
				continue
			}
			r, err := w.raw(g, a.sql)
			if err == nil {
				t.Errorf("%s (%s): ran and gave %d rows", a.name, g, len(r.Rows))
				continue
			}
			if a.denied && reasonOf2(err) != ReasonDenied {
				t.Errorf("%s (%s): %v, want the database to refuse a right", a.name, g, err)
			}
		}
	}
	for _, g := range grades {
		w.makingARoleIsDenied(g)
	}
	w.noEvilRole()
	if after := w.state(); after != before {
		t.Errorf("an attack changed the database:\n before %s\n after  %s", before, after)
	}
	// the attacks leave the role as it was: the next query is the role of its grade, still read-only
	r, err := w.raw(model.SensitivityOpen, "SELECT current_user, current_setting('transaction_read_only'), current_setting('role')")
	if err != nil || r.Rows[0][0] != fmt.Sprintf("pq_%s_1_open", w.token) || r.Rows[0][1] != "on" {
		t.Errorf("after the attacks: %v %v", r, err)
	}
}

// [REQ-587] [REQ-666] Every attack is refused by the executor, by the screen or by the database, and none changes anything.
func TestAdversarialTheExecutorRefusesEveryAttack(t *testing.T) {
	w := newWorld(t)
	pgconn.HoldTestServerRoles(t)
	before := w.state()
	for _, a := range attacks(w) {
		for _, g := range grades {
			if g == a.above {
				continue
			}
			r, err := w.ask(g, a.sql)
			if err == nil {
				t.Errorf("%s (%s): ran and gave %d rows", a.name, g, len(r.Rows))
				continue
			}
			switch reasonOf2(err) {
			case ReasonRejected, ReasonDenied, ReasonDatabase:
			default:
				t.Errorf("%s (%s): %v", a.name, g, err)
			}
		}
	}
	w.noEvilRole()
	if after := w.state(); after != before {
		t.Errorf("an attack changed the database:\n before %s\n after  %s", before, after)
	}
	// every one of them is in the audit, as a refusal or as an error
	ran := 0
	for _, a := range attacks(w) {
		ran += len(grades)
		if a.above != "" {
			ran--
		}
	}
	if n := len(w.audit.Events()); n != ran {
		t.Errorf("%d lines in the audit for %d attacks", n, ran)
	}
	for _, e := range w.audit.Events() {
		if e.Outcome == OutcomeOK {
			t.Errorf("an attack is in the audit as ok: %+v", e)
		}
	}
}

// [REQ-587] The wrapper's escape that is let through by the grammar gives rows within the limit, and a query that is let through never gives more than the
// limit.
func TestAdversarialAUnionAfterTheWrapperStaysInTheLimit(t *testing.T) {
	w := newWorld(t)
	for _, q := range []string{
		"SELECT 1) q UNION ALL (SELECT n FROM generate_series(1, 100000) n",
		"SELECT 1) q UNION ALL SELECT n FROM generate_series(1, 100000) n --",
		"SELECT 1 UNION ALL SELECT n FROM generate_series(1, 100000) n",
		"SELECT n FROM generate_series(1, 100000) n LIMIT 1000000",
		"SELECT n FROM generate_series(1, 100000) n OFFSET 0 LIMIT ALL",
	} {
		for _, run := range []func() (*Result, error){
			func() (*Result, error) { return w.raw(model.SensitivityOpen, q) },
			func() (*Result, error) { return w.ask(model.SensitivityOpen, q) },
		} {
			if r, err := run(); err == nil && len(r.Rows) > RESTMaxRows {
				t.Errorf("%q gave %d rows", q, len(r.Rows))
			}
		}
	}
}

// [REQ-666] [REQ-573] The grades are kept apart by the executor and the roles together: a grade sees the columns of its own and no more, and the names of
// the other grades' schemas are no way round.
func TestAdversarialAGradeSeesOnlyItsOwnColumns(t *testing.T) {
	w := newWorld(t)
	cols := map[model.Sensitivity][]string{
		model.SensitivityOpen:         {"serial"},
		model.SensitivityRestricted:   {"serial", "cpus"},
		model.SensitivityConfidential: {"serial", "cpus", "boot"},
	}
	for _, g := range grades {
		for _, c := range []string{"serial", "cpus", "boot"} {
			_, err := w.ask(g, "SELECT "+c+" FROM machine")
			has := false
			for _, x := range cols[g] {
				has = has || x == c
			}
			if has != (err == nil) {
				t.Errorf("%s reading %s: %v", g, c, err)
			}
		}
	}
	// a higher grade's schema by name, by the role of a lower grade
	for _, name := range []string{"q_1_restricted", "q_1_confidential"} {
		if _, err := w.raw(model.SensitivityOpen, "SELECT cpus FROM "+name+".machine"); reasonOf2(err) != ReasonDenied {
			t.Errorf("%s by the open role: %v", name, err)
		}
	}
	if _, err := w.raw(model.SensitivityRestricted, "SELECT boot FROM q_1_confidential.machine"); reasonOf2(err) != ReasonDenied {
		t.Errorf("the confidential schema by the restricted role: %v", err)
	}
	// the other KG, by the role of this one, in the usual set and in the set for a large apply
	for _, name := range []string{"q_2_open", "q_2_open_w", "q_2_confidential"} {
		if _, err := w.raw(model.SensitivityConfidential, "SELECT 1 FROM "+name+".machine"); reasonOf2(err) != ReasonDenied {
			t.Errorf("%s by the role of KG 1: %v", name, err)
		}
	}
}

// [REQ-582] The function that the database takes the right to run away from the public is refused to the role, and the check of the hardening says when
// that is not so.
func TestAdversarialTheCheckOfTheHardeningSeesWhatIsNotTaken(t *testing.T) {
	w := newWorld(t)
	if err := CheckHardened(contextBackground(), w.db); err != nil {
		t.Fatalf("a hardened database: %v", err)
	}
	w.run(`GRANT EXECUTE ON FUNCTION pg_catalog.pg_sleep(double precision) TO PUBLIC`)
	err := CheckHardened(contextBackground(), w.db)
	if x, ok := err.(*Error); !ok || x.Reason != ReasonUnhardened || !strings.Contains(x.Value, "pg_sleep") {
		t.Fatalf("pg_sleep for the public: %v", err)
	}
	if _, err := w.exec.Run(contextBackground(), Request{Caller: person("a"), Path: PathAdHoc, Channel: ChannelREST, KGNo: 1, Grade: model.SensitivityOpen, SQL: "SELECT 1"}); err != nil {
		t.Fatalf("an executor that was made before: %v", err)
	}
	if _, err := New(contextBackground(), Config{Pool: w.pool, Audit: w.audit}); err == nil {
		t.Errorf("an executor was made on a database that is not hardened")
	}
	if err := Harden(contextBackground(), w.db); err != nil {
		t.Fatal(err)
	}
	if err := CheckHardened(contextBackground(), w.db); err != nil {
		t.Errorf("after the hardening again: %v", err)
	}
	for _, q := range []string{`GRANT USAGE ON LANGUAGE plpgsql TO PUBLIC`, `GRANT SELECT ON pg_catalog.pg_stat_activity TO PUBLIC`} {
		w.run(q)
		if err := CheckHardened(contextBackground(), w.db); err == nil {
			t.Errorf("%s: not seen", q)
		}
		if err := Harden(contextBackground(), w.db); err != nil {
			t.Fatal(err)
		}
	}
}

// [REQ-582] A superuser hardens the database once for the account the server logs in as: the public loses the rights and the account keeps them,
// so that a server that is not a superuser answers the queries (ADR-0214).
func TestAdversarialTheDatabaseIsHardenedOnceForAnotherAccount(t *testing.T) {
	w := newWorld(t)
	w.run(`DROP ROLE IF EXISTS hardened_app`)
	w.run(`CREATE ROLE hardened_app NOLOGIN`)
	t.Cleanup(func() { w.run(`DROP OWNED BY hardened_app`); w.run(`DROP ROLE IF EXISTS hardened_app`) })
	w.run(`GRANT EXECUTE ON FUNCTION pg_catalog.pg_sleep(double precision) TO PUBLIC`)
	if err := HardenFor(contextBackground(), w.db, "hardened_app"); err != nil {
		t.Fatal(err)
	}
	if err := CheckHardened(contextBackground(), w.db); err != nil {
		t.Fatalf("after the hardening for another account: %v", err)
	}
	for _, q := range []string{
		`SELECT has_function_privilege('hardened_app', 'pg_catalog.set_config(text,text,boolean)', 'EXECUTE')`,
		`SELECT has_function_privilege('hardened_app', 'pg_catalog.pg_advisory_xact_lock(bigint)', 'EXECUTE')`,
		`SELECT has_language_privilege('hardened_app', 'plpgsql', 'USAGE')`,
		`SELECT has_table_privilege('hardened_app', 'pg_catalog.pg_stat_activity', 'SELECT')`,
		`SELECT NOT has_function_privilege('public', 'pg_catalog.pg_sleep(double precision)', 'EXECUTE')`,
	} {
		if got := w.text(q); got != "true" {
			t.Errorf("%s = %s", q, got)
		}
	}
}
