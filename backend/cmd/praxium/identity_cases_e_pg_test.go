package main

import "testing"

// The further cases of the thought experiment of ADR-0266 (E1, E2 and E4 to E21), in its words. E3 is TestDecisionContradictionIsRefused; E7 is in what E2 and E20 hold
// of an identifier two records give.

// E1: one record gives the keys of two objects that are decided to be different. The key of the other side is left out of it.
//
// [REQ-2051]
func TestIdentityE1OneRecordWithKeysOfTwoDifferentObjects(t *testing.T) {
	w := idwPair(t)
	w.decide("different", w.nat("S1"), w.nat("U1"))
	w.with("a/1", "S1 U1")
	w.runSays("src_a", "identity_conflict")
	w.are("the record gives both keys", "S1: a/1", "U1: b/1")
}

// E2: a weak key that two records share would join the two sides of a different. It does not join them.
//
// [REQ-2051]
func TestIdentityE2AWeakKeyDoesNotJoinDifferentObjects(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1 M1")
	w.server("b/1", "U1")
	w.decide("different", w.nat("S1"), w.nat("U1"))
	w.server("b/1", "U1 M1")
	w.are("the weak key is on both sides", "S1: a/1", "U1: b/1")
	w.decided("applied") // a weak key the two have in common contradicts nothing
}

// A record that gives a strong key of each side of a different is data that contradicts the decision. The decision holds and is told as decision_contradicted, also after
// a run that reads nothing of the two, until the record says otherwise.
//
// [REQ-2028] [REQ-2051]
func TestIdentityADifferentTheDataContradictsIsToldSo(t *testing.T) {
	w := idwPair(t)
	w.decide("different", w.nat("S1"), w.nat("U1"))
	w.decided("applied")
	w.server("a/1", "S1 U1")
	w.are("different wins over the record", "S1: a/1", "U1: b/1")
	w.decided("decision_contradicted")
	w.server("a/2", "S2")
	w.decided("decision_contradicted")
	w.server("a/1", "S1")
	w.are("the record gives the key of one side again", "S1: a/1", "U1: b/1", "S2: a/2")
	w.decided("applied")
}

// decided waits until the KG main is computed, and reads how its only decision was kept.
func (w *idwWorld) decided(want string) {
	w.t.Helper()
	w.settle("the decision is computed")
	var got string
	if err := w.s.db.QueryRow(`SELECT r.state FROM dup_result r JOIN kg_catalog k USING (kg_id) WHERE k.name = 'main'`).Scan(&got); err != nil {
		w.t.Fatalf("read how the decision was kept: %v", err)
	}
	if got != want {
		w.t.Errorf("the decision is %s, want %s (after %s)", got, want, w.history[len(w.history)-1])
	}
}

// E4: in a KG that knows the server by its uuid, a decision whose survivor is not there keeps the id that is there.
//
// [REQ-2043]
func TestIdentityE4SurvivorThatIsNotInTheKG(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1")
	w.server("b/2", "M1")
	w.decide("same", w.nat("S1"), w.nat("M1"))
	w.are("decided in the KG main", "S1: a/1 b/2")
	w.newKG("other")
	first := map[string]idwServer{"a/0": w.servers["a/0"], "a/1": {u: idwValue("U1"), host: "h-a-1.example.test", rack: "T1"}}
	w.readInto("other", "src_a", first)
	w.kgAre("other", "known by its uuid", "U1: a/1")
	first["a/1"] = idwServer{s: idwValue("S1"), u: idwValue("U1"), host: "h-a-1.example.test", rack: "T1"}
	w.readInto("other", "src_a", first)
	w.readInto("other", "src_b", nil)
	w.kgAre("other", "the other object of the decision is read", "U1: a/1 b/2")
}

// E9: the object of a feed that does not retire objects stays when a split leaves it without a record, with its name and nothing the records gave.
//
// [REQ-2053] [REQ-2061]
func TestIdentityE9AnObjectThatStaysLosesTheValuesOfASplit(t *testing.T) {
	w := idwUp(t, idwOptions{keeps: true})
	w.server("a/1", "S1")
	w.server("b/1", "U1")
	s, u := w.nat("S1"), w.nat("U1")
	w.decide("same", s, u)
	w.remove("a/1")
	w.are("its own record is gone", "S1: b/1")
	d := w.model.dec[0]
	d.verdict, d.survivor = "different", ""
	idwTaken(t, w.write("PhysicalServer", []idmDecision{d}))
	w.model.dec = []idmDecision{d}
	w.computeModel()
	splWait(t, "the record of the second source is split off", nil, func() bool {
		return w.s.splGet(t, u).id == u && !w.busy()
	})
	// the name is the one value left, and it came from no record: the answer names no source of it ("<nil>")
	w.s.splIs(t, "the object that stays", s, "<nil>", "name=1", "system_uuid=", "serial_number=", "manufacturer=", "hostname=")
}

