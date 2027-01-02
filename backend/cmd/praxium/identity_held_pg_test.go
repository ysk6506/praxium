package main

import (
	"net/http"
	"strings"
	"testing"
)

// The two serial numbers of the one object of decisions of same are told once for that object (ADR-0266 decision 2.4), whatever ids the decisions name.

// idwSerialsTold counts how often the candidates given tell, in the KG, that their one object has two serial numbers.
func (w *idwWorld) idwSerialsTold(kg string, candidates ...string) (n int, said []string) {
	w.t.Helper()
	for _, id := range candidates {
		got := w.s.splCall(w.t, http.MethodGet, "/v1/kgs/"+kg+"/duplicate-candidates/"+id, "", "")
		if got.status != http.StatusOK {
			w.t.Fatalf("the candidate %s of %s: %d %s", id, kg, got.status, got.text)
		}
		n += strings.Count(got.text, `"location":"manufacturer+serial_number"`)
		said = append(said, got.text)
	}
	return n, said
}

// A KG that had a third object before it read the records of the pair: the one object has the id of that third one, so neither object of the decision is one now. Its two
// serial numbers are told all the same, and no longer once the object has one again.
//
// [REQ-2057]
func TestIdentityTwoSerialsAreToldWhenNeitherObjectOfTheDecisionIsOneNow(t *testing.T) {
	w, one, other, candidate := idwDisputed(t)
	w.decide("same", one, other)
	w.settle("the two are one")
	w.newKG("copy")
	w.readInto("copy", "src_a", map[string]idwServer{"a/9": idwKeys(idwServer{host: "h-a-9.example.test", rack: "T1"}, "M9")})
	w.with("a/9", "S1 M9") // the record that had the address alone names the first serial number now
	w.readInto("copy", "src_a", nil)
	w.readInto("copy", "src_b", nil)
	w.kgAre("copy", "the third object takes the records of the pair", "M9: a/1 a/9 b/1")
	if n, said := w.idwSerialsTold("copy", candidate); n != 1 {
		t.Errorf("the two serial numbers of the one object are told %d times: %v", n, said)
	}
	w.readInto("copy", "src_b", nil)
	if n, said := w.idwSerialsTold("copy", candidate); n != 1 {
		t.Errorf("read again, the two serial numbers are told %d times: %v", n, said)
	}
	w.with("b/1", "S1 M1") // the second serial number is corrected at its source
	w.readInto("copy", "src_b", nil)
	if n, said := w.idwSerialsTold("copy", candidate); n != 0 {
		t.Errorf("the object has one serial number now and two are still told %d times: %v", n, said)
	}
}

// Two decisions of same in a chain make one object of three serial numbers: it is told once, not once for each pair.
//
// [REQ-2057]
func TestIdentityAChainOfSameTellsTheSerialsOfItsOneObjectOnce(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1 M1")
	w.server("b/1", "S2 U2 M1")
	w.server("a/3", "S3 U2")
	w.are("three objects", "S1: a/1", "S2: b/1", "S3: a/3")
	one, two, three := w.id("a/1"), w.id("b/1"), w.id("a/3")
	first, second := w.s.splCandidate(t, one, two), w.s.splCandidate(t, two, three)
	d1, d2 := w.decision("same", two, one), w.decision("same", two, three) // both pairs name the second object, which stays
	w.rule(d1)
	w.rule(d2)
	w.settle("the three are one")
	w.newKG("copy")
	// the copy reads the second server by its serial number first, so that the one object keeps the id that both decisions name
	w.readInto("copy", "src_b", map[string]idwServer{"b/1": idwKeys(w.servers["b/1"], "S2")})
	for _, source := range []string{"src_b", "src_a", "src_b"} {
		w.readInto("copy", source, nil)
	}
	w.kgAre("copy", "the three are one in a KG that never had them apart", "S2: a/1 a/3 b/1")
	if n, said := w.idwSerialsTold("copy", first, second); n != 1 {
		t.Errorf("the serial numbers of the one object are told %d times: %v", n, said)
	}
}

// In a KG that had the objects apart the comparison of two of them before they are one says nothing of a strong key: the one object is told once for it, and not
// once it has one value again.
//
// [REQ-2057]
func TestIdentityAChainOfSameInAKGThatHadThemApartTellsTheSerialsOnceAndNoMoreWhenTheyAreOne(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1 M1")
	w.server("b/1", "S2 U2 M1")
	w.server("a/3", "S3 U2")
	one, two, three := w.id("a/1"), w.id("b/1"), w.id("a/3")
	first, second := w.s.splCandidate(t, one, two), w.s.splCandidate(t, two, three)
	w.rule(w.decision("same", two, one))
	w.rule(w.decision("same", three, two))
	w.settle("the three are one")
	told := func(what string, want int) {
		t.Helper()
		n, said := w.idwSerialsTold("main", first, second)
		for _, text := range said {
			n += strings.Count(text, `"location":"serial_number"`)
		}
		if n != want {
			t.Errorf("%s: the serial numbers of the one object are told %d times, want %d: %v", what, n, want, said)
		}
	}
	told("after the decisions", 1)
	w.server("b/1", "S1 U2 M1")
	told("two serial numbers are left", 1)
	w.server("a/3", "S1 U2")
	told("one serial number", 0)
}
