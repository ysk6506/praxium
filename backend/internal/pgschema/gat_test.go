package pgschema_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// [REQ-1960] [REQ-1963]
// The run that keeps a KG from moving to a definition set is not one that waits for a person, and not one of a set above the number the KG moves to (ADR-0260); a run that
// keeps no set is. The stages that hold the gate of a KG leave out the one that waits for a person.
func TestGatTheRunThatKeepsAKGFromMovingIsNotOneThatWaitsForAPersonOrOfASetAbove(t *testing.T) {
	other := pgschema.RunOfOtherSetSQL()
	for _, want := range []string{"r.stage <> 'awaiting_confirmation'", "(d.run_no IS NULL OR d.definition_set_no <= $3)", "(d.run_no IS NULL OR d.definition_set_hash <> $2)"} {
		if !strings.Contains(other, want) {
			t.Errorf("the run that keeps a KG from moving: %q lacks %q", other, want)
		}
	}
	for _, s := range pgschema.RunHoldsKG() {
		if s == pgschema.RunAwaitingConfirmation {
			t.Errorf("a run that waits for a person holds the gate of its KG")
		}
	}
}
