package pgschema_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The generator version 17 (ADR-0266): the copy of the keys of the records, the memory a run computes of the ids, what it moves between objects and the cause and the
// absorbed keys of an identity event. Every helper of the tests starts with key.

// [REQ-880] [REQ-2040]
func TestKeyDiffFromGeneratorSixteenToSeventeenAddsTheCopyOfTheKeysTheTablesOfARunAndOnlyTheCauseColumnToATableThatIsThere(t *testing.T) {
	next := igtPlan(t).Manifest
	next.GeneratorVersion = 17
	old := next
	old.GeneratorVersion = 16
	delta, err := pgschema.Diff(old, next)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"record_key", "record_key_sig", "record_key_rec", "record_key_cand", "calc_memory", "calc_move", "calc_event", "calc_group", "calc_gkey", "calc_grec", "calc_ban", "calc_cand", "calc_gmem",
		"calc_place", "calc_born", "calc_group_ref", "calc_gkey_label", "calc_gkey_ref", "calc_gkey_raw", "calc_grec_label", "calc_cand_ref", "calc_place_key", "identity_event.cause", "identity_event.absorbed_keys",
		"identity_event.rep_hash", "identity_event.rep_feed", "identity_event_retired",
		"identity_event_into", "identity_event_rep"}
	var got []string
	for _, s := range delta.Steps {
		got = append(got, s.Name)
		// the cause, the absorbed keys and the representative record of an event are the changes of a table that is there, columns that are only added
		alters := strings.Contains(s.SQL, "ALTER TABLE") && (!strings.HasPrefix(s.Name, "identity_event.") || !strings.Contains(s.SQL, "ADD COLUMN"))
		if s.Phase != pgschema.InTx || !strings.Contains(s.SQL, "IF NOT EXISTS") || alters {
			t.Errorf("%s is not a step made beside the others that can be run twice: %s", s.Name, s.SQL)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("the steps are %v, want %v", got, want)
	}
	// the copy is kept between runs, the memory of a run is emptied with the tables of the computation
	if !slices.Contains(pgschema.IngestTables(), pgschema.TableRecordKey) || slices.Contains(pgschema.ComputeTables(), pgschema.TableRecordKey) ||
		!slices.Contains(pgschema.ComputeTables(), pgschema.TableCalcMemory) {
		t.Errorf("the tables of the ingestion: %v, of the computation: %v", pgschema.IngestTables(), pgschema.ComputeTables())
	}
}
