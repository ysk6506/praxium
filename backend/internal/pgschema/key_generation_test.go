package pgschema_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The generator version 17 (ADR-0266): the copy of the keys of the records and the memory a run computes of the ids. Every helper of the tests starts with key.

// [REQ-880] [REQ-2040]
func TestKeyDiffFromGeneratorSixteenToSeventeenAddsTheCopyOfTheKeysItsIndexesAndTheMemoryOfARunAndAltersNoTable(t *testing.T) {
	next := igtPlan(t).Manifest
	next.GeneratorVersion = 17
	old := next
	old.GeneratorVersion = 16
	delta, err := pgschema.Diff(old, next)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"record_key", "record_key_sig", "record_key_rec", "calc_memory"}
	var got []string
	for _, s := range delta.Steps {
		got = append(got, s.Name)
		if s.Phase != pgschema.InTx || !strings.Contains(s.SQL, "IF NOT EXISTS") || strings.Contains(s.SQL, "ALTER TABLE") {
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
