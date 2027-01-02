package main

import "testing"

// A value two strong keys dispute is the identifier of no object, whatever was read first: the object that had it loses it, and a KG built from nothing never gives it
// (ADR-0266 decision 2.4: a claim of an identifier follows the rule of the line of the index).
//
// [REQ-2057] [REQ-2054]
func TestIdentityADisputedValueIsTheIdentifierOfNoObject(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/3", "S3 M1")
	w.are("the mac of the one server", "S3: a/3")
	w.server("a/4", "S4 M1")
	w.are("the mac is nobody's", "S3: a/3", "S4: a/4")
	w.rebuilt("fresh", "src_a", "src_b", "src_c")
	w.server("a/4", "S4")
	w.are("only one gives the mac", "S3: a/3", "S4: a/4")
}

// A weak key that records of both sides of a decision of different give is nobody's, as a key that two strong values claim is: no object holds it as a line or an
// identifier, and a record that gives only it is under no object, whatever was read first (ADR-0266 decision 2.4).
//
// [REQ-2051] [REQ-2054] [REQ-2057]
func TestIdentityAWeakKeyOfBothSidesOfADifferentIsNobodys(t *testing.T) {
	w := idwPair(t)
	w.decide("different", w.nat("S1"), w.nat("U1"))
	w.decided("applied")
	w.server("a/1", "S1 M1")
	w.server("b/1", "U1 M1")
	w.server("b/9", "M1")
	w.runSays("src_b", "identity_conflict")
	w.are("the mac is nobody's", "S1: a/1", "U1: b/1")
	w.decided("applied") // a weak key the two have in common contradicts nothing
	w.rebuilt("ab", "src_a", "src_b", "src_c")
	w.rebuilt("ba", "src_b", "src_a", "src_c")
}

// The same when the value reaches one side through a record of no side: the two sides are not joined through it, and neither gets a value of the way.
//
// [REQ-2051] [REQ-2054]
func TestIdentityAWeakChainBetweenTheSidesOfADifferentIsNobodys(t *testing.T) {
	w := idwPair(t)
	w.decide("different", w.nat("S1"), w.nat("U1"))
	w.decided("applied")
	w.server("a/1", "S1 M1")
	w.server("b/1", "U1")
	w.are("the mac is of the side that gives it", "S1: a/1", "U1: b/1")
	w.server("b/1", "U1 M1")
	w.server("a/2", "S1")
	w.are("the mac is nobody's", "S1: a/1 a/2", "U1: b/1")
	w.rebuilt("fresh", "src_b", "src_a", "src_c")
}
