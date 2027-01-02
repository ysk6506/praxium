package main

import "testing"

// The cases the random orders found, each made as small as it still fails.

// [REQ-2040]
func TestIdentityASameOfARecordOfAWeakKeyAloneKeepsItsIdentifier(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/2", "M2")
	w.server("a/1", "S1 M1")
	w.decide("same", w.id("a/2"), w.id("a/1"))
	w.are("the two are one", "M2: a/1 a/2")
}
