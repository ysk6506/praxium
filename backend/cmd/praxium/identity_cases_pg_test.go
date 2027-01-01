package main

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The cases of the thought experiment of ADR-0266, one test each, in the words of the ADR: a/1 is a record of the first source, S1 a key made of a manufacturer and a
// serial number, U1 a system uuid, M1 the address of a management controller. "are" holds which records each object holds, by the key its id is made from, and holds
// the KG to the reference model. The data is made up.

// Case 1, a value is not lost: after a same whose survivor is the second source's object, reading only the first source keeps what only the second one says.
//
// [REQ-2040]
func TestIdentityOneSourceReadAfterSameKeepsTheOtherValues(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1")
	w.set("b/1", idwServer{u: idwValue("U1"), mem: 256})
	w.run("src_b")
	w.are("two servers", "S1: a/1", "U1: b/1")
	w.decide("same", w.nat("U1"), w.nat("S1"))
	w.are("decided to be one", "U1: a/1 b/1")
	w.hasMerge("main", "decided to be one", "S1", "U1")
	r := w.servers["a/1"]
	r.host = "h-new.example.test"
	w.set("a/1", r)
	w.run("src_a")
	w.are("the first source read again alone", "U1: a/1 b/1") // the memory of 256 GiB is held by the model
}

// idwChain is three servers under two decisions, one on the other: the uuid's object into the serial number's, and that into the address's.
func idwChain(t *testing.T) *idwWorld {
	t.Helper()
	w := idwPair(t)
	w.server("b/2", "M1")
	s, u, m := w.nat("S1"), w.nat("U1"), w.nat("M1")
	d1, d2 := w.decision("same", s, u), w.decision("same", m, s)
	w.rule(d1)
	w.are("the first decision", "S1: a/1 b/1", "M1: b/2")
	w.rule(d2)
	w.are("the chain", "M1: a/1 b/1 b/2")
	return w
}

// Case 2, a chain: taking back the inner same splits off only that object, and taking back the outer one only the other.
//
// [REQ-2044]
func TestIdentityInnerRevertOfAChainSplitsOnlyThatObject(t *testing.T) {
	pgconn.TestInParallel(t)
	t.Run("the inner decision", func(t *testing.T) {
		t.Parallel()
		w := idwChain(t)
		w.turn(w.nat("S1"), w.nat("U1"), "different")
		w.are("the inner decision taken back", "M1: a/1 b/2", "U1: b/1")
	})
	t.Run("the outer decision", func(t *testing.T) {
		t.Parallel()
		w := idwChain(t)
		w.turn(w.nat("M1"), w.nat("S1"), "different")
		w.are("the outer decision taken back", "S1: a/1 b/1", "M1: b/2")
	})
}

// Case 3 (D1): the key of the absorbed side changes while the two are one. The decision holds by the record it was made about, in the KG that was there and in one
// built from nothing, and taking it back gives the changed record an object of its own.
//
// [REQ-2050] [REQ-2054]
func TestIdentityDecisionHoldsAfterAKeyChangeInAKGBuiltFromNothing(t *testing.T) {
	w := idwPair(t)
	s, u := w.nat("S1"), w.nat("U1")
	w.decide("same", s, u)
	w.are("decided to be one", "S1: a/1 b/1")
	w.server("b/1", "U2")
	w.are("the uuid changed while they are one", "S1: a/1 b/1")
	w.newKG("fresh")
	w.readInto("fresh", "src_a", nil)
	w.readInto("fresh", "src_b", nil)
	w.kgAre("fresh", "built from nothing", "S1: a/1 b/1")
	w.turn(s, u, "different")
	w.are("taken back", "S1: a/1", "U2: b/1")
}

// Case 4 (D2): children of one key under a merged parent are one object; a decision that they are two is refused, and splitting the parents puts each back.
//
// [REQ-2048] [REQ-2049]
func TestIdentityDifferentChildrenUnderMergedParentsIsRefused(t *testing.T) {
	w := idwPair(t)
	w.cpu("c/1", "S1", "0")
	w.cpu("c/2", "U1", "0")
	w.cpusAre("a processor on each", "S1#0: c/1", "U1#0: c/2")
	c1, c2 := w.cpuNat("S1#0"), w.cpuNat("U1#0")
	w.decide("same", w.nat("S1"), w.nat("U1"))
	w.cpusAre("one processor under the merged server", "S1#0: c/1 c/2")
	events := w.kgEvents("main")
	i := slices.IndexFunc(events, func(e splEvent) bool { return e.kind == "merge" && e.retired == c2 && e.into == c1 })
	if i < 0 {
		t.Fatalf("no merge event of the processor %s into %s: %v", c2, c1, events)
	}
	a := w.idwSend(http.MethodPost, "/v1/kgs/main/identity-events/"+events[i].id+":revert", "", `{"reason":"two processors"}`)
	if a.status != http.StatusConflict || !strings.Contains(a.text, "parent_merged_first") {
		t.Errorf("the decision that the two processors are different: %d %s", a.status, a.text)
	}
	w.turn(w.nat("S1"), w.nat("U1"), "different")
	w.cpusAre("the servers split again", "S1#0: c/1", "U1#0: c/2")
}

