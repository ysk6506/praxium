package main

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
)

// [REQ-1931]
// A decision of different that keeps the same key for both objects gives no edge between that key and itself: a record that holds the key alone would be taken to hold both
// keys of the pair and lose its only key. The keys that differ still give their edges.
func TestAKeyBothObjectsHoldGivesNoEdgeBetweenItselfAndItself(t *testing.T) {
	row := duplicates.ExceptionRow{Pair: []string{"obj_a", "obj_b"}, Verdict: duplicates.VerdictDifferent, Reason: "two chassis", Keys: []duplicates.ExceptionKey{
		{Object: "obj_a", Scheme: "pr.physical_server.system_uuid", Value: "uuid-1"},
		{Object: "obj_b", Scheme: "pr.physical_server.system_uuid", Value: "uuid-1"},
	}}
	if got := edgesOf(1, "ot_x", row); len(got) != 0 {
		t.Fatalf("edges of a key that both hold: %+v", got)
	}
	row.Keys = append(row.Keys, duplicates.ExceptionKey{Object: "obj_a", Scheme: "pr.physical_server.system_uuid", Value: "uuid-2"})
	got := edgesOf(1, "ot_x", row)
	if len(got) != 1 || got[0].Same {
		t.Fatalf("edges: %+v", got)
	}
}
