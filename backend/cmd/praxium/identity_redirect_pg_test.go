package main

import (
	"net/http"
	"testing"
)

// The event that tells an old id (cause redirect) is not one a person reverts, and computing again adds none (ADR-0266 decision 10).
//
// [REQ-2064]
func TestIdentityTheEventOfAnOldIDIsNotReverted(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.server("a/1", "S1 M1")
	w.server("a/2", "S2 M1")
	s1, s2 := w.nat("S1"), w.nat("S2")
	w.server("a/1", "M1")
	w.server("b/1", "U1")
	u := w.nat("U1")
	w.decide("same", u, s2)
	w.are("decided", "U1: a/1 a/2 b/1")
	w.withdraw(u, s2)
	w.are("withdrawn", "S1: a/1 a/2", "U1: b/1")
	list := w.s.splCall(t, http.MethodGet, "/v1/kgs/main/identity-events?limit=100", "", "")
	items, _ := irwAt(list.doc, "data").([]any)
	// two old ids are told: s1 as s2 when the one record of it gave S1 no more and went to a/2's object, and s2 as s1 after the decision was withdrawn
	id, first := "", 0
	for _, x := range items {
		if irwAt(x, "cause") != "redirect" {
			// the merge that had taken the old id is not one to revert any more
			if irwAt(x, "kind") == "merge" && irwAt(x, "retired", "object_id") == s2 && irwAt(x, "revertible") != false {
				t.Errorf("the merge that had taken the old id is %v", x)
			}
			continue
		}
		if irwAt(x, "revertible") == false && irwAt(x, "kind") == "merge" && irwAt(x, "retired", "object_id") == s1 && irwAt(x, "into", "object_id") == s2 {
			first++
			continue
		}
		if id != "" || irwAt(x, "revertible") != false || irwAt(x, "retired", "object_id") != s2 || irwAt(x, "into", "object_id") != s1 {
			t.Errorf("the event of the old id is %v", x)
		}
		id, _ = irwAt(x, "event_id").(string)
	}
	if first != 1 {
		t.Errorf("s1 is told as s2 %d times: %s", first, list.text)
	}
	if id == "" {
		t.Fatalf("no event of the old id: %d %s", list.status, list.text)
	}
	a := w.idwSend(http.MethodPost, "/v1/kgs/main/identity-events/"+id+":revert", "", `{"reason":"it is another one"}`)
	if a.status != http.StatusConflict {
		t.Errorf("the revert of the event of an old id answers %d %s", a.status, a.text)
	}
	events := len(w.kgEvents("main"))
	w.again()
	if got := len(w.kgEvents("main")); got != events {
		t.Errorf("computing again added %d events", got-events)
	}
}