// Case 5 (S1): the decision is there before the first read of a KG, then it is turned to different.
//
// [REQ-2045] [REQ-2051]
func TestIdentitySameBeforeFirstReadThenDifferent(t *testing.T) {
	w := idwPair(t)
	s, u := w.nat("S1"), w.nat("U1")
	w.decide("same", s, u)
	w.are("decided in the KG main", "S1: a/1 b/1")
	w.newKG("fresh")
	w.readInto("fresh", "src_a", nil)
	w.kgAre("fresh", "the first source read", "S1: a/1")
	w.readInto("fresh", "src_b", nil)
	w.kgAre("fresh", "the second source read", "S1: a/1 b/1")
	w.hasMerge("fresh", "a decision that held from the first read", "U1", "S1")
	w.turn(s, u, "different")
	w.kgAre("fresh", "turned to different", "S1: a/1", "U1: b/1")
}

// idwParents is two merged servers with a processor named by each of their keys in one socket.
func idwParents(t *testing.T) *idwWorld {
	t.Helper()
	w := idwPair(t)
	w.cpu("c/1", "S1", "0")
	w.cpu("c/2", "U1", "0")
	w.decide("same", w.nat("S1"), w.nat("U1"))
	w.cpusAre("one processor under the merged server", "S1#0: c/1 c/2")
	return w
}

// Case 6a (B1): the record of the survivor's side goes while the two are one. The other record keeps the object, and the processor named by the key that is gone has
// no parent.
//
// [REQ-2043]
func TestIdentityParentRecordGoneWhileMerged(t *testing.T) {
	w := idwParents(t)
	w.remove("a/1")
	w.are("the record of the survivor's side is gone", "S1: b/1")
	w.cpusAre("its processor keeps what is left", "S1#0: c/2")
}

// Case 6b (s3): then the decision is taken back, with no record on the survivor's side.
//
// [REQ-2044]
func TestIdentitySplitWhenSurvivorSideHasNoRecord(t *testing.T) {
	w := idwParents(t)
	s, u := w.nat("S1"), w.nat("U1")
	w.remove("a/1")
	w.turn(s, u, "different")
	w.are("split with no record on the survivor's side", "U1: b/1")
	w.cpusAre("the processor follows", "U1#0: c/2")
}

// Case 7 (B2): a processor under the absorbed server keeps its object while merged and stands on its server again after the split.
//
// [REQ-2044] [REQ-2046]
func TestIdentityPartOfFollowsAfterSplit(t *testing.T) {
	w := idwPair(t)
	w.cpu("c/1", "S1", "0")
	w.cpu("c/2", "U1", "1")
	w.decide("same", w.nat("S1"), w.nat("U1"))
	w.cpusAre("both under the merged server", "S1#0: c/1", "U1#1: c/2")
	w.turn(w.nat("S1"), w.nat("U1"), "different")
	w.cpusAre("each under its own", "S1#0: c/1", "U1#1: c/2")
}

// Case 8 (B3): a key leaves a record. What the records no longer join is apart again, each with the values of its own source.
//
// [REQ-2040] [REQ-2044]
func TestIdentityKeyMovedToAnotherRecordAndSourceRefs(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1 U1")
	w.server("b/1", "U1")
	w.are("joined by the record", "S1: a/1 b/1")
	w.server("a/1", "S1")
	w.are("the uuid left the record", "S1: a/1", "U1: b/1")
	w.s.splIs(t, "split", w.nat("S1"), "src_a", "system_uuid=", "name=1")
	w.s.splIs(t, "split", w.nat("U1"), "src_b", "serial_number=", "name=1")
}

// Case 9: the key of a parent changes. The children named by the new key are new objects and the ones still named by the old key are closed.
//
// [REQ-2040] [REQ-2060]
func TestIdentityParentKeyChangedClosesChildrenOfTheOldKey(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "U1")
	w.cpu("c/1", "U1", "0")
	w.cpu("c/2", "U1", "1")
	w.cpusAre("two processors", "U1#0: c/1", "U1#1: c/2")
	w.server("a/1", "U2")
	w.are("the uuid of the server changed", "U2: a/1")
	w.cpu("c/1", "U2", "0")
	w.cpusAre("one names the new uuid", "U2#0: c/1")
}

// Case 10: two processors of one key that differ only in their name are one object, and the name is chosen by the same rule in a KG built from nothing.
//
// [REQ-2054]
func TestIdentityChildNameTieIsTheSameRule(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1")
	w.cpu("c/1", "S1", "0")
	w.cpu("c/2", "S1", "0")
	w.cpusAre("one processor", "S1#0: c/1 c/2")
	w.eventsStay("one processor")
	w.rebuilt("fresh", "src_a", "src_b", "src_c")
}

