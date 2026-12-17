package duplicates_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
)

// [REQ-1931]
// An object that was merged into another has no keys now: what it held went to the survivor, so the strong keys of a pair read of it are none.
func TestAnObjectThatWasMergedHasNoStrongKeys(t *testing.T) {
	w, a, b, _, _ := mergeWorld(t, true)
	server, _ := w.fx.Reg.ObjectTypeByName("PhysicalServer")
	before, err := duplicates.StrongKeysOf(w.ctx, w.fx.Reg, w.planner().Snap, server.ID, a, b)
	if err != nil || len(before) == 0 {
		t.Fatalf("keys before: %+v %v", before, err)
	}
	mergeOf(t, w, a, b)
	keys, err := duplicates.StrongKeysOf(w.ctx, w.fx.Reg, w.planner().Snap, server.ID, a, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.Object == b.String() {
			t.Errorf("the absorbed object has the key %+v", k)
		}
	}
}
