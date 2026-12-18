package pgingest

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The line of the runs of a KG at its gate and what a run waits for in it (ADR-0260). Every helper they add starts with gat, and they declare no method.

// gatAwait takes a run on to computing and holds it for its review, as the runner does when the review is asked for.
func gatAwait(t *testing.T, e *pgiEnv, l ingest.RunLease) {
	t.Helper()
	if err := e.st.AdvanceRun(e.ctx, l, ingest.RunReceiving, ingest.RunComputing); err != nil {
		t.Fatalf("the run %d to computing: %v", l.No, err)
	}
	if err := e.st.PauseForReview(e.ctx, l, ingest.ReviewState{Digest: "gat", Round: 1}); err != nil {
		t.Fatalf("the run %d held for its review: %v", l.No, err)
	}
}

// gatWaitFor asks what a run waits for, with the set a confirm would give it.
func gatWaitFor(t *testing.T, e *pgiEnv, no int64, kept ingest.RunSet) (ingest.RunWait, bool) {
	t.Helper()
	w, ok, err := e.st.RunWaitOf(e.ctx, no, kept)
	if err != nil {
		t.Fatal(err)
	}
	return w, ok
}

// [REQ-1960] [REQ-1961] [REQ-1962]
// A run that waits for a person is no part of the line at the gate of its KG: a run of a newer set is not kept from the gate by it (it did, and the run of the newer set waited
// for a confirm that waited for it), it holds no gate and says it waits for no run. Its confirm takes the set the run reads by at once, in the transaction that puts it to
// work, and is refused with the run it waits for (ingest.WaitOf) while another run of the KG is at work, and while one is in flight that keeps no set or another; the refusal
// changes nothing, and what the run is told it waits for is what the confirm is refused for.
func TestGatARunThatWaitsForAPersonIsNoPartOfTheLineAndItsConfirmNamesTheRunItWaitsFor(t *testing.T) {
	e, kg := pgiOpenKG(t)
	for _, src := range []string{"src_a", "src_b", "src_c", "src_d"} {
		rrqPut(t, e, kg, src)
	}
	d1, d2, d3 := ingest.RunSet{No: 1, Hash: kernel.HashBytes([]byte("gat D-1"))}, ingest.RunSet{No: 2, Hash: kernel.HashBytes([]byte("gat D-2"))}, ingest.RunSet{No: 3, Hash: kernel.HashBytes([]byte("gat D-3"))}
	a := rhsOpenSet(t, e, kg, "src_a", d1.No, d1.Hash)
	gatAwait(t, e, a)
	if _, waits := gatWaitFor(t, e, a.No, d3); waits {
		t.Fatal("a run that waits for its review waits for a run of a KG that has none at work")
	}
	b := rhsOpenSet(t, e, kg, "src_b", d2.No, d2.Hash)
	if err := e.st.AdvanceRun(e.ctx, b, ingest.RunReceiving, ingest.RunComputing); err != nil {
		t.Fatalf("a run of a newer set while an older run waits for its review: %v", err)
	}
	// the run of D-2 is at work: it holds the gate, and the confirm of the run of D-1 is refused with it
	w, waits := gatWaitFor(t, e, a.No, d3)
	if !waits || w != (ingest.RunWait{Run: b.No, Reason: ingest.WaitKGBusy}) {
		t.Fatalf("what the run that waits for its review waits for: %+v %v", w, waits)
	}
	_, err := e.st.ConfirmReview(e.ctx, a.No, "srv-gat", time.Minute, kernel.HashBytes([]byte("gat plans")), d3)
	if got, ok := ingest.WaitOf(err); kernel.CodeOf(err) != ingest.CodeKGGateTaken || !ok || got != w {
		t.Fatalf("the confirm while another run is at work: %v (%+v)", err, got)
	}
	if r := rrqRead(t, e, a.No); r.Stage != ingest.RunAwaitingConfirmation || r.SetNo != d1.No {
		t.Fatalf("the refused confirm changed the run: %s D-%d", r.Stage, r.SetNo)
	}
	rhsEnd(t, e, b)
	// a run of D-2 that has not come to the gate yet goes before the run that would take D-3
	c := rhsOpenSet(t, e, kg, "src_c", d2.No, d2.Hash)
	w, waits = gatWaitFor(t, e, a.No, d3)
	if !waits || w != (ingest.RunWait{Run: c.No, Reason: ingest.WaitOlderDefinitions}) {
		t.Fatalf("what the run waits for while a run of another set is in flight: %+v %v", w, waits)
	}
	_, err = e.st.ConfirmReview(e.ctx, a.No, "srv-gat", time.Minute, kernel.HashBytes([]byte("gat plans")), d3)
	if got, ok := ingest.WaitOf(err); kernel.CodeOf(err) != ingest.CodeKGGateTaken || !ok || got != w {
		t.Fatalf("the confirm while a run of another set is in flight: %v (%+v)", err, got)
	}
	// the same run of D-2 is what it is for a run that has its source received and comes to the gate: it waits for no one, since the run that waits for its review is no run before it
	e.exec(t, `UPDATE sync_run SET counts = counts || '{"receive":{"datasets":[]}}'::jsonb WHERE run_no = $1`, c.No)
	if w, waits := gatWaitFor(t, e, c.No, ingest.RunSet{}); waits {
		t.Fatalf("a run that waits for the run that waits for its review: %+v", w)
	}
	rhsEnd(t, e, c)
	lease, err := e.st.ConfirmReview(e.ctx, a.No, "srv-gat", time.Minute, kernel.HashBytes([]byte("gat plans")), d3)
	if err != nil {
		t.Fatalf("the confirm when no other run is in the way: %v", err)
	}
	if r := rrqRead(t, e, a.No); r.Stage != ingest.RunComputing || r.SetNo != d3.No || r.SetHash != d3.Hash || lease.Attempt != 2 {
		t.Fatalf("the confirmed run is %s, of D-%d, attempt %d", r.Stage, r.SetNo, lease.Attempt)
	}
}

