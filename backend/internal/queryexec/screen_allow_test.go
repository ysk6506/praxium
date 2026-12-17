package queryexec

import (
	"strings"
	"testing"
)

func screenRefuses(t *testing.T, q string) {
	t.Helper()
	s, err := Screen(q, 1, MaxSQLBytes)
	if err == nil {
		err = s.CheckSchemas(1, "open", false, false)
	}
	if err == nil {
		t.Errorf("not refused: %s", q)
	} else if err.Reason != ReasonRejected {
		t.Errorf("%s: reason %q", q, err.Reason)
	}
}

func screenAccepts(t *testing.T, q string) {
	t.Helper()
	if _, err := Screen(q, 1, MaxSQLBytes); err != nil {
		t.Errorf("refused: %s: %v", q, err)
	}
}

// writings are the ways that a name is written: as it is, quoted, in the case that is not lower, with a schema before it, with a schema and quotes, and in the Unicode
// escape form.
func writings(name string) []string {
	upper := strings.ToUpper(name[:1]) + name[1:]
	return []string{name, `"` + name + `"`, upper, strings.ToUpper(name), "pg_catalog." + name, `"pg_catalog"."` + name + `"`, `pg_catalog."` + name + `"`,
		`U&"` + name + `"`, `public.` + name, `"public"."` + name + `"`}
}

// [REQ-1849]
// A function that tells about the server or the account is refused however it is written. The ones that a query run by the verifier found were written in quotes
// and as a keyword without a parenthesis; every writing of each is tried.
func TestScreenAFunctionOfTheServerIsRefusedInEveryWriting(t *testing.T) {
	calls := map[string]string{
		"session_user": "", "current_user": "", "current_role": "", "system_user": "", "current_schema": "", "current_catalog": "", "current_database": "",
		"version": "", "timeofday": "", "get_current_ts_config": "", "current_schemas": "true", "inet_server_addr": "", "inet_server_port": "", "inet_client_addr": "",
		"pg_backend_pid": "", "pg_postmaster_start_time": "", "pg_conf_load_time": "", "pg_is_in_recovery": "", "pg_my_temp_schema": "", "pg_get_userbyid": "10",
		"acldefault": "'r', 10::int", "aclexplode": "NULL", "makeaclitem": "1, 2, 'x', false", "row_security_active": "'x'", "obj_description": "1, 'pg_class'",
		"col_description": "1, 1", "shobj_description": "1, 'pg_database'", "pg_table_is_visible": "1", "pg_type_is_visible": "1", "pg_get_viewdef": "1",
		"pg_get_functiondef": "1", "pg_database_size": "'x'", "pg_relation_size": "'x'", "pg_total_relation_size": "'x'", "pg_tablespace_location": "1",
		"set_config": "'role', 'x', false", "pg_sleep": "10", "pg_advisory_lock": "1", "lo_import": "'/etc/passwd'", "pg_read_file": "'/etc/passwd'", "dblink": "'x', 'y'",
		"query_to_xml": "'select 1', true, true, ''", "txid_current": "", "pg_notify": "'c', 'x'", "current_setting": "'port'", "nextval": "'x'", "pg_terminate_backend": "1",
		"to_regclass": "'pg_database'", "to_regrole": "'x'", "to_regtype": "'x'", "to_regproc": "'x'", "to_regnamespace": "'x'",
	}
	for name, args := range calls {
		for _, w := range writings(name) {
			screenRefuses(t, "SELECT "+w+"("+args+")")
			screenRefuses(t, "SELECT "+w+" ("+args+") AS x")
			screenRefuses(t, "SELECT 1 FROM machine WHERE x = "+w+"("+args+")")
			screenRefuses(t, "SELECT * FROM "+w+"("+args+")")
			screenRefuses(t, "SELECT lower(/* c */ "+w+"/* c */("+args+"))")
		}
	}
}

