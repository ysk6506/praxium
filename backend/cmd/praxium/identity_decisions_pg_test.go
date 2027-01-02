package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// What a decision points at and which decisions are refused (ADR-0266 decisions 4 and 5).

// A source is replaced: the records that had the keys are gone and others have them under other natural keys. The decision holds by the keys.
//
// [REQ-2050]
func TestDecisionHoldsWhenTheSourceIsReplaced(t *testing.T) {
	w := idwPair(t)
	w.decide("same", w.nat("S1"), w.nat("U1"))
	w.are("decided", "S1: a/1 b/1")
	w.server("a/7", "S1")
	w.remove("a/1")
	w.server("b/7", "U1")
	w.remove("b/1")
	w.are("both sources replaced", "S1: a/7 b/7")
}

// A decision about two processors holds by their records when the key of one of them changes.
//
// [REQ-2050]
func TestDecisionOfAChildTypeHoldsByItsRecords(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1")
	w.cpu("c/1", "S1", "0")
	w.cpu("c/2", "S1", "1")
	w.cpusAre("two processors", "S1#0: c/1", "S1#1: c/2")
	d := w.children.decisionOf(w.cpuNat("S1#0"), w.cpuNat("S1#1"), "same", w.cpuNat("S1#0"))
	w.ruleIn("Cpu", w.children, d)
	w.cpusAre("decided to be one", "S1#0: c/1 c/2")
	w.cpu("c/2", "S1", "2")
	w.cpusAre("the socket of one changed", "S1#0: c/1 c/2")
}

// idwThree is three servers, each its own object, and the rows of the pairs written while they are apart.
func idwThree(t *testing.T) (*idwWorld, func(verdict, survivor, other string) idmDecision) {
	t.Helper()
	w := idwPair(t)
	w.server("b/2", "M1")
	rows := map[[2]string]idmDecision{}
	for _, p := range [][2]string{{"S1", "U1"}, {"U1", "M1"}, {"S1", "M1"}} {
		d := w.decision("same", w.nat(p[0]), w.nat(p[1]))
		rows[d.pair] = d
	}
	return w, func(verdict, survivor, other string) idmDecision {
		a, b := w.nat(survivor), w.nat(other)
		d := rows[[2]string{min(a, b), max(a, b)}]
		d.verdict, d.survivor = verdict, ""
		if verdict == "same" {
			d.survivor = a
		}
		return d
	}
}

// Three decisions that cannot all hold are refused at the third, whichever it is (E3).
//
// [REQ-2049]
func TestDecisionContradictionIsRefused(t *testing.T) {
	w, row := idwThree(t)
	w.rule(row("same", "S1", "U1"))
	w.rule(row("same", "M1", "S1"))
	w.rule(row("different", "U1", "M1"))
	w.are("the two that were taken", "M1: a/1 b/1 b/2")
	w.turn(w.nat("M1"), w.nat("S1"), "different")
	w.rule(row("different", "U1", "M1"))
	w.rule(row("same", "M1", "S1"))
	w.are("the two that were taken", "S1: a/1 b/1", "M1: b/2")
}

// [REQ-2049]
func TestDecisionMergedTwiceIsRefused(t *testing.T) {
	w, row := idwThree(t)
	w.rule(row("same", "S1", "U1"))
	w.rule(row("same", "M1", "U1"))
	w.are("the one that was taken", "S1: a/1 b/1", "M1: b/2")
}

// [REQ-2049]
func TestDecisionAlreadySameIsRefused(t *testing.T) {
	w, row := idwThree(t)
	w.rule(row("same", "S1", "U1"))
	w.rule(row("same", "M1", "S1"))
	w.rule(row("same", "M1", "U1"))
	w.are("the two that were taken", "M1: a/1 b/1 b/2")
}

// idwBranch opens a branch that makes the decisions about the servers the rows, and gives the id of its proposal and the hash of what is in it.
func (w *idwWorld) idwBranch(name string, rows []idmDecision) (proposal, hash string) {
	t := w.t
	t.Helper()
	open := w.idwSend(http.MethodPost, "/v1/branches", "", `{"name":"`+name+`"}`)
	branch, _ := irwAt(open.doc, "data", "branch", "branch_id").(string)
	if open.status != http.StatusCreated || branch == "" {
		t.Fatalf("open a branch: %d %s", open.status, open.text)
	}
	body, err := json.Marshal(map[string]any{"expect_version": 1, "changes": []map[string]any{{"item_id": "ix.PhysicalServer", "kind": "identity_exceptions",
		"name": "PhysicalServer", "schema_version": 1, "body": json.RawMessage(idwDocument(t, "PhysicalServer", rows))}}})
	if err != nil {
		t.Fatal(err)
	}
	edit := w.idwSend(http.MethodPost, "/v1/branches/"+branch+"/items:batch", "", string(body))
	proposal, _ = irwAt(edit.doc, "data", "proposal", "proposal_id").(string)
	hash, _ = irwAt(edit.doc, "data", "proposal", "content_hash").(string)
	if edit.status != http.StatusOK || proposal == "" {
		t.Fatalf("edit the branch: %d %s", edit.status, edit.text)
	}
	return proposal, hash
}

// idwMerge gets a proposal reviewed, approved and merged, and gives the first answer that refuses it, or the one of the merge.
func (w *idwWorld) idwMerge(proposal, hash string) irwAnswer {
	w.t.Helper()
	a := w.idwSend(http.MethodPost, "/v1/proposals/"+proposal+":request-review", "", `{}`)
	if a.status == http.StatusOK {
		a = w.idwSend(http.MethodPost, "/v1/proposals/"+proposal+":approve", "", `{"content_hash":"`+hash+`"}`)
	}
	if a.status == http.StatusOK {
		a = w.idwSend(http.MethodPost, "/v1/proposals/"+proposal+":merge", "", `{}`)
	}
	return a
}

// Two proposals, each right on its own, that contradict each other together: the second is not taken.
//
// [REQ-2049]
func TestTwoProposalsThatContradictTogether(t *testing.T) {
	w, row := idwThree(t)
	first := row("same", "S1", "U1")
	w.rule(first)
	base := slices.Clone(w.model.dec)
	p1, h1 := w.idwBranch("one", append(slices.Clone(base), row("same", "S1", "M1")))
	p2, h2 := w.idwBranch("two", append(slices.Clone(base), row("different", "U1", "M1")))
	idwTaken(t, w.idwMerge(p1, h1))
	got := w.idwMerge(p2, h2)
	if got.status != http.StatusUnprocessableEntity && got.status != http.StatusConflict {
		t.Errorf("the second proposal was not refused: %d %s", got.status, got.text)
	}
	held := w.idwSend(http.MethodGet, idwItem+"/PhysicalServer", "", "")
	if strings.Contains(held.text, `"different"`) {
		t.Errorf("the decisions held contradict each other: %s", held.text)
	}
	w.model.dec = append(base, row("same", "S1", "M1"))
	w.computeModel()
	w.are("the first proposal", "S1: a/1 b/1 b/2")
}
