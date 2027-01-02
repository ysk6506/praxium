package main

import (
	"maps"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The cases the random orders found, each made as small as it still fails.

// [REQ-2040]
func TestIdentityASameOfARecordOfAWeakKeyAloneKeepsItsIdentifier(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/2", "M2")
	w.server("a/1", "S1 M1")
	w.decide("same", w.id("a/2"), w.id("a/1"))
	w.are("the two are one", "M2: a/1 a/2")
}

// ADR-0266 worked case 9: a child whose parent key no server gives resolves to no parent, and its object closes.
// [REQ-2040]
func TestIdentityAChildWhoseNewParentNoServerHasIsNotKeptAtTheOldOne(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1")
	w.cpu("c/1", "S1", "0")
	w.cpusAre("under the server", "S1#0: c/1")
	w.cpu("c/1", "S9", "0")
	w.settle("the parent of the processor is nowhere")
}

// A record that gives one of two values a group has of a strong scheme: the two groups have other values, so the value is nobody's (ADR-0266 decision 2.4),
// whether that record is read with the others or after them.
// [REQ-2040]
func TestIdentityAValueOneRecordSharesWithAGroupOfTwoValuesIsNobodys(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("b/1", "S1 U1")
	w.server("b/2", "S1 U2")
	w.cpu("c/2", "U1", "1")
	w.server("a/2", "U1")
	w.settle("the value is nobody's")
	// A KG that reads the same from nothing says the same, also after the run of a source that has neither record: the record that waits is read again by it.
	w.newKG("fresh")
	for _, source := range []string{"src_b", "src_a", "src_c"} {
		w.read1("fresh", source)
	}
	w.kgAre("fresh", "built from nothing", "S1: b/1 b/2")
}

// A processor that comes to name its server by the other kind of key is another record of another dataset: the one of before stays
// where it was until the reads that did not give it have retired it, and then the KG is the one of the model again. The random
// orders take the record out before they change the kind, so this holds what stands in between.
// [REQ-2040]
func TestIdentityAProcessorThatNamesItsServerByTheOtherKindOfKeyIsTwoRecordsUntilTheOldOneIsRetired(t *testing.T) {
	for _, c := range []struct {
		name, parent, socket string
		between              []string
	}{
		{"the same place", "U1", "0", []string{"S1#0: c/1 c/1"}},
		{"another socket", "U1", "1", []string{"S1#0: c/1", "S1#1: c/1"}},
		{"a server nobody has", "U9", "0", []string{"S1#0: c/1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := idwUp(t, idwOptions{})
			w.server("a/1", "S1 U1")
			w.cpu("c/1", "S1", "0")
			w.cpus["c/1"] = idwCPU{by: "U", parent: idwValue(c.parent), socket: c.socket, vendor: "Acme"}
			w.run("src_c")
			want := idwWanted(w.cpuNat, c.between)
			deadline := time.After(*idwWait)
			for got := idwOfCase(w.observed("main"), "cpu"); !maps.Equal(got, want) || w.busy(); got = idwOfCase(w.observed("main"), "cpu") {
				select {
				case <-deadline:
					t.Fatalf("before the old record is retired the KG has %s, want %s", w.named(got), w.named(want))
				default:
				}
				w.wait()
			}
			if _, err := w.s.clock.Advance(ingest.UnseenSpan); err != nil {
				t.Fatal(err)
			}
			for i := 1; i < ingest.UnseenRuns; i++ {
				w.run("src_c")
			}
			w.settle("the old record is retired")
		})
	}
}

// A key that the only record that gave it has replaced by one the object has already is a key nobody gives: what names its parent by it has no parent, as in a KG built
// from nothing (ADR-0265, ADR-0266 worked case 9).
// [REQ-2040]
func TestIdentityAKeyReplacedByOneTheObjectHasIsNoParentAnyMore(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/2", "S1")
	w.cpu("c/2", "U2", "1")
	w.server("b/2", "S1 U2")
	w.server("a/2", "S1 U1 M2")
	w.server("b/2", "S1 U1 M2")
	w.settle("the key the processor names is nobody's")
}

// A key that is nobody's is none a record has (ADR-0266 decision 2.4): a record whose only unchanged key is a disputed one has replaced every key it had, and is a new
// object (decision 3).
// [REQ-2040] [REQ-2060]
func TestIdentityADisputedKeyKeepsNoRecordUnderItsObject(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("b/3", "U1 M2")
	w.settle("the first record")
	w.server("b/1", "U2 M2")
	w.settle("the second record")
	w.decide("different", w.id("b/3"), w.id("b/1"))
	w.settle("different")
	w.cpu("c/2", "U2", "0")
	w.settle("its processor")
	w.server("b/1", "S1 M2")
	w.are("the key that did not change is nobody's", "U1: b/3", "S1: b/1")
}

// An object made for a record that an earlier merge had moved is still the object of the feed of that record: when the record leaves it again, no record stands under it
// and it is closed (ADR-0266 decisions 1 and 3, ADR-0118).
// [REQ-2040]
func TestIdentityAnObjectMadeForARecordAMergeHadMovedIsClosedWhenTheRecordLeaves(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/2", "S2 M1")
	w.settle("the first record")
	w.server("a/1", "U1")
	w.settle("the second record")
	w.server("a/2", "S1 U1 M1")
	w.settle("the two are one")
	w.server("a/1", "S2")
	w.settle("the second record takes the serial number of the first")
	w.server("a/2", "S1")
	w.settle("the first record is on its own again")
	w.server("a/2", "U1")
	w.are("its new object is left and closed", "S2: a/1", "U1: a/2")
}