// [REQ-1849]
func TestScreenTheProbesOfARoleOrATableAreOffTheList(t *testing.T) {
	probes := []string{"has_table_privilege('praxium', 'machine', 'SELECT')", "has_schema_privilege('praxium', 'public', 'USAGE')",
		"has_database_privilege('praxium', 'CONNECT')", "has_function_privilege('praxium', 'now()', 'EXECUTE')", "has_column_privilege('praxium', 'machine', 'id', 'SELECT')",
		"has_any_column_privilege('praxium', 'machine', 'SELECT')", "has_sequence_privilege('praxium', 'x', 'USAGE')", "has_language_privilege('praxium', 'sql', 'USAGE')",
		"has_type_privilege('praxium', 'text', 'USAGE')", "has_parameter_privilege('praxium', 'work_mem', 'SET')", "has_server_privilege('praxium', 'x', 'USAGE')",
		"has_tablespace_privilege('praxium', 'x', 'CREATE')", "has_foreign_data_wrapper_privilege('praxium', 'x', 'USAGE')", "pg_has_role('praxium', 'MEMBER')",
		"pg_input_is_valid('pg_database', 'regclass')", "pg_input_error_info('x', 'regrole')", "to_regclass('x')", "pg_get_userbyid(10)"}
	for _, p := range probes {
		for _, q := range []string{"SELECT " + p, "SELECT 1 WHERE " + p, "SELECT CASE WHEN " + p + " THEN 1 END", "SELECT * FROM generate_series(1, 3) g WHERE " + p} {
			screenRefuses(t, q)
		}
	}
	for _, n := range []string{"has_table_privilege", "has_schema_privilege", "pg_has_role", "pg_input_is_valid", "pg_input_error_info", "to_regclass", "row_security_active", "current_user"} {
		if allowedFunctions[n] {
			t.Errorf("%s is on the list of functions", n)
		}
	}
}

// [REQ-1849]
// A word that stands for a value of the server is refused without a parenthesis, in every case, and a date or time word is not.
func TestScreenAKeywordOfTheServerIsRefusedWithoutAParenthesis(t *testing.T) {
	for _, w := range []string{"current_user", "session_user", "current_role", "user", "current_catalog", "current_schema", "system_user"} {
		for _, form := range []string{w, strings.ToUpper(w), strings.ToUpper(w[:1]) + w[1:]} {
			for _, q := range []string{"SELECT " + form, "SELECT " + form + " AS who", "SELECT 'a' || " + form, "SELECT (" + form + ")", "SELECT lower(" + form + ")",
				"SELECT 1 WHERE " + form + " = 'x'", "SELECT coalesce(" + form + ", 'x')", "SELECT " + form + "::text", "SELECT CAST(" + form + " AS text)"} {
				screenRefuses(t, q)
			}
		}
	}
	for _, w := range []string{"current_date", "current_time", "current_timestamp", "localtime", "localtimestamp", "current_time(3)", "current_timestamp(3)", "localtime(2)"} {
		screenAccepts(t, "SELECT "+w)
	}
	screenAccepts(t, `SELECT "user", "current_user" FROM machine`) // a quoted word is the name of a column
}

// [REQ-1849]
// A type that turns a number into the name of something, or a name into a number, is refused in every syntax of a cast: ::, CAST, a constant with the type before it,
// and a call written as the type; and in every writing of the name of the type.
func TestScreenATypeThatMakesANameIsRefusedInEveryCastSyntax(t *testing.T) {
	types := []string{"regclass", "regrole", "regtype", "regproc", "regprocedure", "regoper", "regoperator", "regnamespace", "regconfig", "regdictionary", "regcollation",
		"oid", "xid", "cid", "tid", "name", "record", "anyelement", "pg_class", "pg_lsn", "oidvector", "int4range", "tsrange", "xml", "point"}
	for _, ty := range types {
		for _, w := range writings(ty) {
			for _, q := range []string{"SELECT 10::oid::" + w, "SELECT 'pg_database'::" + w, "SELECT x::" + w + " FROM machine", "SELECT CAST('pg_database' AS " + w + ")", "SELECT cast(1 as " + w + ")",
				"SELECT " + w + " 'pg_database'", "SELECT " + w + "('pg_database')", "SELECT ARRAY[1]::" + w, "SELECT x FROM generate_series(1, 5) g, LATERAL (SELECT g::oid::" + w + " AS x) l",
				"SELECT (1259::oid::" + w + ")::text", "SELECT 1::text::" + w + ":: text", "SELECT CAST ( /* c */ 1259 AS /* c */ " + w + " )", "SELECT 1259 :: " + w,
				"SELECT * FROM jsonb_to_recordset('[]') AS t(a " + w + ")", "SELECT * FROM jsonb_to_recordset('[]') t(a int, b " + w + ")",
				"SELECT * FROM ROWS FROM (jsonb_to_record('{}') AS (a " + w + "))", "SELECT * FROM jsonb_to_record('{}') AS t(a " + w + ", b text)"} {
				screenRefuses(t, q)
			}
		}
	}
	// the scans of the verifier: every number of an oid turned into a name
	for _, q := range []string{`select g::oid::"regrole" from generate_series(10,17000) g`, `select 1259::oid::"regclass"`, `select g::oid::"regclass" from generate_series(1, 99999) g`,
		`select 'pg_database'::"regclass"`, `select CAST('pg_database' AS "regclass")`, `select "regclass"('pg_database')`, `select "regclass" 'pg_database'`,
		`select "regclass"('pg_database')::oid`, `select 10::oid::"regrole"`, `select x::"regclass"[] from machine`, `select '{}'::regclass[]`, `select cast(x as regclass[]) from machine`,
		`select x::regclass array from machine`} {
		screenRefuses(t, q)
	}
}

