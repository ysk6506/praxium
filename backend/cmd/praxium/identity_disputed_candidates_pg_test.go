package main

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The objects whose records claim one key value that neither has are put out as a duplicate candidate (ADR-0266 decision 2.4), so that a person can say what they are.

// idwCandidates are the candidates the server lists, each as "state decision: evidence names" by its id.
func (w *idwWorld) idwCandidates() map[string]string {
	w.t.Helper()
	a := w.s.splCall(w.t, http.MethodGet, "/v1/kgs/main/duplicate-candidates?limit=50", "", "")
	if a.status != http.StatusOK {
		w.t.Fatalf("the candidates: %d %s", a.status, a.text)
	}
	out := map[string]string{}
	list, _ := irwAt(a.doc, "data").([]any)
	for _, x := range list {
		c, _ := x.(map[string]any)
		var names []string
		evidence, _ := c["evidence"].([]any)
		for _, e := range evidence {
			m, _ := e.(map[string]any)
			names = append(names, fmt.Sprint(m["name"]))
		}
		sort.Strings(names)
		decision, _ := c["decision"].(string)
		out[fmt.Sprint(c["candidate_id"])] = fmt.Sprintf("%v %s: %s", c["state"], decision, strings.Join(names, ","))
	}
	return out
}

// idwCandidateIs waits until the candidate given is in the state and has the decision given, and holds that no other candidate is one of a disputed key: the other
// servers of the world may be candidates by what they share.
func (w *idwWorld) idwCandidateIs(what, id, state string) {
	w.t.Helper()
	var got map[string]string
	defer func() {
		if w.t.Failed() {
			w.t.Logf("%s: the candidates: %v", what, got)
		}
	}()
	splWait(w.t, what, nil, func() bool {
		got = w.idwCandidates()
		for other, says := range got {
			if other != id && strings.Contains(says, "disputed_key") {
				return false
			}
		}
		return strings.HasPrefix(got[id], state+": ")
	})
}

// idwDisputed is a world in which two servers with their own serial numbers both give the address M1, and the candidate that is made of them.
func idwDisputed(t *testing.T) (w *idwWorld, one, other, candidate string) {
	t.Helper()
	w = idwUp(t, idwOptions{})
	w.server("a/1", "S1 M1")
	w.server("b/1", "S2 M1")
	w.are("two objects", "S1: a/1", "S2: b/1")
	one, other = w.id("a/1"), w.id("b/1")
	return w, one, other, w.s.splCandidate(t, one, other)
}

// The candidate says which key was disputed, is made once, is stale when the dispute is gone and is open again when it is back. A person who says different keeps it
// decided, and the two stay two.
//
// [REQ-2057]
func TestIdentityADisputedKeyMakesACandidateOfItsObjects(t *testing.T) {
	w, one, other, candidate := idwDisputed(t)
	got := w.idwCandidates()[candidate]
	names := strings.Split(strings.TrimPrefix(got, "open : "), ",")
	if len(names) != 2 || !slices.Contains(names, "disputed_key") {
		t.Errorf("the candidate: %q, wanted it open with the sign of a disputed key and the name of the key", got)
	}

	w.server("a/1", "S1 M1 U1") // the object changes and is scanned again
	w.idwCandidateIs("the object of one side changed", candidate, "open ")
	w.server("b/1", "S2 M2")
	w.idwCandidateIs("the dispute is gone", candidate, "stale ")
	w.server("b/1", "S2 M1")
	w.idwCandidateIs("the dispute is back", candidate, "open ")

	w.s.splDecide(t, candidate, "different", "")
	w.idwCandidateIs("a person said different", candidate, "decided different")
	w.runSays("src_b", "identity_conflict")
	w.idwCandidateIs("read again", candidate, "decided different")
	if got := w.s.splServers(t); w.s.splCount(t, "PhysicalServer") != 4 {
		t.Errorf("two things stay two (with the two of the world): %v", got)
	}
	w.s.splIs(t, "after different", one, "src_a")
	w.s.splIs(t, "after different", other, "src_b")
}

