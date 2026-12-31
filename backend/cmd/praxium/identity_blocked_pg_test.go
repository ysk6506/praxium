package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// An object no record stands under, of a feed that does not retire its objects, is left as it is: a decision that would close it is blocked and says what to do, and
// a record of it read again lets the decision be computed.
//
// [REQ-2053]
func TestIdentityADecisionThatWouldCloseAFrozenObjectIsBlocked(t *testing.T) {
	s := splUp(t, false)
	s.a.set("/servers", `{"asset_id":"a-1","serial_number":"SN-1","manufacturer":"Acme","ip":"192.0.2.10"}`)
	s.b.set("/servers", `{"asset_id":"b-1","uuid":"uuid-1","ip":"192.0.2.10","host":"h1.example.test"}`, `{"asset_id":"b-2","uuid":"uuid-2","ip":"192.0.2.20","host":"h2.example.test"}`)
	s.cvgRun(t, "main", "src_a")
	s.cvgRun(t, "main", "src_b")
	ids := s.splServers(t)
	candidate := s.splCandidate(t, ids["a-1"], ids["b-1"])
	// b-1 is not listed any more: its record is closed and the object stays
	s.b.set("/servers", `{"asset_id":"b-2","uuid":"uuid-2","ip":"192.0.2.20","host":"h2.example.test"}`)
	s.cvgRun(t, "main", "src_b")
	s.idtTimeIsUp(t)
	s.cvgRun(t, "main", "src_b")
	if got := s.splServers(t); got["b-1"] != ids["b-1"] {
		t.Fatalf("the object no record stands under is not left as it is: %v", got)
	}
	s.splDecide(t, candidate, "same", ids["a-1"])
	var answer string
	splWait(t, "the decision is blocked", nil, func() bool {
		a := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+candidate, "", "")
		answer = fmt.Sprint(irwAt(a.doc, "data", "problems"))
		return irwAt(a.doc, "data", "apply_state") == "blocked"
	})
	for _, want := range []string{"object_frozen", "no_place", "fix:"} {
		if !strings.Contains(answer, want) {
			t.Errorf("the problems of the blocked decision say no %s: %s", want, answer)
		}
	}
	if got := s.splServers(t); got["a-1"] != ids["a-1"] || got["b-1"] != ids["b-1"] {
		t.Errorf("the objects of the blocked decision changed: %v", got)
	}
	s.b.set("/servers", `{"asset_id":"b-1","uuid":"uuid-1","ip":"192.0.2.10","host":"h1.example.test"}`, `{"asset_id":"b-2","uuid":"uuid-2","ip":"192.0.2.20","host":"h2.example.test"}`)
	s.cvgRun(t, "main", "src_b")
	a := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+candidate, "", "")
	if irwAt(a.doc, "data", "apply_state") != "applied" || !strings.Contains(fmt.Sprint(irwAt(a.doc, "data", "problems")), "merge_value_differs") {
		t.Errorf("the decision after the record came back: %s", a.text)
	}
}

// idtTimeIsUp makes every wait for an absent record nearly over, so the next complete read that does not show the record closes it.
func (s *splServer) idtTimeIsUp(t *testing.T) {
	t.Helper()
	var table string
	if err := s.db.QueryRow(`SELECT format('%I.%I', table_schema, table_name) FROM information_schema.tables WHERE table_name = 'record_wait'`).Scan(&table); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE ` + table + ` SET runs = runs + 10, first_at = first_at - interval '10 days'`); err != nil {
		t.Fatal(err)
	}
}