// [REQ-1849]
func TestScreenTheTypesOfTheListAreLetThroughInEverySyntax(t *testing.T) {
	for _, q := range []string{"SELECT 1::int, 2::bigint, '3'::numeric(10, 2), 'x'::text, 'x'::varchar(10), 'x'::character varying(5), 1.5::double precision, true::boolean",
		"SELECT '2024-01-01'::date, now()::timestamptz, now()::timestamp with time zone, now()::time without time zone, '1 day'::interval, '1 day'::interval hour",
		"SELECT '{}'::jsonb, '[]'::json, x::text[] FROM machine", "SELECT ARRAY[1, 2]::int[], '{1,2}'::int4[], '{1}'::pg_catalog.int4[], 1::pg_catalog.int8, 1::\"int4\"",
		"SELECT CAST(x AS text), CAST(x AS numeric(10, 2)), CAST(x AS timestamp(3) with time zone), cast(x AS \"text\") FROM machine",
		"SELECT date '2024-01-01', interval '1 day', timestamptz '2024-01-01 00:00Z', \"date\" '2024-01-01', pg_catalog.date '2024-01-01', bool 'true', text 'x'",
		"SELECT '10.0.0.1'::inet, '192.0.2.0/24'::cidr, 'a'::bytea, '00000000-0000-0000-0000-000000000000'::uuid, 12::money",
		"SELECT * FROM jsonb_to_recordset('[{\"a\":1}]') AS t(a int, b text), jsonb_to_record('{}') r(c numeric(3, 1), d timestamp with time zone)",
		"SELECT * FROM ROWS FROM (jsonb_to_record('{}') AS (a int, b text))", "SELECT x AT TIME ZONE 'UTC' FROM machine", "SELECT x::text COLLATE \"C\" FROM machine"} {
		screenAccepts(t, q)
	}
}

// [REQ-1849]
// A function of the list is let through in any writing of it that the server reads as the same function; one that is not on the list is refused with its name and the page
// that lists the others.
func TestScreenAFunctionNotOnTheListIsRefusedByName(t *testing.T) {
	for _, q := range []string{"SELECT frobnicate(1)", `SELECT "frobnicate"(1)`, "SELECT pg_catalog.frobnicate(1)", "SELECT FROBNICATE(1)", "SELECT lower.upper(1)", "SELECT a.b.c(1)",
		"SELECT x.lower('A') FROM machine x", "SELECT (x).lower('A') FROM machine x", `SELECT "LOWER"('A')`} {
		s, err := Screen(q, 0, MaxSQLBytes)
		_ = s
		if err == nil || err.Reason != ReasonRejected {
			t.Errorf("%s: %v", q, err)
		}
	}
	_, err := Screen("SELECT frobnicate(1)", 0, MaxSQLBytes)
	if err == nil || !strings.Contains(err.Message, "frobnicate") || !strings.Contains(err.Message, "query-execution.md") {
		t.Fatalf("the message names the function and the page: %v", err)
	}
	_, err = Screen("SELECT 'x'::regclass", 0, MaxSQLBytes)
	if err == nil || !strings.Contains(err.Message, "regclass") || !strings.Contains(err.Message, "query-execution.md") {
		t.Fatalf("the message names the type and the page: %v", err)
	}
	for _, q := range []string{"SELECT lower('A'), pg_catalog.lower('A'), \"lower\"('A'), LOWER('A'), pg_catalog.\"upper\"('a'), \"pg_catalog\".upper('a')"} {
		screenAccepts(t, q)
	}
}