// E10: one record of an object of many goes: only the values are computed again.
//
// [REQ-2055]
func TestIdentityE10OneRecordOfAnObjectOfManyGoes(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1")
	w.server("b/1", "S1")
	w.server("b/2", "S1")
	w.are("one object", "S1: a/1 b/1 b/2")
	events := len(w.kgEvents("main"))
	w.remove("b/2")
	w.are("one record gone", "S1: a/1 b/1")
	if got := len(w.kgEvents("main")); got != events {
		t.Errorf("a record that goes from an object made %d identity events", got-events)
	}
}

// E12: a decision that changes only the survivor keeps the grouping and turns the ids over.
//
// [REQ-2043]
func TestIdentityE12OnlyTheSurvivorOfADecisionChanges(t *testing.T) {
	w := idwPair(t)
	s, u := w.nat("S1"), w.nat("U1")
	w.decide("same", s, u)
	w.are("survivor S1", "S1: a/1 b/1")
	w.turn(u, s, "same")
	w.are("survivor U1", "U1: a/1 b/1")
	w.hasMerge("main", "survivor turned", "S1", "U1")
	w.answers("survivor turned", s, u)
}

// E13: the keys of two records of one source are exchanged: each record follows its key.
//
// [REQ-2043]
func TestIdentityE13TwoKeysAreExchanged(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.with("a/1", "S1")
	w.server("a/2", "S2")
	w.with("a/1", "S2")
	w.server("a/2", "S1")
	w.are("exchanged", "S2: a/1", "S1: a/2")
}

// E14: a record takes a new key and, in the same read, a new record has its old one: the id stays with the key.
//
// [REQ-2043] [REQ-2060]
func TestIdentityE14TheOldKeyIsOnANewRecord(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1")
	w.with("a/1", "S9")
	w.server("a/2", "S1")
	w.are("the key moved", "S9: a/1", "S1: a/2")
}

// E15, first half: the row a decision was made about is written over with another device while another record still gives the old serial number: the decision follows
// the key.
//
// [REQ-2050]
func TestIdentityE15TheRowIsWrittenOverAndAnotherStillGivesTheKey(t *testing.T) {
	w := idwPair(t)
	w.server("b/2", "S1")
	w.decide("same", w.nat("S1"), w.nat("U1"))
	w.are("decided", "S1: a/1 b/1 b/2")
	w.server("a/1", "S7")
	w.are("the row is another device now", "S1: b/1 b/2", "S7: a/1")
}

// E15, second half: nobody gives the old serial number: the decision holds by the record.
//
// [REQ-2050]
func TestIdentityE15TheRowIsWrittenOverAndNobodyGivesTheKey(t *testing.T) {
	w := idwPair(t)
	w.decide("same", w.nat("S1"), w.nat("U1"))
	w.server("a/1", "S7")
	w.are("the record holds the decision", "S1: a/1 b/1")
}

// E16: the uuid goes to another record and the first one is corrected: the decision follows the key.
//
// [REQ-2050]
func TestIdentityE16TheKeyOfADecisionGoesToAnotherRecord(t *testing.T) {
	w := idwPair(t)
	w.decide("same", w.nat("S1"), w.nat("U1"))
	w.with("b/1", "U2")
	w.server("b/2", "U1")
	w.are("the uuid is on another record", "S1: a/1 b/2", "U2: b/1")
}

// E17: records that share keys one after another are one object, as long as no two values of one strong key meet.
//
// [REQ-2040]
func TestIdentityE17OneSerialNumberIsOneObject(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1")
	w.server("b/1", "S1 U1")
	w.server("b/2", "U1")
	w.are("one object", "S1: a/1 b/1 b/2")
}

// E18: two groups claim one id at the same rank: the one whose key comes first takes it.
//
// [REQ-2043]
func TestIdentityE18TwoGroupsClaimOneID(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.with("a/1", "U1")
	w.server("a/2", "U1")
	w.with("a/1", "U1 S1")
	w.server("a/2", "U1 M1")
	w.are("one object", "U1: a/1 a/2")
	w.with("a/1", "S1")
	w.server("a/2", "M1")
	w.are("both drop the uuid", "U1: a/1", "M1: a/2")
}

// E19: two servers report one uuid (a clone). One of them has it, by the order of the keys of the serial numbers, and the run says the conflict.
//
// [REQ-2057]
func TestIdentityE19OneUUIDWithTwoSerialNumbers(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1 U1")
	w.with("b/1", "S2 U1")
	w.runSays("src_b", "identity_conflict")
	w.settle("two serial numbers")
	w.eventsStay("two serial numbers")
}

// E20: two records that share the address of a management controller are one.
//
// [REQ-2040]
func TestIdentityE20AWeakKeyJoins(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1 M1")
	w.server("b/1", "U1 M1")
	w.are("one object", "S1: a/1 b/1")
}

// E21: with two serial numbers it does not join them, and one of the two has the address.
//
// [REQ-2057]
func TestIdentityE21AWeakKeyDoesNotJoinTwoSerialNumbers(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1 M1")
	w.server("b/1", "S2 M1")
	w.are("two objects", "S1: a/1", "S2: b/1")
}