// A record that comes later gives the keys of two servers that have a processor each in one socket: the servers are one, and so are the processors, as a KG built from
// nothing makes them. Either side may be the one whose record changed.
//
// [REQ-2048] [REQ-2058]
func TestIdentityARecordThatMergesTwoServersMergesTheirProcessors(t *testing.T) {
	for _, changed := range []struct{ record, keys string }{{"b/1", "S1 U1"}, {"a/1", "S1 U1"}} {
		t.Run(changed.record, func(t *testing.T) {
			w := idwPair(t)
			w.cpu("c/1", "S1", "0")
			w.cpu("c/2", "U1", "0")
			w.cpusAre("a processor on each", "S1#0: c/1", "U1#0: c/2")
			w.server(changed.record, changed.keys)
			w.are("one server", "S1: a/1 b/1")
			w.cpusAre("one processor", "S1#0: c/1 c/2")
		})
	}
}

// Processors read before their servers, in a KG built under decisions of same that a record of a weak key adds to: the servers are one and so are the processors of one
// socket, and reading again changes nothing (ADR-0266 decisions 2 and 4).
//
// [REQ-2048] [REQ-2054]
func TestIdentityChildrenReadBeforeTheirParentsAreOneWhenTheParentsAre(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/2", "S2")
	w.server("a/3", "S3 M1")
	w.server("b/1", "U1")
	w.server("b/2", "M1")
	w.cpu("c/2", "S2", "0")
	w.cpu("c/3", "S3", "0")
	w.cpu("c/u", "U1", "0")
	w.decide("same", w.nat("S2"), w.nat("S3"))
	w.decide("same", w.nat("S2"), w.nat("U1"))
	w.cpusAre("one processor", "S2#0: c/2 c/3 c/u")
	for i, order := range [][]string{{"src_c", "src_b", "src_a"}, {"src_b", "src_c", "src_a"}} {
		kg := fmt.Sprintf("once-%d", i)
		w.newKG(kg)
		for _, source := range order {
			w.readInto(kg, source, nil)
		}
		w.kgGroupsAre(kg, fmt.Sprintf("the sources read in the order %v", order), []string{"a/2 a/3 b/1 b/2"}, []string{"c/2 c/3 c/u"})
	}
}

// Two servers with a processor each in one socket are joined by two new records of a third weak key, each of which gives a key of one of the two servers only: the
// processors are one as the servers are (ADR-0266 decision 2).
//
// [REQ-2048] [REQ-2054]
func TestIdentityServersJoinedByAChainOfNewRecordsJoinTheirProcessors(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("b/1", "U1")
	w.server("b/2", "S2")
	w.cpu("c/u", "U1", "0")
	w.cpu("c/2", "S2", "0")
	w.cpusAre("a processor on each", "U1#0: c/u", "S2#0: c/2")
	w.with("a/3", "S2 M1")
	w.server("a/4", "U1 M1")
	w.settle("one server and one processor")
	w.modelGroupsAre("the chain", []string{"a/3 a/4 b/1 b/2"}, []string{"c/2 c/u"})
}

// modelGroupsAre holds the reference model to the groups of records of the servers and of the processors.
func (w *idwWorld) modelGroupsAre(what string, servers, cpus []string) {
	w.t.Helper()
	s := w.expected()
	if got, want := idwGroups(s, "server"), idwGroupLines(servers); !slices.Equal(got, want) {
		w.t.Fatalf("%s: the reference model gives the servers %q, the rules give %q", what, got, want)
	}
	if got, want := idwGroups(s, "cpu"), idwGroupLines(cpus); !slices.Equal(got, want) {
		w.t.Fatalf("%s: the reference model gives the processors %q, the rules give %q", what, got, want)
	}
}

// idwGroups are the records of each object of one kind of a state, and idwGroupLines the same of lines of record names.
func idwGroups(s idwState, kind string) []string {
	return slices.Sorted(maps.Values(idwOfCase(s, kind)))
}

func idwGroupLines(lines []string) []string {
	var out []string
	for _, line := range lines {
		out = append(out, idwRecords(strings.Fields(line)))
	}
	slices.Sort(out)
	return out
}

// kgGroupsAre waits until the records of the servers and of the processors of a KG are in the groups given and the server is quiet. The ids are not held: the id of an
// object goes with what the KG read first (ADR-0266 decision 3).
func (w *idwWorld) kgGroupsAre(kg, what string, servers, cpus []string) {
	w.t.Helper()
	w.modelGroupsAre(what, servers, cpus)
	for tries := 0; ; tries++ {
		s := w.observed(kg)
		gotServers, gotCPUs := idwGroups(s, "server"), idwGroups(s, "cpu")
		if slices.Equal(gotServers, idwGroupLines(servers)) && slices.Equal(gotCPUs, idwGroupLines(cpus)) && !w.busy() {
			return
		}
		if tries > 100 {
			w.t.Fatalf("%s: the KG %s has servers %q and processors %q, the rules give %q and %q", what, kg, gotServers, gotCPUs, idwGroupLines(servers), idwGroupLines(cpus))
		}
		w.wait()
	}
}