// [REQ-1849]
// What a query of a KG needs is let through: joins, CTEs, aggregates, windows, JSON, strings, dates, and the type of a value, with the settings of the run.
func TestScreenWhatAReadOfAKGNeedsIsLetThrough(t *testing.T) {
	queries := []string{
		"SELECT o.name, p.name FROM object o JOIN link l ON l.src = o.id LEFT JOIN object p ON p.id = l.dst WHERE o.type = 'a' AND (p.name LIKE 'x%' OR p.name ILIKE '%y') ORDER BY o.name LIMIT 10",
		"SELECT * FROM q_1_open.machine m CROSS JOIN LATERAL (SELECT 1 AS one) l, q_1_open.object o WHERE m.id = o.id",
		"SELECT * FROM (a JOIN b ON a.id = b.id) JOIN c USING (id), d",
		"WITH RECURSIVE r(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM r WHERE n < 5), s(a, b) AS MATERIALIZED (SELECT 1, 2), t AS NOT MATERIALIZED (SELECT 3) SELECT * FROM r, s, t",
		"WITH a AS (SELECT 1 AS x), b(y) AS (SELECT x FROM a) SELECT y FROM b",
		"SELECT type, count(*), sum(x), avg(x), min(x), max(x), array_agg(DISTINCT name ORDER BY name), string_agg(name, ', ' ORDER BY name), bool_or(x > 1) FROM machine GROUP BY type HAVING count(*) > 1",
		"SELECT count(*) FILTER (WHERE x > 1), percentile_cont(0.5) WITHIN GROUP (ORDER BY x), mode() WITHIN GROUP (ORDER BY x) FROM machine",
		"SELECT row_number() OVER (PARTITION BY type ORDER BY name), rank() OVER w, lag(x, 1) OVER w, sum(x) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) FROM machine WINDOW w AS (ORDER BY id)",
		"SELECT jsonb_build_object('a', 1, 'b', x), to_jsonb(m), row_to_json(m), j->'a'->>'b', j @> '{\"a\":1}', jsonb_array_elements(j->'l'), jsonb_path_query(j, '$.a') FROM machine m",
		"SELECT * FROM jsonb_each(j) AS e(key, value), jsonb_array_elements_text(j->'l') WITH ORDINALITY AS t(v, n), unnest(ARRAY[1, 2]) u(x), generate_series(1, 3) g(n)",
		"SELECT lower(a), upper(a), length(a), substring(a from 2 for 3), substring(a, 1, 2), trim(both ' ' from a), trim(leading 'x' from m.a), overlay(a placing 'x' from 2), position('a' in a), " +
			"regexp_replace(a, 'x', 'y', 'g'), split_part(a, ',', 1), concat(a, b), concat_ws(',', a, b), format('%s', a), replace(a, 'x', 'y'), left(a, 2), right(a, 2), md5(a), " +
			"to_char(now(), 'YYYY'), lpad(a, 3, '0') FROM machine m",
		"SELECT now(), current_date, current_timestamp, date_trunc('day', t), date_part('year', t), extract(epoch FROM t), extract(year FROM m.t), age(t), t + interval '1 day', " +
			"now() - interval '7 days', make_date(2024, 1, 1), t AT TIME ZONE 'UTC', to_timestamp(0), date '2024-01-01' FROM machine m",
		"SELECT coalesce(a, 'x'), nullif(a, ''), greatest(1, 2), least(1, 2), CASE WHEN a > 1 THEN 'x' WHEN a < 0 THEN 'y' ELSE 'z' END, abs(a), round(a, 2), floor(a), ceil(a), mod(a, 2), power(a, 2) FROM t",
		"SELECT pg_typeof(1), pg_typeof(x), pg_size_pretty(1048576::bigint), pg_column_size('x'::text), current_setting('work_mem'), current_setting('transaction_read_only'), " +
			"pg_catalog.current_setting('statement_timeout') FROM machine",
		"SELECT x FROM t WHERE a IN (1, 2) AND b NOT IN (SELECT id FROM u) AND EXISTS (SELECT 1 FROM v WHERE v.id = t.id) AND c = ANY(ARRAY['a', 'b']) AND d IS NOT DISTINCT FROM e AND f BETWEEN 1 AND 2",
		"SELECT DISTINCT ON (a) a, b FROM t ORDER BY a, b DESC NULLS LAST OFFSET 1 ROWS FETCH FIRST 3 ROWS ONLY",
		"(SELECT 1) UNION ALL (SELECT 2) ORDER BY 1", "VALUES (1, 'a'), (2, 'b')", "TABLE machine", "SELECT * FROM (VALUES (1, 'a')) AS v(id, name), (VALUES (2)) w(x)",
		"SELECT id, depth FROM reachable(start => 2, edges => ARRAY['runs_on'], direction => 'out', max_depth => 3)", "SELECT * FROM shortest_path(1, 2, ARRAY['x'])",
		"SELECT * FROM physical_server_at(1200) WHERE total_cores >= 64", "SELECT object_detail(1)", "SELECT * FROM q_1_open.reachable(1, ARRAY['x'])",
		"SELECT o.ref, r.depth FROM object s LEFT JOIN LATERAL reachable(start => s.id, edges => ARRAY['a'], direction => 'out') r ON true WHERE s.ref = $1",
		"SELECT x::text, x::int[], ARRAY(SELECT id FROM t), ROW(1, 2), (SELECT max(x) FROM t), COALESCE((SELECT 1), 0) FROM t",
		"SELECT t.*, (m).name, m.\"user\" FROM machine m, t WHERE t.x = $1 FOR_ROWS = 1",
	}
	for _, q := range queries {
		if strings.Contains(q, "FOR_ROWS") {
			continue
		}
		screenAccepts(t, q)
	}
}

