package pgconn

import (
	"context"
	"database/sql"
	"testing"
)

// The step that drops the tables of the earlier way of applying a decision (0041, ADR-0266): when it runs, no upgrade has anything left to read in them. The names of
// these tests start with ldg.

func ldgOpen(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("postgres", dsn)
	noErr(t, "open", err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func ldgTables(t *testing.T, db *sql.DB) (merge, apply, result bool) {
	t.Helper()
	noErr(t, "the tables", db.QueryRow(`SELECT to_regclass('dup_merge') IS NOT NULL, to_regclass('dup_apply') IS NOT NULL, to_regclass('dup_result') IS NOT NULL`).Scan(&merge, &apply, &result))
	return merge, apply, result
}

// [REQ-817]
// A database of the last release (it ends at 0028) has neither table, so the upgrade of a release has nothing to read in them before they are dropped: after the steps
// of this build they are not there and the results of the decisions are.
func TestLdgADatabaseOfTheLastReleaseHasNoLedgerOfMerges(t *testing.T) {
	dsn := NewTestDatabaseMigratedThrough(t, 28)
	db := ldgOpen(t, dsn)
	if merge, apply, _ := ldgTables(t, db); merge || apply {
		t.Fatalf("a database of the last release has dup_merge %v, dup_apply %v", merge, apply)
	}
	p, err := Open(context.Background(), Config{DSN: dsn})
	noErr(t, "the upgrade", err)
	noErr(t, "close", p.Close())
	if merge, apply, result := ldgTables(t, db); merge || apply || !result {
		t.Errorf("after the upgrade: dup_merge %v, dup_apply %v, dup_result %v", merge, apply, result)
	}
}

// [REQ-817]
// A database of a development build holds the tables and may hold candidates it marked as merged with no decision: the step drops the tables and leaves no candidate in
// that state.
func TestLdgADevelopmentDatabaseLosesTheLedgerAndItsState(t *testing.T) {
	dsn := NewTestDatabaseMigratedThrough(t, 40)
	db := ldgOpen(t, dsn)
	if merge, apply, _ := ldgTables(t, db); !merge || !apply {
		t.Fatalf("before the step: dup_merge %v, dup_apply %v", merge, apply)
	}
	for _, stmt := range []string{
		`INSERT INTO kg_catalog (kg_id, kg_no, name, role, definition_set_hash, created_at) VALUES ('kg-0123456789abcdef', 1, 'main', 'production', '\x00', now())`,
		`INSERT INTO dup_candidate (kg_id, candidate_id, type_id, obj_a, obj_b, verdict, score, evidence, sources, first_seq, last_seq, state, decision)
			VALUES ('kg-0123456789abcdef', 'c1', 'ot.x', 'obj_a', 'obj_b', 'none', 0, '[]', '[]', 0, 0, 'merged_without_decision', ''),
			       ('kg-0123456789abcdef', 'c2', 'ot.x', 'obj_c', 'obj_d', 'possibly_same', 1, '[]', '[]', 0, 0, 'merged_without_decision', '')`,
	} {
		_, err := db.Exec(stmt)
		noErr(t, stmt, err)
	}
	p, err := Open(context.Background(), Config{DSN: dsn})
	noErr(t, "the upgrade", err)
	noErr(t, "close", p.Close())
	var left string
	noErr(t, "candidates", db.QueryRow(`SELECT string_agg(candidate_id || ' ' || state, ',' ORDER BY candidate_id) FROM dup_candidate`).Scan(&left))
	if merge, apply, _ := ldgTables(t, db); merge || apply || left != "c2 open" {
		t.Errorf("after the step: dup_merge %v, dup_apply %v, candidates %q", merge, apply, left)
	}
}

// [REQ-2073]
// No candidate is merged with no decision any more (ADR-0266): a row a development build left so is open again, or goes when the scan never found the pair, and the
// state is refused.
func TestLdgNoCandidateIsMergedWithoutADecisionAnyMore(t *testing.T) {
	dsn := NewTestDatabaseMigratedThrough(t, 42)
	db := ldgOpen(t, dsn)
	const insert = `INSERT INTO dup_candidate (kg_id, candidate_id, type_id, obj_a, obj_b, verdict, score, evidence, sources, first_seq, last_seq, state, decision)
		VALUES ('kg-0123456789abcdef', $1, 'ot.x', $2, $3, $4, 0, '[]', '[]', 0, 0, 'merged_without_decision', '')`
	_, err := db.Exec(`INSERT INTO kg_catalog (kg_id, kg_no, name, role, definition_set_hash, created_at) VALUES ('kg-0123456789abcdef', 1, 'main', 'production', '\x00', now())`)
	noErr(t, "the KG", err)
	for _, row := range [][]any{{"c1", "obj_a", "obj_b", "none"}, {"c2", "obj_c", "obj_d", "possibly_same"}} {
		_, err = db.Exec(insert, row...)
		noErr(t, "a candidate", err)
	}
	p, err := Open(context.Background(), Config{DSN: dsn})
	noErr(t, "the upgrade", err)
	noErr(t, "close", p.Close())
	var left string
	noErr(t, "candidates", db.QueryRow(`SELECT string_agg(candidate_id || ' ' || state, ',' ORDER BY candidate_id) FROM dup_candidate`).Scan(&left))
	if left != "c2 open" {
		t.Errorf("after the step: candidates %q", left)
	}
	if _, err := db.Exec(insert, "c3", "obj_e", "obj_f", "none"); err == nil {
		t.Error("the state is still taken")
	}
}
