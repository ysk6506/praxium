package main

import "testing"

// The cases E22 to E26 of ADR-0266: the orders in which the earlier forms of the rules of ids went wrong, step for step.

// E22 (a): the keys of a record all change into the key of an object that is apart. Both readings after it give that object.
//
// [REQ-2040] [REQ-2043]
func TestIdentityE22ARecordThatJoinsAnObjectThatWasApart(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "M1")
	w.server("a/2", "S1")
	w.server("a/1", "S1")
	w.are("joined", "S1: a/1 a/2")
	w.eventsStay("joined")
}

// E22 (b): after records join two objects, the serial number of the one that stayed is corrected: the object in use is kept.
//
// [REQ-2043]
func TestIdentityE22BTheSerialNumberIsCorrectedAfterARecordMerge(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1")
	w.server("b/1", "U1")
	w.server("a/2", "S1 U1")
	w.are("a record joins the two", "S1: a/1 a/2 b/1")
	w.with("a/1", "S9")
	w.server("a/2", "S9 U1")
	w.are("the serial number is corrected", "S1: a/1 a/2 b/1")
}

// E22 (c): a record loses the uuid and only a weak key is left: the object of the uuid stays.
//
// [REQ-2043] [REQ-2044]
func TestIdentityE22CARecordIsLeftWithAWeakKey(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1 U1")
	w.server("b/1", "U1 M1")
	w.are("one object", "S1: a/1 b/1")
	w.server("a/1", "S1")
	w.are("apart", "S1: a/1", "U1: b/1")
	w.server("b/1", "M1")
	w.are("only the address is left", "S1: a/1", "U1: b/1")
}

// E23: a same about an object that has the id of the weaker key of another: no record is taken apart.
//
// [REQ-2062]
func TestIdentityE23ASameDoesNotTakeRecordsApart(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("b/1", "U1")
	w.server("b/2", "S1 U1")
	w.server("a/1", "S2")
	w.are("two objects", "U1: b/1 b/2", "S2: a/1")
	w.decide("same", w.nat("U1"), w.nat("S2"))
	w.are("decided", "U1: a/1 b/1 b/2")
}

// E24: a record of a decided object moves to the other side, the decision is taken back and the other record loses its serial number: computing again changes nothing.
//
// [REQ-2040] [REQ-2044]
func TestIdentityE24ComputingAgainAfterAWithdrawnSameChangesNothing(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "U1 M2")
	w.server("b/1", "S2 U2")
	u, s := w.nat("U1"), w.nat("S2")
	w.decide("same", u, s)
	w.are("decided", "U1: a/1 b/1")
	w.server("a/1", "S2 M1")
	w.settle("a record moves to the other side")
	w.withdraw(u, s)
	w.settle("withdrawn")
	w.server("b/1", "U2")
	w.settle("the serial number is gone")
	w.eventsStay("after all")
}

// E25: objects that data merged before are decided to be one and the decision is taken back: the groups are as before.
//
// [REQ-2044]
func TestIdentityE25WithdrawingAfterARecordMergeGivesTheGroupsBack(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1")
	w.server("b/1", "U1")
	w.server("a/2", "S1 U1")
	w.server("b/2", "M1")
	w.are("a record joins two", "S1: a/1 a/2 b/1", "M1: b/2")
	s, m := w.nat("S1"), w.nat("M1")
	w.decide("same", s, m)
	w.are("decided", "S1: a/1 a/2 b/1 b/2")
	w.withdraw(s, m)
	w.are("withdrawn", "S1: a/1 a/2 b/1", "M1: b/2")
}

// E26: an object goes into another because a record loses its serial number, then a same and its withdrawal: the records take the older id back, and the id they had
// in between answers it.
//
// [REQ-2064]
func TestIdentityE26AnIDThatIsNotTakenBackAnswersTheOneThatIs(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1 M1")
	w.server("a/2", "S2 M1")
	s1, s2 := w.nat("S1"), w.nat("S2")
	w.are("two objects", "S1: a/1", "S2: a/2")
	w.server("a/1", "M1")
	w.are("the first loses its serial number", "S2: a/1 a/2")
	w.server("b/1", "U1")
	u := w.nat("U1")
	w.decide("same", u, s2)
	w.are("decided", "U1: a/1 a/2 b/1")
	w.withdraw(u, s2)
	w.are("withdrawn", "S1: a/1 a/2", "U1: b/1")
	w.answers("the id in between", s2, s1)
}