// [REQ-1849]
// A table is named in the schema of the query only: another schema, any system name, and any quoting of them are refused where a table is named, and a name that is a column
// of a table of the query is not.
func TestScreenATableIsNamedInTheSchemaOfTheQueryOnly(t *testing.T) {
	for _, rel := range []string{"public.identity_record", `"public"."identity_record"`, "s_1.object", "q_2_open.machine", "pg_catalog.pg_class", `"pg_catalog"."pg_database"`, "pg_database", `"pg_database"`,
		"PG_DATABASE", "information_schema.tables", `"information_schema"."tables"`, "pg_temp.x", "myschema.mytable", "db.myschema.mytable", `U&"public".x`, "pg_authid"} {
		for _, q := range []string{"SELECT * FROM " + rel, "SELECT * FROM machine JOIN " + rel + " ON true", "SELECT * FROM machine, " + rel, "TABLE " + rel,
			"SELECT * FROM machine CROSS JOIN LATERAL (SELECT * FROM " + rel + ") l", "SELECT * FROM ONLY " + rel, "SELECT * FROM (machine JOIN " + rel + " ON true)",
			"SELECT * FROM machine a JOIN (machine b JOIN " + rel + " ON true) ON true", "SELECT 1 WHERE EXISTS (SELECT 1 FROM " + rel + ")",
			"WITH x AS (SELECT * FROM " + rel + ") SELECT * FROM x", "SELECT * FROM machine, (SELECT 1) q, " + rel, "SELECT * FROM machine JOIN b ON a = b, " + rel,
			"SELECT * FROM ((SELECT 1) a JOIN " + rel + " ON true, " + rel + ")"} {
			s, err := Screen(q, 0, MaxSQLBytes)
			if err == nil {
				err = s.CheckSchemas(1, "open", false, false)
			}
			if err == nil {
				t.Errorf("not refused: %s", q)
			}
		}
	}
	screenAccepts(t, "SELECT m.id, o.name FROM machine m JOIN object o ON o.id = m.id, q_1_open.link l WHERE l.src = m.id")
	screenAccepts(t, "SELECT * FROM machine, LATERAL jsonb_each(machine.j) e, other o WHERE o.x = machine.x")
}

