package duplicates_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
)

// [REQ-1931]
// An object that was merged into another has no keys now: what it held went to the survivor, so the strong keys of a pair read of it are none. An object that went
// into another is retired in the KG.
func TestAnObjectThatWasMergedHasNoStrongKeys(t *testing.T) {
	w := newWorld(t)
	first, second := w.bySerial("SN-1", "192.0.2.10"), w.bySerial("SN-2", "192.0.2.11")
	w.apply(first, second)
	a, b := w.fx.ServerID("SN-1"), w.fx.ServerID("SN-2")
	server, _ := w.fx.Reg.ObjectTypeByName("PhysicalServer")
	keys := func() []duplicates.ExceptionKey {
		t.Helper()
		snap, err := w.store.Snapshot(w.ctx, graph.ReadPoint{KG: w.kg.ID, Kind: graph.ReadLatest})
		if err != nil {
			t.Fatal(err)
		}
		got, err := duplicates.StrongKeysOf(w.ctx, w.fx.Reg, snap, server.ID, a, b)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	ofB := func(list []duplicates.ExceptionKey) (n int) {
		for _, k := range list {
			if k.Object == b.String() {
				n++
			}
		}
		return n
	}
	if before := keys(); ofB(before) == 0 {
		t.Fatalf("keys before: %+v", before)
	}
	w.retire(b)
	if after := keys(); ofB(after) != 0 {
		t.Errorf("the absorbed object has keys: %+v", after)
	}
}
