package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The cases 11, 12 and 16 of the thought experiment of ADR-0266 and the old ids. Cases 13 (a KG made while the server changes its definition set) and 14 (a large first
// run with no parent source) keep the tests they have: hld_making_pg_test.go and internal/pgingest/rpc_wait_test.go.

// Case 11 (s2, s11): two decisions about one object are there before a KG reads anything. One object comes of it, reading again changes nothing, and taking the inner
// decision back splits off only its object. The source that holds the survivor is read first: a KG makes an id only of a key it has read (ADR-0266 decision 4).
//
// [REQ-2040] [REQ-2045]
func TestIdentityChainUnderDecisionsSettlesInOneTurn(t *testing.T) {
	w := idwChain(t)
	s, u := w.nat("S1"), w.nat("U1")
	w.eventsStay("the chain")
	w.newKG("fresh")
	for _, source := range []string{"src_b", "src_a"} {
		w.readInto("fresh", source, nil)
	}
	w.kgAre("fresh", "built from nothing under the chain", "M1: a/1 b/1 b/2")
	w.hasMerge("fresh", "built from nothing", "S1", "M1")
	w.hasMerge("fresh", "built from nothing", "U1", "M1")
	events := len(w.kgEvents("fresh"))
	for _, source := range []string{"src_a", "src_b"} {
		w.readInto("fresh", source, nil)
	}
	w.kgAre("fresh", "read again", "M1: a/1 b/1 b/2")
	if got := len(w.kgEvents("fresh")); got != events {
		t.Errorf("reading again added %d events", got-events)
	}
	w.turn(s, u, "different")
	w.kgAre("fresh", "the inner decision taken back", "M1: a/1 b/2", "U1: b/1")
	w.are("in the KG main too", "M1: a/1 b/2", "U1: b/1")
}

// idwHold makes the next run that computes in main stop before it applies, at the table of its differences, and gives what lets it go on.
func (w *idwWorld) idwHold() (waiting, release func()) {
	t := w.t
	t.Helper()
	hold, err := w.s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hold.Rollback() })
	if _, err := hold.Exec(`LOCK TABLE ` + pgschema.Qualified(w.s.mprSchema(t), pgschema.TableIngestDiff) + ` IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	waiting = func() {
		splWait(t, "the computing waits for the table", nil, func() bool {
			var waits bool
			if err := w.s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waits); err != nil {
				t.Fatal(err)
			}
			return waits
		})
	}
	release = func() {
		if err := hold.Rollback(); err != nil {
			t.Fatal(err)
		}
	}
	return waiting, release
}

// Case 12 (k2): a run computed before a decision and applied after it was made. The two take turns in the line of the KG, and the KG is what both say.
//
// [REQ-2041] [REQ-2042]
func TestIdentityRunAndDecisionTakeTurns(t *testing.T) {
	w := idwPair(t)
	waiting, release := w.idwHold()
	w.with("b/1", "U1 M1")
	w.publish()
	run := irwRunID(t, w.s.splCall(t, http.MethodPost, "/v1/sync-runs", splKeyOf("run"), `{"kg":"main","source_id":"src_b"}`))
	waiting()
	d := w.decision("same", w.nat("S1"), w.nat("U1"))
	idwTaken(t, w.write("PhysicalServer", []idmDecision{d}))
	w.note("decide same S1 U1 while the run of src_b waits to apply")
	time.Sleep(2 * time.Second) // what applies a decision without waiting for the line has the time to do so
	release()
	if done := w.s.splAwait(t, run); irwAt(done.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the run that was held: %s", done.text)
	}
	w.reads++
	w.told("src_b")
	w.model.dec = []idmDecision{d}
	w.computeModel()
	w.are("both done", "S1: a/1 b/1")
	w.eventsStay("both done")
}

// Case 16: a limit on the number of links does not hold a decision back: the two are one object, one link stays and the run says the problem. A record that names
// another rack changes no grouping.
//
// [REQ-2056]
func TestIdentityCardinalityIsALinkProblemUnderADecision(t *testing.T) {
	w := idwUp(t, idwOptions{})
	w.set("a/1", idwServer{s: idwValue("S1"), rack: "T1"})
	w.run("src_a")
	w.set("b/1", idwServer{u: idwValue("U1"), rack: "T2"})
	w.run("src_b")
	w.decide("same", w.nat("S1"), w.nat("U1"))
	w.are("one object in two racks", "S1: a/1 b/1")
	w.set("b/1", idwServer{u: idwValue("U1"), rack: "T2", host: "h-new.example.test"})
	w.runSays("src_b", "cardinality")
	w.set("b/1", idwServer{u: idwValue("U1"), rack: "T1"})
	w.run("src_b")
	w.are("both in one rack", "S1: a/1 b/1")
	w.set("a/1", idwServer{s: idwValue("S1"), rack: "T3"})
	w.run("src_a")
	w.are("one rack changed", "S1: a/1 b/1")
}

// Old ids answer the object that is there now: an object that data merged before is decided to be one with a third and then not, an unrelated record changes while
// they are one, and at last the old id is live again.
//
// [REQ-2047] [REQ-2064]
func TestIdentityAnOldIDAnswersTheObjectThereIsNow(t *testing.T) {
	w := idwPair(t)
	s, u, m := w.nat("S1"), w.nat("U1"), w.nat("M1")
	w.server("a/2", "S1 U1")
	w.are("a record joins the two", "S1: a/1 a/2 b/1")
	w.answers("merged by data", u, s)
	w.server("b/2", "M1")
	w.decide("same", m, s)
	w.are("decided", "M1: a/1 a/2 b/1 b/2")
	w.answers("merged by data and then by a decision", u, m)
	w.answers("merged by a decision", s, m)
	w.server("b/3", "U2")
	w.turn(m, s, "different")
	w.are("taken back", "S1: a/1 a/2 b/1", "M1: b/2", "U2: b/3")
	w.answers("taken back", u, s)
	w.answers("taken back", s, s)
	w.answers("taken back", m, m)
	w.remove("a/2")
	w.are("the record that joined them is gone", "S1: a/1", "U1: b/1", "M1: b/2", "U2: b/3")
	w.answers("live again", u, u)
}