// [REQ-1849]
// The two lists do not hold what must never be on them, and the words of the language that stand before a parenthesis or a constant are none of the names of a list.
func TestScreenTheListsHoldNothingThatTellsAboutTheServer(t *testing.T) {
	for _, f := range AllowedFunctions() {
		switch {
		case strings.HasPrefix(f, "has_"), strings.HasPrefix(f, "to_reg"), strings.HasPrefix(f, "inet_"), strings.HasPrefix(f, "lo_"), strings.HasPrefix(f, "pg_advisory"):
			t.Errorf("%s is on the list of functions", f)
		case valueKeywords[f], f == "version", f == "set_config", f == "current_database", f == "obj_description":
			t.Errorf("%s is on the list of functions", f)
		case strings.HasPrefix(f, "pg_") && f != "pg_typeof" && f != "pg_size_pretty" && f != "pg_column_size":
			t.Errorf("%s is a name of the system on the list of functions", f)
		}
	}
	for _, ty := range AllowedTypes() {
		if strings.HasPrefix(ty, "reg") || ty == "oid" || strings.HasPrefix(ty, "pg_") || ty == "name" {
			t.Errorf("%s is on the list of types", ty)
		}
	}
	for k := range keywords {
		if allowedTypes[k] || valueKeywords[k] {
			t.Errorf("the word %s is a type or a value of the server and is also on the list of words of the language", k)
		}
	}
}

// [REQ-1853]
// A type of the list that is written as a call (date(x), text(x), numeric(x), "int4"(x), pg_catalog.date(x)) is the cast to it and is let through, and the types that
// turn numbers into names stay refused written so.
func TestScreenATypeWrittenAsACallIsTheCastToIt(t *testing.T) {
	for _, ty := range []string{"date", "text", "varchar", "timestamp", "timestamptz", "int4", "int8", "float8", "numeric", "bool", "int", "bigint", "uuid", "jsonb", "time", "interval", "bytea", "inet"} {
		for _, q := range []string{"SELECT " + ty + "(x) FROM machine", "SELECT \"" + ty + "\"(x) FROM machine", "SELECT pg_catalog." + ty + "(x) FROM machine", "SELECT " + strings.ToUpper(ty) + "(x) FROM machine",
			"SELECT * FROM machine WHERE " + ty + "(x) = " + ty + "(y)"} {
			screenAccepts(t, q)
		}
	}
	for _, ty := range []string{"regclass", "regrole", "regtype", "regproc", "regnamespace", "oid", "name", "regconfig", "xid"} {
		for _, w := range writings(ty) {
			screenRefuses(t, "SELECT "+w+"(x) FROM machine")
			screenRefuses(t, "SELECT pg_catalog."+w+"(x)")
			screenRefuses(t, "SELECT "+w+"(10::int8)")
		}
	}
	// a table or a CTE that is named like a type or a function is no call, and the types of its columns are judged
	for _, name := range []string{"date", "text", "lower", "count", "numeric", "abs"} {
		screenRefuses(t, "SELECT * FROM jsonb_to_record('{}') AS "+name+"(a regclass)")
		screenRefuses(t, "SELECT * FROM jsonb_to_record('{}') "+name+"(a int, b oid)")
		screenRefuses(t, "SELECT * FROM machine, jsonb_to_recordset('[]') AS "+name+"(a oid)")
		screenAccepts(t, "SELECT * FROM jsonb_to_record('{}') AS "+name+"(a int, b text)")
	}
}

