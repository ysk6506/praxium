package pgschema_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// [REQ-795]
// The statements a move of the definitions of a KG and the opening of a run of the KG share (ADR-0162): the move takes the lock of the KG
// alone and the opening shares it, under one key made of the id of the KG; a run of another set is one that is not over and keeps no set
// or another hash; the set a KG writes with is the last row of its record. The statements run on PostgreSQL in the tests of adapter.pgstore
// and adapter.pgingest.
func TestRldTheMoveAndTheOpeningOfARunTakeOneLockOfTheKG(t *testing.T) {
	move, open := pgschema.LockKGDefinitionsSQL(true), pgschema.LockKGDefinitionsSQL(false)
	if !strings.HasPrefix(move, "SELECT pg_advisory_xact_lock(") || !strings.HasPrefix(open, "SELECT pg_advisory_xact_lock_shared(") {
		t.Errorf("the move takes the lock alone and the opening shares it: %q %q", move, open)
	}
	key := func(s string) string { return s[strings.Index(s, "(hashtextextended"):] }
	if key(move) != key(open) || !strings.Contains(move, "$1") {
		t.Errorf("one key of the KG for both: %q %q", move, open)
	}
	other := pgschema.RunOfOtherSetSQL()
	for _, want := range []string{"FROM sync_run r LEFT JOIN sync_run_definitions d", "r.kg_id = $1",
		"r.stage NOT IN ('succeeded', 'failed', 'canceled', 'discarded')", "d.run_no IS NULL OR d.definition_set_hash <> $2", "ORDER BY r.run_no LIMIT 1"} {
		if !strings.Contains(other, want) {
			t.Errorf("the run of another set: %q lacks %q", other, want)
		}
	}
	if got := pgschema.KGSetNoSQL(); got != "SELECT definition_set_no FROM kg_definition_event WHERE kg_id = $1 ORDER BY ordinal DESC LIMIT 1" {
		t.Errorf("the set a KG writes with: %q", got)
	}
}

// [REQ-572]
// The query schemas of a KG, in the order the store drops and makes them one to a transaction: the three grades of the usual set, then
// the three of the set for a large apply, each by its name.
func TestRldTheQuerySchemasOfAKGAreTheUsualThreeThenTheThreeOfALargeApply(t *testing.T) {
	names := pgschema.QuerySchemaNames(7)
	grades := pgschema.QueryGrades()
	if len(names) != 2*len(grades) || len(grades) != 3 {
		t.Fatalf("the query schemas of a KG: %v", names)
	}
	for i, g := range grades {
		if names[i] != pgschema.QuerySchemaName(7, g, false) || names[len(grades)+i] != pgschema.QuerySchemaName(7, g, true) || names[i] == names[len(grades)+i] {
			t.Errorf("the schemas of the grade %s: %s and %s", g, names[i], names[len(grades)+i])
		}
	}
}
