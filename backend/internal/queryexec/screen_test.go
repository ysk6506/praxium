package queryexec

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-581] The text that the wrapper makes of a query holds one query and nothing that gets out of it.
func TestScreenWhatTheWrapperKeepsAndWhatItRefuses(t *testing.T) {
	good := map[string]string{
		"a plain query":                        "SELECT id, name FROM machine WHERE serial = 'x'",
		"a semicolon at the end":               "SELECT 1;",
		"many semicolons and space at the end": "SELECT 1 ;; \n ;",
		"a comment at the end":                 "SELECT 1 -- done",
		"a block comment":                      "SELECT /* a ; ) comment */ 1",
		"a nested block comment":               "SELECT /* a /* b */ ; */ 1",
		"WITH":                                 "WITH a AS (SELECT 1 AS n) SELECT n FROM a",
		"a recursive query":                    "WITH RECURSIVE r(n) AS (SELECT 1 UNION SELECT n + 1 FROM r WHERE n < 5) SELECT n FROM r",
		"VALUES":                               "VALUES (1), (2)",
		"TABLE":                                "TABLE machine",
		"a parenthesis first":                  "(SELECT 1) UNION ALL (SELECT 2)",
		"own ORDER BY and LIMIT":               "SELECT id FROM machine ORDER BY id LIMIT 5",
		"FETCH FIRST":                          "SELECT id FROM machine ORDER BY id FETCH FIRST 3 ROWS ONLY",
		"a semicolon in a string":              "SELECT 'a;b);--'",
		"an escaped quote in a string":         "SELECT 'it''s; )'",
		"a backslash in a standard string":     `SELECT 'a\' AS x`,
		"an escape string":                     `SELECT E'a\'; )' AS x`,
		"a dollar quote":                       "SELECT $$a; ) --$$",
		"a dollar quote with a tag":            "SELECT $t$ a $$ ; ) $t$",
		"a quoted name with a semicolon":       `SELECT 1 AS "a;b)"`,
		"a placeholder":                        "SELECT id FROM machine WHERE serial = $1",
		"a column that is named like a word":   `SELECT "set", "do" FROM machine`,
		"a name with a prefix of a function":   "SELECT lo_x FROM machine",
		"a name of the grade's own schema":     "SELECT * FROM q_1_open.machine",
		"a name of a lower grade's schema":     "SELECT * FROM q_1_open.machine",
	}
	for name, q := range good {
		t.Run("accepts "+name, func(t *testing.T) {
			s, err := Screen(q, 1, MaxSQLBytes)
			if err != nil {
				t.Fatalf("%q was refused: %v", q, err)
			}
			if strings.Contains(strings.TrimSpace(s.Text), ";\n") || strings.HasSuffix(strings.TrimSpace(s.Text), ";") {
				t.Errorf("the closing semicolons were not cut: %q", s.Text)
			}
		})
	}
	bad := map[string]string{
		"a second statement":                  "SELECT 1; SELECT 2",
		"a second statement after a comment":  "SELECT 1; -- x\nSELECT 2",
		"a closing parenthesis":               "SELECT 1) q; DROP TABLE machine; --",
		"a closing parenthesis and union":     "SELECT 1) q UNION ALL SELECT 2 --",
		"an open parenthesis":                 "SELECT (1",
		"a comment that is not closed":        "SELECT 1 /* x",
		"a string that is not closed":         "SELECT 'x",
		"an escape string that is not closed": `SELECT E'x\'`,
		"a dollar quote that is not closed":   "SELECT $$x",
		"a quoted name that is not closed":    `SELECT "x`,
		"a statement that is not a query":     "SET ROLE x",
		"EXPLAIN":                             "EXPLAIN SELECT 1",
		"an empty text":                       "  ;  ",
		"a NUL byte":                          "SELECT 1\x00",
		"a Unicode escape string":             `SELECT U&'\0041'`,
		"a Unicode escape name":               `SELECT U&"d\0061ta" FROM machine`,
		"SET inside":                          "SELECT 1 FROM (SET ROLE x) q",
		"SET ROLE":                            "WITH a AS (SELECT 1) SELECT * FROM a WHERE 1 = (SELECT 1 WHERE (SELECT 1) IN (SET ROLE x))",
		"RESET":                               "SELECT 1 WHERE RESET ROLE",
		"DO":                                  "SELECT 1 FROM (DO $$ BEGIN END $$) q",
		"CREATE":                              "SELECT 1 FROM (CREATE TEMP TABLE x (a int)) q",
		"INSERT in a CTE":                     "WITH i AS (INSERT INTO machine DEFAULT VALUES RETURNING 1) SELECT * FROM i",
		"SELECT INTO":                         "SELECT 1 INTO t",
		"FOR UPDATE":                          "SELECT id FROM machine FOR UPDATE",
		"COPY":                                "SELECT 1 FROM (COPY machine TO STDOUT) q",
		"a placeholder past the arguments":    "SELECT $2",
		"set_config":                          "SELECT set_config('role', 'x', false)",
		"set_config in a schema":              "SELECT pg_catalog.set_config('role', 'x', false)",
		"set_config in quotes":                `SELECT "set_config"('role', 'x', false)`,
		"pg_sleep":                            "SELECT pg_sleep(100)",
		"pg_sleep_for":                        "SELECT pg_sleep_for('1 day')",
		"an advisory lock":                    "SELECT pg_advisory_lock(1)",
		"a large object":                      "SELECT lo_import('/etc/passwd')",
		"a file":                              "SELECT pg_read_file('/etc/passwd')",
		"a directory":                         "SELECT * FROM pg_ls_dir('.')",
		"a notification":                      "SELECT pg_notify('c', 'x')",
		"the session view":                    "SELECT * FROM pg_stat_activity",
		"pg_terminate_backend":                "SELECT pg_terminate_backend(1)",
		"a query as text":                     "SELECT query_to_xml('select 1', true, true, '')",
		"a query as text in ts_stat":          "SELECT * FROM ts_stat('select 1')",
		"dblink":                              "SELECT * FROM dblink('x', 'select 1') AS t(a int)",
		"a number of a transaction":           "SELECT txid_current()",
		"a snapshot":                          "SELECT pg_export_snapshot()",
		"the schema of another KG":            "SELECT * FROM q_2_open.machine",
		"the schema of a higher grade":        "SELECT * FROM q_1_confidential.machine",
		"the storage schema":                  "SELECT * FROM s_1.object",
		"the other set":                       "SELECT * FROM q_1_open_w.machine",
		"the temporary schema":                "SELECT * FROM pg_temp.x",
	}
	for name, q := range bad {
		t.Run("refuses "+name, func(t *testing.T) {
			s, err := Screen(q, 1, MaxSQLBytes)
			if err == nil {
				// a name of a schema is judged against the current set and the grade
				err = s.CheckSchemas(1, model.SensitivityOpen, false, false)
			}
			if err == nil {
				t.Fatalf("%q was not refused", q)
			}
			if err.Reason != ReasonRejected {
				t.Errorf("reason %q", err.Reason)
			}
		})
	}
	if _, err := Screen(strings.Repeat("x", 100), 0, 50); err == nil {
		t.Errorf("a text longer than the limit was not refused")
	}
}

