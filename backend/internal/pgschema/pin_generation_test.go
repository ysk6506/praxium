package pgschema_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The generator version 16 (ADR-0198): the set of the query schema for a large apply can be pinned to a change number. Every helper of the tests starts
// with pin.

// [REQ-129]
func TestPinDiffFromGeneratorFifteenToSixteenHasNoStepBecauseOnlyTheViewsChange(t *testing.T) {
	next := igtPlan(t).Manifest
	next.GeneratorVersion = 16
	old := next
	old.GeneratorVersion = 15
	delta, err := pgschema.Diff(old, next)
	if err != nil {
		t.Fatal(err)
	}
	if len(delta.Steps) != 0 {
		t.Fatalf("the generator version 16 adds %d steps to a schema of version 15", len(delta.Steps))
	}
}

// Only the set for a large apply knows the pin, and in it every view and function that reads the KG as of a change number reads the pin, and the
// tables of the volatile values are left out of a pinned read.
//
// [REQ-129]
func TestPinOnlyTheSetOfALargeApplyReadsThePinAndItReadsNoVolatileValueThen(t *testing.T) {
	plan := qscStandardPlan(t)
	var plain, marked, volatileJoins int
	for _, s := range plan.Query {
		if s.What != pgschema.WhatView && s.What != pgschema.WhatFunction {
			continue
		}
		pinned := strings.Contains(s.SQL, pgschema.PinSetting)
		if strings.Contains(s.Name, "_w.") || strings.Contains(s.SQL, "_w.") {
			if pinned {
				marked++
			}
			if strings.Contains(s.SQL, "WHERE NOT COALESCE(current_setting('"+pgschema.PinSetting+"'") {
				volatileJoins++
			}
			continue
		}
		if pinned {
			plain++
		}
	}
	if plain != 0 {
		t.Errorf("%d objects of the plain set read the pin", plain)
	}
	if marked == 0 || volatileJoins == 0 {
		t.Errorf("the set for a large apply has %d objects that read the pin and %d that leave the volatile values out of a pinned read", marked, volatileJoins)
	}
}
