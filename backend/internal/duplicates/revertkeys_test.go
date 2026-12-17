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
