package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// What a decision keeps doing now that it is computed from the records and the decisions (ADR-0266): which object stays when the row names none, what becomes of a pair
// whose row is taken away, what becomes of the children of three merged parents, and that a decision is not left behind by collection that goes on. The data is made up.

// A row that says same and names no survivor keeps the object that was made first, and the server writes one audit line of the applied decision that does not hold the
// words of the reason.
//
// [REQ-1704]
func TestKeptASameThatNamesNoSurvivorKeepsTheObjectThatWasMadeFirst(t *testing.T) {
	s := splUp(t, false)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h1.example.test"))
	s.splRun(t, "src_b")
	s.splRun(t, "src_a")
	ids := s.splServers(t)
	later, first := ids["a-1"], ids["b-1"]
	s.splDecide(t, s.splCandidate(t, later, first), "same", "")
	s.splApplied(t, "merge", 1)
	s.splIsMerged(t, "merged", later, first)
	splWait(t, "the audit line of the applied decision", nil, func() bool { return strings.Contains(s.errs(), "duplicate_decision_applied") })
	for _, line := range strings.Split(s.errs(), "\n") {
		if strings.Contains(line, "duplicate_decision_applied") && (!strings.Contains(line, "reason_length") || strings.Contains(line, "read twice")) {
			t.Errorf("the audit line of the decision: %s", line)
		}
	}
}

// A pair a row decides is a decided candidate, and it is open again when the row is taken away: what the list of candidates says follows the definitions and nothing
// else.
//
// [REQ-1705]
func TestKeptAPairThatNoRowDecidesNowIsAnOpenCandidateAgain(t *testing.T) {
	s := splUp(t, false)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h1.example.test"))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	candidate := s.splCandidate(t, ids["a-1"], ids["b-1"])
	s.splDecide(t, candidate, "different", "")
	stateIs := func(want string) {
		t.Helper()
		var last string
		splWait(t, "the candidate is "+want, nil, func() bool {
			a := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+candidate, "", "")
			last = fmt.Sprint(irwAt(a.doc, "data", "state"))
			return last == want
		})
	}
	stateIs("decided")
	person := &idwWorld{t: t, s: s}
	got := person.idwSend(http.MethodGet, idwItem+"/PhysicalServer", "", "")
	idwTaken(t, person.idwSend(http.MethodPut, idwItem+"/PhysicalServer", got.header.Get("ETag"), `{"type":"PhysicalServer","rows":[]}`))
	stateIs("open")
	if now := s.splServers(t); now["a-1"] != ids["a-1"] || now["b-1"] != ids["b-1"] {
		t.Errorf("a row of different and its removal changed the objects: %v", now)
	}
}

// Three servers under two decisions have one processor when each of them has one in the same socket, and taking the decisions back one by one gives each server its
// processor back.
//
// [REQ-1989] [REQ-2048]
func TestKeptTheProcessorsOfThreeMergedServersAreOneAndComeBackOneByOne(t *testing.T) {
	w := idwPair(t)
	w.server("a/2", "S2")
	w.cpu("c/1", "S1", "0")
	w.cpu("c/2", "U1", "0")
	w.cpu("c/3", "S2", "0")
	w.cpusAre("a processor on each", "S1#0: c/1", "U1#0: c/2", "S2#0: c/3")
	s, u, other := w.nat("S1"), w.nat("U1"), w.nat("S2")
	d1, d2 := w.decision("same", s, u), w.decision("same", s, other)
	w.rule(d1)
	w.rule(d2)
	w.cpusAre("three servers, one processor", "S1#0: c/1 c/2 c/3")
	w.turn(s, other, "different")
	w.cpusAre("one server taken back", "S1#0: c/1 c/2", "S2#0: c/3")
	w.turn(s, u, "different")
	w.cpusAre("all taken back", "S1#0: c/1", "U1#0: c/2", "S2#0: c/3")
}

// Collection that goes on does not leave a decision behind: with a run in the line that was opened before the decision and another asked for after it, the decision is
// computed, and no later run undoes it.
//
// [REQ-2027]
func TestKeptADecisionIsComputedWhileCollectionGoesOn(t *testing.T) {
	w := idwPair(t)
	waiting, release := w.idwHold()
	w.with("b/1", "U1 M1")
	w.publish()
	start := func(source string) string {
		return irwRunID(t, w.s.splCall(t, http.MethodPost, "/v1/sync-runs", splKeyOf("run"), `{"kg":"main","source_id":"`+source+`"}`))
	}
	before := start("src_b")
	waiting()
	d := w.decision("same", w.nat("S1"), w.nat("U1"))
	idwTaken(t, w.write("PhysicalServer", []idmDecision{d}))
	w.note("decide same S1 U1, then ask for a run of src_a, while the run of src_b waits to apply")
	after := start("src_a")
	release()
	for _, run := range []string{before, after} {
		if done := w.s.splAwait(t, run); irwAt(done.doc, "data", "stage") != "succeeded" {
			t.Fatalf("a run: %s", done.text)
		}
	}
	w.reads += 2
	w.told("src_b")
	w.told("src_a")
	w.model.dec = []idmDecision{d}
	w.computeModel()
	w.are("the decision and both runs", "S1: a/1 b/1")
	w.run("src_b")
	w.run("src_a")
	w.are("read again", "S1: a/1 b/1")
	w.eventsStay("read again")
}
