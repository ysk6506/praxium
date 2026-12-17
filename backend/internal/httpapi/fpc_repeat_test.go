package httpapi_test

import (
	"testing"
)

// A change that is sent again opens no second proposal (ADR-0252). Every name these tests add starts with rep.

// repOpen counts the proposals that wait in review or approval.
func repOpen(t *testing.T, e *dfcEnv) int {
	t.Helper()
	st, out := e.call("ap1", "GET", "/v1/proposals?limit=100", "", "")
	rows, _ := out["data"].([]any)
	if st != 200 {
		t.Fatalf("the list of proposals: %d %v", st, out)
	}
	n := 0
	for _, r := range rows {
		if s := dfcStr(r.(map[string]any), "state"); s == "in_review" || s == "approved" {
			n++
		}
	}
	return n
}

// [REQ-1856]
// The branch routes (what "ingest import" sends through a server): a request for review of a draft whose changes the same author has in review already closes the draft and answers
// with that proposal, marked already_proposed; another author, other changes, or a proposal that is closed since make a proposal of their own.
func TestRepAPushSentAgainThroughTheBranchRoutesIsTheProposalThatIsThere(t *testing.T) {
	e := fpcEnv(t)
	_, first, _, _ := e.open("ed1", "cli/ingest-import", dfcPut("note", "one"))
	e.review("ed1", first)

	_, second, _, _ := e.open("ed1", "cli/ingest-import", dfcPut("note", "one"))
	st, out := e.call("ed1", "POST", "/v1/proposals/"+second+":request-review", dfcAction+"request-review", `{}`)
	d := dfcData(out)
	if st != 200 || dfcStr(d, "proposal_id") != first || d["already_proposed"] != true || dfcStr(d, "state") != "in_review" || fpcRisk(d) == nil {
		t.Fatalf("the same changes again: %d %v", st, out)
	}
	if st, out = e.call("ed1", "GET", "/v1/proposals/"+second, "", ""); dfcStr(dfcData(out), "state") != "closed" || dfcStr(dfcData(out), "close_reason") != "abandoned" {
		t.Fatalf("the draft that was sent again is left open: %d %v", st, out)
	}
	if n := repOpen(t, e); n != 1 {
		t.Fatalf("%d proposals are open, want the one", n)
	}

	_, other, _, _ := e.open("ed1", "cli/ingest-import", dfcPut("note", "two"))
	if st, out = e.call("ed1", "POST", "/v1/proposals/"+other+":request-review", dfcAction+"request-review", `{}`); dfcStr(dfcData(out), "proposal_id") != other || dfcData(out)["already_proposed"] != nil {
		t.Fatalf("other changes are a proposal of their own: %d %v", st, out)
	}
	_, theirs, _, _ := e.open("both", "cli/ingest-import", dfcPut("note", "one"))
	if st, out = e.call("both", "POST", "/v1/proposals/"+theirs+":request-review", dfcAction+"request-review", `{}`); dfcStr(dfcData(out), "proposal_id") != theirs || dfcData(out)["already_proposed"] != nil {
		t.Fatalf("the same changes of another author are a proposal of their own: %d %v", st, out)
	}
	if st, out = e.call("ed1", "POST", "/v1/proposals/"+first+":close", dfcAction+"close", `{"close_reason":"abandoned"}`); st != 200 {
		t.Fatalf("close: %d %v", st, out)
	}
	_, again, _, _ := e.open("ed1", "cli/ingest-import", dfcPut("note", "one"))
	if st, out = e.call("ed1", "POST", "/v1/proposals/"+again+":request-review", dfcAction+"request-review", `{}`); dfcStr(dfcData(out), "proposal_id") != again || dfcData(out)["already_proposed"] != nil {
		t.Fatalf("the same changes after the first was closed are a new proposal: %d %v", st, out)
	}
}

// [REQ-1856]
// A save of a saved query (the single call of every kind of change, and of the type overlays "model apply" sends) sent again by the same author is answered with the
// proposal that is open, marked already_proposed, with the grade and what it needs; no second proposal is opened.
func TestRepASingleCallSentAgainIsTheProposalThatIsThere(t *testing.T) {
	e, _ := qcNew(t, false)
	st, out := e.call("both", "POST", qcSaved, qcSaved, qrDef)
	first := dfcData(out)
	if st != 202 || dfcStr(first, "proposal_id") == "" || first["already_proposed"] != nil {
		t.Fatalf("the first save: %d %v", st, out)
	}
	st, out = e.call("both", "POST", qcSaved, qcSaved, qrDef)
	again := dfcData(out)
	if st != 202 || dfcStr(again, "proposal_id") != dfcStr(first, "proposal_id") || again["already_proposed"] != true || again["state"] != "in_review" || again["risk_grade"] != "R1" {
		t.Fatalf("the same save again: %d %v", st, out)
	}
	if n := repOpen(t, e); n != 1 {
		t.Fatalf("%d proposals are open, want the one", n)
	}
	if _, out = e.call("ed1", "POST", qcSaved, qcSaved, qrDef); dfcStr(dfcData(out), "proposal_id") == dfcStr(first, "proposal_id") || dfcData(out)["already_proposed"] != nil {
		t.Fatalf("another author makes a proposal of their own: %v", out)
	}
	if n := repOpen(t, e); n != 2 {
		t.Fatalf("%d proposals are open, want two", n)
	}
}