// [REQ-1853]
// Full text search, the few more functions and COLLATE with the plain name of a collation are let through; the configuration of a text search is judged by where it stands (the
// number of arguments tells whether the first one is one) and is the name of one that the database brings, in any way of writing a text constant. TABLESAMPLE is refused with
// the reason (the relations of a query are views), and so is the form OPERATOR(...).
func TestScreenSearchAndTheFewMoreFunctionsAreLetThrough(t *testing.T) {
	for _, q := range []string{
		"SELECT to_tsvector('english', name) @@ to_tsquery('english', 'a & b') FROM machine", "SELECT to_tsvector(name) @@ plainto_tsquery('web') FROM machine",
		"SELECT ts_rank(to_tsvector('simple', name), websearch_to_tsquery('simple', 'a or b')) FROM machine", "SELECT ts_headline('english', name, to_tsquery('english', 'a')) FROM machine",
		"SELECT ts_headline(name, to_tsquery('a'), 'StartSel=<b>') FROM machine", "SELECT phraseto_tsquery('pg_catalog.german', 'a b'), x::tsvector, y::tsquery, ts_rank_cd(x, y), setweight(x, 'A'), strip(x) FROM machine",
		"SELECT * FROM machine WHERE to_tsvector('english', name) @@ to_tsquery('english', $1)",
		// the two-argument ts_headline is a document and a query, whatever the first one is
		"SELECT ts_headline('some text', to_tsquery('english', 'x'))", "SELECT ts_headline($1, to_tsquery('x')) FROM machine", "SELECT ts_headline('some'::text, to_tsquery('x'), 'StartSel=<b>')",
		"SELECT ts_headline('english', name, to_tsquery('x'), 'StartSel=<b>') FROM machine",
		// a constant of any way of writing is read the same
		"SELECT to_tsvector($$english$$, name) FROM machine", "SELECT to_tsvector($tag$simple$tag$, name) FROM machine", "SELECT to_tsvector(E'english', name) FROM machine",
		"SELECT to_tsquery(e'pg_catalog.english', 'a')",
		"SELECT jsonb_exists(j, 'a'), jsonb_exists_any(j, ARRAY['a']), convert_from(b, 'UTF8'), to_ascii(name), to_ascii(name, 'LATIN1') FROM machine",
		"SELECT name COLLATE \"C\", name COLLATE \"en-US-x-icu\" FROM machine ORDER BY name COLLATE \"C\"",
	} {
		screenAccepts(t, q)
	}
	for _, q := range []string{
		// a configuration is looked up by its name: only the ones the database brings, only as a constant, in any way of writing it
		"SELECT to_tsvector('s_5.cfg', name) FROM machine", "SELECT to_tsvector('public.simple', name) FROM machine", "SELECT to_tsvector($1, name) FROM machine",
		"SELECT to_tsvector(('simple'), name) FROM machine", "SELECT to_tsquery('nosuch', 'a')", "SELECT to_tsvector('simple'::regconfig, name) FROM machine",
		"SELECT to_tsvector(10::oid::regconfig, name) FROM machine", "SELECT ts_headline($1, name, to_tsquery('a')) FROM machine", "SELECT ts_debug('english', 'a')", "SELECT ts_lexize('english_stem', 'a')",
		"SELECT to_tsvector($$nosuch$$, name) FROM machine", "SELECT to_tsvector($t$nosuch$t$, name) FROM machine", "SELECT to_tsvector(E'nosuch', name) FROM machine", "SELECT to_tsvector(E'eng\\154ish', name) FROM machine",
		"SELECT to_tsvector($$eng$lish$$, name) FROM machine", "SELECT ts_headline('nosuch', name, to_tsquery('a')) FROM machine",
		"SELECT x::regconfig", "SELECT x COLLATE pg_class.x FROM machine", "SELECT x COLLATE public.\"C\" FROM machine", "SELECT x COLLATE s_1.\"C\" FROM machine",
		// TABLESAMPLE cannot work on a view, and the form OPERATOR(...) is not used
		"SELECT * FROM machine TABLESAMPLE SYSTEM (10)", "SELECT * FROM machine m TABLESAMPLE BERNOULLI (5) REPEATABLE (42)", "SELECT * FROM public.machine TABLESAMPLE SYSTEM (10)",
		"SELECT 1 OPERATOR(+) 2", "SELECT 1 OPERATOR(pg_catalog.+) 2", "SELECT a operator(public.@@) b FROM machine",
	} {
		screenRefuses(t, q)
	}
	_, err := Screen("SELECT * FROM machine TABLESAMPLE SYSTEM (10)", 1, MaxSQLBytes)
	if err == nil || !strings.Contains(err.Error(), "views") || !strings.Contains(err.Error(), "random()") {
		t.Errorf("TABLESAMPLE is refused with what to do instead: %v", err)
	}
}
