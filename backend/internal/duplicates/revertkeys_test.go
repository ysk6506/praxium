package duplicates_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
)

func keyOf(object, scheme, value string) duplicates.ExceptionKey {
	return duplicates.ExceptionKey{Object: object, Scheme: scheme, Value: value}
}

// [REQ-1931]
// The row that reverts a merge keeps for each object the keys it had when the merge was decided and the keys it gained since, and gives the survivor none of the keys it only
// got from the absorbed object by the merge: two keys that are the same are not kept apart.
func TestTheKeysOfARevertAreNotTheOnesTheMergeMovedToTheSurvivor(t *testing.T) {
	pair := []string{"obj_a", "obj_b"}
	held := []duplicates.ExceptionKey{keyOf("obj_a", "serial_number", "SN-1"), keyOf("obj_b", "system_uuid", "uuid-1")}
	fresh := []duplicates.ExceptionKey{keyOf("obj_a", "serial_number", "SN-1"), keyOf("obj_a", "system_uuid", "uuid-1"), keyOf("obj_b", "system_uuid", "uuid-1"), keyOf("obj_b", "serial_number", "SN-9"), keyOf("obj_c", "serial_number", "SN-3")}
	got := duplicates.RevertKeys(fresh, held, pair)
	want := map[duplicates.ExceptionKey]bool{keyOf("obj_a", "serial_number", "SN-1"): true, keyOf("obj_b", "system_uuid", "uuid-1"): true, keyOf("obj_b", "serial_number", "SN-9"): true}
	if len(got) != len(want) {
		t.Fatalf("keys: %+v", got)
	}
	for _, k := range got {
		if !want[k] {
			t.Errorf("a key that must not be kept: %+v", k)
		}
	}
}

// [REQ-1931]
// A key both objects held when the merge was decided stays with both: the pair is still one that has a key in common, which the decision of the person does not hide.
func TestAKeyBothHeldIsKeptWithBoth(t *testing.T) {
	pair := []string{"obj_a", "obj_b"}
	held := []duplicates.ExceptionKey{keyOf("obj_a", "system_uuid", "u"), keyOf("obj_b", "system_uuid", "u")}
	if got := duplicates.RevertKeys(held, held, pair); len(got) != 2 {
		t.Fatalf("keys: %+v", got)
	}
}

// [REQ-1937]
// Of a chain of merges, the row that joins the survivor to the object it went into keeps the keys of the object that went into the survivor before, until that merge is reverted:
// then the row of different gives the key to that other object and the outer row settles to the keys of the survivor's own.
func TestTheOuterRowOfAChainDropsTheKeysOfTheObjectThatWasSplitOff(t *testing.T) {
	inner := duplicates.ExceptionRow{Pair: []string{"obj_a", "obj_c"}, Verdict: duplicates.VerdictDifferent, Keys: []duplicates.ExceptionKey{keyOf("obj_a", "serial_number", "SN-1"), keyOf("obj_c", "system_uuid", "uuid-2")}}
	outer := duplicates.ExceptionRow{Pair: []string{"obj_a", "obj_b"}, Verdict: duplicates.VerdictSame, Keys: []duplicates.ExceptionKey{
		keyOf("obj_a", "serial_number", "SN-1"), keyOf("obj_a", "system_uuid", "uuid-2"), keyOf("obj_b", "system_uuid", "uuid-1")}}
	got := duplicates.SettleKeys([]duplicates.ExceptionRow{outer, inner})
	if len(got[0].Keys) != 2 || got[0].Keys[0] != keyOf("obj_a", "serial_number", "SN-1") || got[0].Keys[1] != keyOf("obj_b", "system_uuid", "uuid-1") {
		t.Fatalf("the settled keys: %+v", got[0].Keys)
	}
	if len(outer.Keys) != 3 {
		t.Fatalf("the row was changed: %+v", outer.Keys)
	}
	if again := duplicates.SettleKeys([]duplicates.ExceptionRow{outer}); len(again[0].Keys) != 3 {
		t.Fatalf("a row with no row of different keeps its keys: %+v", again[0].Keys)
	}
}