// [REQ-1962]
// A run that has received its source says which run it waits for at the gate: the run of an older set that goes first (the same order the move to computing keeps), then
// the run that holds the gate; a run that is still receiving, a run that waits for nobody and a run that is over say none. A run at work whose KG has to move to its set says the
// run of an older set that keeps it from moving.
func TestGatARunAtTheGateSaysWhichRunItWaitsFor(t *testing.T) {
	e, kg := pgiOpenKG(t)
	for _, src := range []string{"src_a", "src_b", "src_c"} {
		rrqPut(t, e, kg, src)
	}
	a := rhsOpenSet(t, e, kg, "src_a", 4, kernel.HashBytes([]byte("gat D-4")))
	b := rhsOpenSet(t, e, kg, "src_b", 6, kernel.HashBytes([]byte("gat D-6")))
	received := func(l ingest.RunLease) {
		e.exec(t, `UPDATE sync_run SET counts = counts || '{"receive":{"datasets":[]}}'::jsonb WHERE run_no = $1`, l.No)
	}
	if _, waits := gatWaitFor(t, e, b.No, ingest.RunSet{}); waits {
		t.Fatal("a run that is still receiving its source waits for a run")
	}
	received(b)
	if w, waits := gatWaitFor(t, e, b.No, ingest.RunSet{}); !waits || w != (ingest.RunWait{Run: a.No, Reason: ingest.WaitOlderDefinitions}) {
		t.Fatalf("the run of D-6 while the run of D-4 is in flight: %+v %v", w, waits)
	}
	received(a)
	if err := e.st.AdvanceRun(e.ctx, a, ingest.RunReceiving, ingest.RunComputing); err != nil {
		t.Fatal(err)
	}
	if w, waits := gatWaitFor(t, e, b.No, ingest.RunSet{}); !waits || w != (ingest.RunWait{Run: a.No, Reason: ingest.WaitOlderDefinitions}) {
		t.Fatalf("the run of D-6 while the run of D-4 is at work: %+v %v", w, waits)
	}
	if _, waits := gatWaitFor(t, e, a.No, ingest.RunSet{}); waits {
		t.Fatal("the run that holds the gate, and goes first, waits for a run")
	}
	// the KG writes with D-0. The run of D-4 at work waits for no run of D-6, which is above its set; the run of D-6 at work (the runs are put in the stages by the
	// record, as a server that took them over would) waits for the run of D-4 that keeps the KG from moving
	e.exec(t, `UPDATE sync_run SET stage = 'receiving' WHERE run_no = $1`, a.No)
	e.exec(t, `UPDATE sync_run SET stage = 'applying' WHERE run_no = $1`, b.No)
	if w, waits := gatWaitFor(t, e, b.No, ingest.RunSet{}); !waits || w != (ingest.RunWait{Run: a.No, Reason: ingest.WaitOlderDefinitions}) {
		t.Fatalf("the run of D-6 at work, to which the KG has to move: %+v %v", w, waits)
	}
	e.exec(t, `UPDATE sync_run SET stage = 'receiving' WHERE run_no = $1`, b.No)
	e.exec(t, `UPDATE sync_run SET stage = 'applying' WHERE run_no = $1`, a.No)
	if _, waits := gatWaitFor(t, e, a.No, ingest.RunSet{}); waits {
		t.Fatal("the run of D-4 at work waits for the run of D-6, which is above its set")
	}
	rhsEnd(t, e, a)
	if _, waits := gatWaitFor(t, e, b.No, ingest.RunSet{}); waits {
		t.Fatal("a run waits for a run that is over")
	}
	if _, _, err := e.st.RunWaitOf(e.ctx, 999999, ingest.RunSet{}); kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("a run that is not there: %v", err)
	}
}
