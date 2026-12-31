package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The cases the independent verification of ADR-0265 found, each as a test of its own. The data is made up.

// cvgStarted is the world of the comparison test with every source read once.
func cvgStarted(t *testing.T) (*splServer, *cvgData) {
	t.Helper()
	s := cvgUp(t)
	data := cvgStart()
	s.cvgPublish(data)
	for _, source := range []string{"src_a", "src_b", "src_c"} {
		s.cvgRun(t, "main", source)
	}
	return s, &data
}

// cvgStanding is how many merges of a KG stand.
func (s *splServer) cvgStanding(t *testing.T, kg string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM dup_merge m JOIN kg_catalog k ON k.kg_id = m.kg_id WHERE k.name = $1 AND m.state = 'merged'`, kg).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// cvgApply is the state the apply of the pair of two objects has in a KG, "" when none is kept.
func (s *splServer) cvgApply(t *testing.T, kg, a, b string) string {
	t.Helper()
	var state string
	if err := s.db.QueryRow(`SELECT COALESCE(max(d.state), '') FROM dup_apply d JOIN kg_catalog k ON k.kg_id = d.kg_id
		WHERE k.name = $1 AND ((d.obj_a = $2 AND d.obj_b = $3) OR (d.obj_a = $3 AND d.obj_b = $2))`, kg, a, b).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

// A record of the absorbed object that changed its key while the two were one does not stop the split.
//
// [REQ-2022]
func TestCvgASplitAfterAKeyChanged(t *testing.T) {
	s, data := cvgStarted(t)
	defer s.cvgState(t)
	ids := s.splServers(t)
	idA, idB := ids["a-1"], ids["b-1"]
	s.splDecide(t, s.splCandidate(t, idA, idB), "same", idA)
	s.splApplied(t, "merge", 1)
	data.b[0].key = "uuid-1x"
	s.cvgPublish(*data)
	// no record gives the old uuid any more, so the processor that names its parent by it has none (ADR-0266 decision 1)
	s.splRunClean(t, "src_b", "source_conflict", "context_parent_missing")
	s.splRevert(t, idB)
	splWait(t, "the split is applied", nil, func() bool { return s.cvgStanding(t, "main") == 0 && s.mrbRebound(t, idB) })
	ids = s.splServers(t)
	for name, want := range map[string]string{"a-1": "redfish_system_id=rf-a1", "b-1": "redfish_system_id=rf-b1"} {
		if got := s.splGet(t, ids[name]).idents; len(got) != 1 || got[0] != want {
			t.Errorf("after the split the identifiers of %s are %v, wanted %s", name, got, want)
		}
	}
	if n := s.splCount(t, "PhysicalServer"); n != 5 {
		t.Errorf("%d servers, wanted 5", n)
	}
}

// A KG collected for the first time under a decision of same takes it by a merge, which a decision of different takes back.
//
// [REQ-2023]
func TestCvgADecisionMadeBeforeTheFirstReadCanBeTakenBack(t *testing.T) {
	s, _ := cvgStarted(t)
	defer s.cvgState(t)
	ids := s.splServers(t)
	idA, idB := ids["a-1"], ids["b-1"]
	s.splDecide(t, s.splCandidate(t, idA, idB), "same", idA)
	s.splApplied(t, "merge", 1)
	if a := s.splCall(t, http.MethodPost, "/v1/kgs", splKeyOf("kg"), `{"name":"later","role":"test"}`); a.status != http.StatusCreated {
		t.Fatalf("make the KG: %d %s", a.status, a.text)
	}
	for _, source := range []string{"src_a", "src_b", "src_c"} {
		s.cvgRun(t, "later", source)
	}
	splWait(t, "the new KG has the merge", nil, func() bool { return s.cvgApply(t, "later", idA, idB) == "applied" })
	if n := s.cvgStanding(t, "later"); n != 1 {
		t.Errorf("the new KG has %d merges, wanted the one of the decision", n)
	}
	s.splRevert(t, idB)
	rd := cvgOpen(t, s.dsn)
	var diff []string
	for i := 0; i < 300; i++ {
		time.Sleep(200 * time.Millisecond)
		if s.cvgStanding(t, "later") != 0 || s.cvgStanding(t, "main") != 0 {
			continue
		}
		if diff = cvgDiff(s.cvgDump(t, rd, "later"), s.cvgDump(t, rd, "main")); len(diff) == 0 {
			return
		}
	}
	t.Errorf("the KG collected under the decision is not the other one, split (%d and %d merges stand):\n  %s", s.cvgStanding(t, "later"), s.cvgStanding(t, "main"), strings.Join(diff, "\n  "))
}

// A decision that changed is not told as applied before the KG follows it.
//
// [REQ-2024]
func TestCvgAChangedDecisionIsNotToldAsAppliedBeforeItIs(t *testing.T) {
	s, _ := cvgStarted(t)
	ids := s.splServers(t)
	idA, idB := ids["a-1"], ids["b-1"]
	candidate := s.splCandidate(t, idA, idB)
	s.splDecide(t, candidate, "same", idA)
	s.splApplied(t, "merge", 1)
	s.splRevert(t, idB)
	for i := 0; i < 3000; i++ {
		time.Sleep(10 * time.Millisecond)
		a := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+candidate, "", "")
		decision, state := irwAt(a.doc, "data", "decision"), irwAt(a.doc, "data", "apply_state")
		standing := s.cvgStanding(t, "main")
		if decision == "different" && state == "applied" && standing != 0 {
			// the merge count is read after the answer: a split in between makes it none, not one
			t.Fatalf("the decision is told as applied while %d merge stands", standing)
		}
		if decision == "different" && standing == 0 && state == "applied" {
			s.cvgStaysApplied(t, candidate)
			return
		}
	}
	t.Fatal("the split was never applied")
}

// cvgStaysApplied reads the decision of different for a while, over passes of the job that applies decisions: what it says stays.
func (s *splServer) cvgStaysApplied(t *testing.T, candidate string) {
	t.Helper()
	s.cvgRun(t, "main", "src_b")
	for range 300 {
		a := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+candidate, "", "")
		if state := irwAt(a.doc, "data", "apply_state"); state != "applied" {
			t.Fatalf("the decision of different was told as applied and is now told as %v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// cvgState tells what the KGs keep of the decisions, for the report of a test that did not get there.
func (s *splServer) cvgState(t *testing.T) {
	t.Helper()
	if !t.Failed() {
		return
	}
	rows, err := s.db.Query(`SELECT 'merge ' || k.name || ' ' || m.survivor || '<' || m.absorbed || ' ' || m.state || ' recomputed=' || COALESCE(m.recomputed, false) || ' cause=' || COALESCE(m.cause, '') FROM dup_merge m JOIN kg_catalog k USING (kg_id)
		UNION ALL SELECT 'apply ' || k.name || ' ' || d.obj_a || ' ' || d.obj_b || ' ' || d.state || ' ' || d.problems::text FROM dup_apply d JOIN kg_catalog k USING (kg_id) ORDER BY 1`)
	if err != nil {
		t.Log(err)
		return
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Log(err)
			return
		}
		t.Log(line)
	}
}

// cvgSameSocket puts the processor of the first source and the one of the second source in one socket: under one server they are one by their key.
func (s *splServer) cvgSameSocket() {
	s.c.set("/cpus", `{"cpu_id":"c-1","mfr":"Acme","serial":"SN-1","socket":"2","vendor":"Acme"}`, `{"cpu_id":"c-2","mfr":"Acme","serial":"SN-1","socket":"1","vendor":"Acme"}`)
}

// Two children that have one key under a merged parent are one by the definition of the key: a decision that they are two is refused, with what to do.
//
// [REQ-2025]
func TestCvgChildrenOfAMergedParentAreNotTakenApart(t *testing.T) {
	s, data := cvgStarted(t)
	s.cvgPublish(*data)
	s.cvgSameSocket()
	s.cvgRun(t, "main", "src_c")
	ids := s.splServers(t)
	idA, idB := ids["a-1"], ids["b-1"]
	before := s.splCount(t, "Cpu")
	s.splDecide(t, s.splCandidate(t, idA, idB), "same", idA)
	s.splApplied(t, "merge", 1)
	var child string
	splWait(t, "the two processors are one", nil, func() bool {
		return s.db.QueryRow(`SELECT absorbed FROM dup_merge WHERE state = 'merged' AND cause <> '' AND recomputed`).Scan(&child) == nil
	})
	a := s.splRevertWith(t, child, "")
	if a.status != http.StatusConflict || !strings.Contains(a.text, "parent_merged_first") || !strings.Contains(a.text, `"fix"`) {
		t.Errorf("the revert of the merge of the children: %d %s", a.status, a.text)
	}
	if n := s.splCount(t, "Cpu"); n != before-1 {
		t.Errorf("%d processors, wanted %d", n, before-1)
	}
}

// Every problem the apply of a decision tells has a sentence of what to do.
//
// [REQ-2026]
func TestCvgABlockedDecisionSaysWhatToDo(t *testing.T) {
	s, data := cvgStarted(t)
	// b-1 and b-3 stand in two racks: the KG cannot hold them as one
	data.b[2].rack = "T2"
	s.cvgPublish(*data)
	s.cvgRun(t, "main", "src_b")
	ids := s.splServers(t)
	s.splDecide(t, s.splCandidate(t, ids["a-1"], ids["b-1"]), "same", ids["a-1"])
	s.splApplied(t, "merge", 1)
	candidate := s.splCandidate(t, ids["a-1"], ids["b-3"])
	s.splDecide(t, candidate, "same", ids["a-1"])
	var answer string
	splWait(t, "the decision is blocked", nil, func() bool {
		a := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+candidate, "", "")
		answer = fmt.Sprint(irwAt(a.doc, "data", "problems"))
		return irwAt(a.doc, "data", "apply_state") == "blocked"
	})
	if !strings.Contains(answer, "graph_cardinality") || !strings.Contains(answer, "fix:") {
		t.Errorf("the problems of the blocked decision: %s", answer)
	}
}

// The rows that wait are the ones that wait now, not the ones an earlier run said.
//
// [REQ-2020]
func TestCvgTheWaitingRowsAreTheOnesThatWaitNow(t *testing.T) {
	s := cvgUp(t)
	s.cvgPublish(cvgStart())
	s.cvgRun(t, "main", "src_c")
	s.cvgRun(t, "main", "src_a")
	var got string
	splWait(t, "the health tells what waits", nil, func() bool {
		a := s.splCall(t, http.MethodGet, "/v1/kgs/main/health", "", "")
		got = fmt.Sprint(irwAt(a.doc, "meta", "summary", "waiting"))
		return strings.Contains(got, "source_id:src_b")
	})
	if want := "[map[reason:not_yet_ingested rows:1 source_id:src_b]]"; got != want {
		t.Errorf("waiting %s, wanted %s", got, want)
	}
}