// idwDisputeTold says whether the records of the server sources are told of an identity conflict now.
func (w *idwWorld) idwDisputeTold() bool {
	w.t.Helper()
	told := false
	for _, source := range []string{"src_a", "src_b"} {
		a := w.s.splCall(w.t, http.MethodGet, "/v1/kgs/main/sources/"+source+"/record-problems", "", "")
		if a.status != http.StatusOK {
			w.t.Fatalf("the record problems of %s: %d %s", source, a.status, a.text)
		}
		told = told || strings.Contains(a.text, `"identity_conflict"`)
	}
	return told
}

// A person who says same settles the dispute: the two are one object, which takes the disputed value and the record that only gives it, nothing is told of a conflict and
// the two serial numbers are told as a value that differs. Reverting the merge brings the dispute back.
//
// [REQ-2057]
func TestIdentityASameDecisionOfADisputedPairSettlesIt(t *testing.T) {
	w, one, other, candidate := idwDisputed(t)
	w.with("b/2", "M1")
	w.run("src_b")
	if !w.idwDisputeTold() {
		t.Fatal("the records of a disputed key are not told")
	}
	w.s.splDecide(t, candidate, "same", one)
	w.s.splApplied(t, "merge", 1)
	w.s.splIsMerged(t, "same", other, one)
	w.idwCandidateIs("a person said same", candidate, "decided same")
	if got := w.s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+candidate, "", ""); !strings.Contains(got.text, "merge_value_differs") {
		t.Errorf("the two serial numbers of the one object are not told: %s", got.text)
	}
	if w.idwDisputeTold() {
		t.Error("a conflict is told of records that a person said are one thing")
	}
	w.run("src_b")
	if w.idwDisputeTold() {
		t.Error("a conflict is told after the sources are read again")
	}
	w.idwCandidateIs("read again", candidate, "decided same")

	// a KG that never had them as two objects: the decision makes the records one object from its first run, and the two serial numbers are still told
	if a := w.s.splCall(t, http.MethodPost, "/v1/kgs", splKeyOf("kg"), `{"name":"copy","role":"test"}`); a.status != http.StatusCreated {
		t.Fatalf("make the KG: %d %s", a.status, a.text)
	}
	w.read1("copy", "src_b")
	w.read1("copy", "src_a")
	w.read1("copy", "src_b")
	got := w.s.splCall(t, http.MethodGet, "/v1/kgs/copy/duplicate-candidates/"+candidate, "", "")
	if !strings.Contains(got.text, `"location":"manufacturer+serial_number"`) {
		t.Errorf("the two serial numbers of the one object of the new KG are not told: %s", got.text)
	}

	w.s.splRevert(t, other)
	w.s.splApplied(t, "split", 1)
	w.idwCandidateIs("the merge is reverted", candidate, "decided different")
	if !w.idwDisputeTold() {
		t.Error("the dispute is not told again after the merge is reverted")
	}
	w.s.splIs(t, "reverted", one, "src_a")
	w.s.splIs(t, "reverted", other, "src_b")
}

// A row of same that is written and then withdrawn: what the server computes is what the reference model computes, and when the row is gone the two are disputed again and
// the candidate is open.
//
// [REQ-2057]
func TestIdentityAWithdrawnSameOfADisputedPairIsDisputedAgain(t *testing.T) {
	w, _, _, candidate := idwDisputed(t)
	w.with("b/2", "M1")
	w.run("src_b")
	w.decide("same", w.nat("S1"), w.nat("S2"))
	w.settle("the two are one")
	w.are("the one object has the record that gives the address alone", "S1: a/1 b/1 b/2")
	if w.idwDisputeTold() {
		t.Error("a conflict is told of records that a person said are one thing")
	}
	w.withdraw(w.nat("S1"), w.nat("S2"))
	w.settle("the row is withdrawn")
	w.are("two objects", "S1: a/1", "S2: b/1")
	w.idwCandidateIs("the row is withdrawn", candidate, "open ")
	if !w.idwDisputeTold() {
		t.Error("the dispute is not told again")
	}
}
