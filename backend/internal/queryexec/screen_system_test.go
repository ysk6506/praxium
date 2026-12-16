package queryexec

import (
	"strings"
	"testing"
)

// [REQ-1843]
// What the database says of itself is an allow list: a name that starts with pg_ is refused wherever it is written unless it is one of the few functions that tell
// nothing of the server, the schema information_schema is refused, and so are the functions and words that tell the version, the settings, the port, the name of
// the database and of the account. A query of the data is let through.
func TestScreenTheSystemOfTheDatabaseIsAnAllowList(t *testing.T) {
	refusedQueries := map[string]string{
		"the databases":                 "SELECT datname FROM pg_database",
		"the databases with the schema": "SELECT datname FROM pg_catalog.pg_database",
		"the databases in quotes":       `SELECT datname FROM "pg_catalog"."pg_database"`,
		"the databases by TABLE":        "TABLE pg_database",
		"the accounts":                  "SELECT usename FROM pg_user",
		"the roles":                     "SELECT rolname FROM pg_roles",
		"the passwords":                 "SELECT rolpassword FROM pg_authid",
		"the settings":                  "SELECT name, setting FROM pg_settings WHERE name = 'port'",
		"a table of the system, new":    "SELECT * FROM pg_something_a_later_version_adds",
		"a function of the system":      "SELECT pg_get_userbyid(10)",
		"the size of a database":        "SELECT pg_database_size('postgres')",
		"the start of the server":       "SELECT pg_postmaster_start_time()",
		"the pid":                       "SELECT pg_backend_pid()",
		"the views of information":      "SELECT schema_name FROM information_schema.schemata",
		"the version":                   "SELECT version()",
		"a setting":                     "SELECT current_setting('port')",
		"a setting of the data folder":  "SELECT current_setting('data_directory')",
		"the port":                      "SELECT inet_server_port()",
		"the address":                   "SELECT inet_server_addr()",
		"the address of the client":     "SELECT inet_client_addr()",
		"the name of the database":      "SELECT current_database()",
		"the name of the database too":  "SELECT current_catalog",
		"the name of the account":       "SELECT current_user",
		"the account of the session":    "SELECT session_user",
		"the account by USER":           "SELECT user",
		"the schemas of the path":       "SELECT current_schemas(true)",
		"the rights of an account":      "SELECT has_database_privilege('postgres', 'CONNECT')",
		"the rights on a table":         "SELECT has_table_privilege('pg_authid', 'SELECT')",
		"a name as an oid":              "SELECT 'pg_database'::regclass::oid",
		"a name as an oid by a cast":    "SELECT CAST('pg_database' AS regclass)",
		"a name as an oid by a call":    "SELECT to_regclass('pg_database')",
		"the comment of a catalog":      "SELECT obj_description(1, 'pg_class')",
		"a name in quotes in a call":    `SELECT "version"()`,
		"a setting built by the query":  "SELECT current_setting('work_' || 'mem')",
	}
	for name, q := range refusedQueries {
		t.Run("refuses "+name, func(t *testing.T) {
			if _, err := Screen(q, 0, MaxSQLBytes); err == nil || err.Reason != ReasonRejected {
				t.Fatalf("%q was not refused: %v", q, err)
			}
		})
	}
	goodQueries := map[string]string{
		"a function of the allow list":      "SELECT pg_typeof(1)",
		"a setting of the run":              "SELECT current_setting('work_mem'), current_setting('transaction_read_only')",
		"the size of a value":               "SELECT pg_size_pretty(1048576::bigint), pg_column_size('x'::text)",
		"a column named like a function":    "SELECT version FROM machine",
		"a column named like a prefix":      "SELECT has_power, to_region FROM machine",
		"an alias named like a function":    "SELECT 1 AS version, 2 AS current_setting",
		"a string that names a catalog":     "SELECT 'pg_database' AS name, 'select version()' AS text",
		"a comment that names a catalog":    "SELECT 1 /* pg_database, version() */",
		"a dollar quote that names one":     "SELECT $$ pg_settings $$",
		"a plain query of the data":         "SELECT serial FROM machine WHERE id = $1 ORDER BY serial LIMIT 3",
		"the functions of the language":     "SELECT lower(serial), count(*), coalesce(max(id), 0), now() FROM machine GROUP BY serial",
		"a quoted column of the data":       `SELECT "user_name" FROM machine`,
		"a name that has pg inside":         "SELECT upg_x FROM machine",
		"an upper case system name quoted":  `SELECT "PG_DATABASE" FROM machine`,
		"a schema of the grade of a caller": "SELECT * FROM q_1_open.machine",
	}
	for name, q := range goodQueries {
		t.Run("accepts "+name, func(t *testing.T) {
			if _, err := Screen(q, 1, MaxSQLBytes); err != nil {
				t.Fatalf("%q was refused: %v", q, err)
			}
		})
	}
}

// [REQ-1843]
// The refusal says why in a sentence of its own and does not repeat what the caller wrote past the name.
func TestScreenTheRefusalOfASystemNameSaysWhy(t *testing.T) {
	_, err := Screen("SELECT datname FROM pg_database", 0, MaxSQLBytes)
	if err == nil || !strings.Contains(err.Message, "pg_database") || !strings.Contains(err.Message, "system of the database") {
		t.Fatalf("the refusal: %v", err)
	}
}
