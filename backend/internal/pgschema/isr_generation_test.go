package pgschema_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The generator version 15 (ADR-0160): the table of the order the check of the cardinality goes through the links of the run in. Every
// helper of the tests starts with isr.

func isrStepsOf(t *testing.T, from, to int) []pgschema.Step {
	t.Helper()
	next := igtPlan(t).Manifest
	if next.GeneratorVersion < 15 {
		t.Fatalf("the generator of this build is %d", next.GeneratorVersion)
	}
	next.GeneratorVersion = to
	old := next
	old.GeneratorVersion = from
	delta, err := pgschema.Diff(old, next)
	if err != nil {
		t.Fatal(err)
	}
	return delta.Steps
}

// [REQ-778]
func TestIsrDiffFromGeneratorFourteenToFifteenAddsTheTableOfTheOrderOfTheCheckAndNothingElse(t *testing.T) {
	var got []string
	for _, s := range isrStepsOf(t, 14, 15) {
		got = append(got, s.Name)
		if s.Phase != pgschema.InTx || s.What != pgschema.WhatTable || !strings.Contains(s.SQL, "to_regclass") ||
			!strings.Contains(s.SQL, "CREATE TABLE IF NOT EXISTS") || strings.Contains(s.SQL, "ALTER TABLE") {
			t.Errorf("%s is not a table made beside the others that can be made twice: %s", s.Name, s.SQL)
		}
	}
	if want := []string{pgschema.TableCalcSeatLink}; !slices.Equal(got, want) {
		t.Errorf("the steps are %v, want %v", got, want)
	}
	// the steps of version 14 are the same as they were
	var fourteen []string
	for _, s := range isrStepsOf(t, 13, 14) {
		fourteen = append(fourteen, s.Name)
	}
	if !slices.Equal(fourteen, []string{pgschema.TableCalcDiffRow, pgschema.TableCalcDiffPlan}) {
		t.Errorf("the steps of version 14 are %v", fourteen)
	}
	names := map[string]bool{}
	for _, s := range isrStepsOf(t, 12, 15) {
		names[s.Name] = true
	}
	for _, n := range []string{"calc_isolated", "calc_seat", pgschema.TableCalcDiffRow, pgschema.TableCalcSeatLink} {
		if !names[n] {
			t.Errorf("from 12 to 15 there is no step %s", n)
		}
	}
}

// [REQ-778]
func TestIsrTheTableOfTheOrderIsACalcTableKeyedByThePlaceTheKGAndTheIDInTheOrderOfItsBytes(t *testing.T) {
	if !slices.Contains(pgschema.ComputeTables(), pgschema.TableCalcSeatLink) {
		t.Errorf("%s is not a table of the computation", pgschema.TableCalcSeatLink)
	}
	found := false
	for _, s := range igtPlan(t).Steps {
		if s.What != pgschema.WhatTable || s.Name != pgschema.TableCalcSeatLink {
			continue
		}
		found = true
		for _, want := range []string{"PRIMARY KEY (place, fresh, ref)", `ref text COLLATE "C" NOT NULL`, "place integer NOT NULL", "fresh boolean NOT NULL"} {
			if !strings.Contains(s.SQL, want) {
				t.Errorf("%s has not %s: %s", s.Name, want, s.SQL)
			}
		}
	}
	if !found {
		t.Errorf("the plan makes no %s", pgschema.TableCalcSeatLink)
	}
}