// [REQ-666] A schema that is named must be one of the current set of the grade.
func TestScreenSchemasOfTheCurrentSetOfTheGradeAreTheOnlyOnesLetThrough(t *testing.T) {
	cases := []struct {
		q         string
		kg        int64
		grade     model.Sensitivity
		watermark bool
		ok        bool
	}{
		{"SELECT * FROM q_1_open.machine", 1, model.SensitivityOpen, false, true},
		{"SELECT * FROM q_1_open.machine", 1, model.SensitivityOpen, true, false},
		{"SELECT * FROM q_1_open_w.machine", 1, model.SensitivityOpen, true, true},
		{"SELECT * FROM q_1_open_w.machine", 1, model.SensitivityOpen, false, false},
		{"SELECT * FROM q_1_restricted.machine", 1, model.SensitivityOpen, false, false},
		{"SELECT * FROM q_1_restricted.machine", 1, model.SensitivityRestricted, false, true},
		{"SELECT * FROM q_1_confidential.x JOIN q_1_open.y ON true", 1, model.SensitivityConfidential, false, true},
		{"SELECT * FROM q_2_open.machine", 1, model.SensitivityConfidential, false, false},
		{"SELECT 1 AS q_1_open_w", 1, model.SensitivityOpen, false, true}, // a name that is not before a dot is no schema
	}
	for _, c := range cases {
		s, err := Screen(c.q, 0, MaxSQLBytes)
		if err != nil {
			t.Fatalf("%s: %v", c.q, err)
		}
		if got := s.CheckSchemas(c.kg, c.grade, c.watermark, false) == nil; got != c.ok {
			t.Errorf("%s at %s (watermark %v): let through %v, want %v", c.q, c.grade, c.watermark, got, c.ok)
		}
	}
}

// [REQ-581] The wrapper puts the query in a SELECT with a limit, on lines of its own so that a comment cannot take the closing parenthesis.
func TestScreenWrapPutsTheQueryOnLinesOfItsOwn(t *testing.T) {
	s, err := Screen("SELECT 1 -- x ;", 0, MaxSQLBytes)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := Wrap(s.Text, 1), "SELECT * FROM (\nSELECT 1 -- x ;\n) q LIMIT $1"; got != want {
		t.Errorf("wrapped %q, want %q", got, want)
	}
}
