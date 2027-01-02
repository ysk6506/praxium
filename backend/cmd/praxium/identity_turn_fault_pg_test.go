package main

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The connection of the database drops in the middle of the turn that computes a decision: that turn fails, the decision waits, and the turn made again gives the
// KG a turn with no fault gives (ADR-0266 decision 7). The data is made up.
//
// [REQ-2041] [REQ-2010]
func TestIdentityADecisionIsComputedAfterTheConnectionOfItsTurnDrops(t *testing.T) {
	w := idwPair(t)
	// the first computation to label its records ends its own session; a sequence is not rolled back with it, so only the first one does
	for _, stmt := range []string{
		`CREATE SEQUENCE idw_drop`,
		`CREATE FUNCTION idw_drop_once() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF nextval('idw_drop') = 1 THEN
			PERFORM pg_terminate_backend(pg_backend_pid()); PERFORM pg_sleep(30); END IF; RETURN NULL; END $$`,
		`CREATE TRIGGER idw_drop_once AFTER INSERT ON s_1.calc_label FOR EACH STATEMENT EXECUTE FUNCTION idw_drop_once()`,
	} {
		if _, err := w.s.db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	w.decide("same", w.nat("S1"), w.nat("U1"))
	turns := func(stage string) (n int) {
		t.Helper()
		if err := w.s.db.QueryRow(`SELECT count(*) FROM `+pgschema.TableSyncRun+` r JOIN source_state s ON s.src_no = r.src_no WHERE s.source_id = $1 AND r.stage = $2`,
			ingest.DecisionSourceID, stage).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// the server asks for the turn again after a wait of its clock, which here goes on only as the test says
	for i := 0; i < 300 && turns("succeeded") == 0; i++ {
		_, _ = w.s.clock.Advance(time.Second)
		w.wait()
	}
	w.are("decided to be one", "S1: a/1 b/1")
	if failed, done := turns("failed"), turns("succeeded"); failed != 1 || done != 1 {
		t.Fatalf("the turns of the decision: %d failed and %d succeeded, want one of each", failed, done)
	}
}
