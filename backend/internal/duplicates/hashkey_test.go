package duplicates_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-1701]
// The hash the evidence of a candidate keeps of a value is made under the key of the installation (ADR-0244): another key gives another hash (the provider derives the key of each KG: its own tests hold that), the same
// again gives the same, and the value is not in the hash text.
func TestTheHashOfAnEvidenceValueIsKeyedByTheInstallation(t *testing.T) {
	kg, err := kernel.ParseID[graph.KGKind]("kg-0000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	k1, k2 := graph.NewTestKeyProvider("one"), graph.NewTestKeyProvider("two")
	h := func(keys graph.KeyProvider, id graph.KGID, v string) string {
		t.Helper()
		got, err := duplicates.KeyedValueHash(keys, id, "ot.server", "management_address", v)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	base := h(k1, kg, "192.0.2.10")
	if base != h(k1, kg, "192.0.2.10") || base == h(k2, kg, "192.0.2.10") || base == h(k1, kg, "192.0.2.11") || base == duplicates.ValueHash("ot.server", "management_address", "192.0.2.10") {
		t.Fatalf("the keyed hash: %s", base)
	}
	if len(base) != 24 {
		t.Fatalf("the hash is 12 bytes of hex: %q", base)
	}
}

// [REQ-1703]
// A decision that replaces a row keeps the keys the row had of an object the new decision could read none of.
func TestAReplacedRowKeepsTheKeysOfAnObjectThatIsNotThereToRead(t *testing.T) {
	pair := []string{"obj_a", "obj_b"}
	held := []duplicates.ExceptionKey{{Object: "obj_a", Scheme: "is.x", Value: "1"}, {Object: "obj_b", Scheme: "is.x", Value: "2"}, {Object: "obj_z", Scheme: "is.x", Value: "9"}}
	fresh := []duplicates.ExceptionKey{{Object: "obj_b", Scheme: "is.x", Value: "3"}}
	got := duplicates.KeepKeys(fresh, held, pair)
	if len(got) != 2 || got[0].Value != "3" || got[1].Object != "obj_a" {
		t.Fatalf("the keys: %+v", got)
	}
}
