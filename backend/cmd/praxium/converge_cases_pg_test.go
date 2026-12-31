package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The cases the independent verification of ADR-0264 found, each as a test of its own (ADR-0265). The data is made up.

// mrbRebound says whether the server marked the merge of the absorbed object as followed up.
func (s *splServer) mrbRebound(t *testing.T, absorbed string) bool {
	t.Helper()
	var done bool
	if err := s.db.QueryRow(`SELECT COALESCE(recomputed, false) FROM dup_merge WHERE absorbed = $1`, absorbed).Scan(&done); err != nil {
		t.Fatal(err)
	}
	return done
}

// cvgRestarts is how many times the server is started again: the start that skips the work of an upgrade does so only now and then.
const cvgRestarts = 12

// The work an upgrade leaves is done at every start of the server, with no run and no request to wake it.
//
// [REQ-2011]
func TestCvgEveryStartOfTheServerDoesTheWorkAnUpgradeLeft(t *testing.T) {
	s, idB := mrbMerged(t, "b")
	idA := s.mrbAbsorbed(t, idB)
	s.stop()
	for i := 1; i <= cvgRestarts; i++ {
		if _, err := s.db.Exec(`UPDATE dup_merge SET recomputed = NULL WHERE absorbed = $1`, idA); err != nil {
			t.Fatal(err)
		}
		again, _ := splServe(t, s.args...)
		done := false
		for wait := 0; wait < 100 && !done; wait++ {
			time.Sleep(100 * time.Millisecond)
			done = s.mrbRebound(t, idA)
		}
		again.stop()
		if !done {
			t.Fatalf("start %d: the server left the work of the upgrade undone", i)
		}
	}
}

// A server that stops right after a decision is applied, before the range is computed again, finishes the computing when it is started again. The test holds the computing
// back at the table of the differences of a run, which applying a decision does not touch.
//
// [REQ-2017]
func TestCvgAStopRightAfterADecisionLeavesNothingUndone(t *testing.T) {
	s := splUp(t, false)
	s.a.set("/servers", splServerA("srvA1", "SNA-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("srvB1", "uuid-b1", "192.0.2.10", "gpu-b1.example.test"))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idA, idB := ids["srvA1"], ids["srvB1"]
	candidate := s.splCandidate(t, idA, idB)
	hold, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hold.Rollback() })
	if _, err := hold.Exec(`LOCK TABLE ` + pgschema.Qualified(s.mprSchema(t), pgschema.TableIngestDiff) + ` IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	s.splDecide(t, candidate, "same", idB)
	splWait(t, "the computing waits for the table", nil, func() bool {
		var waits bool
		if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waits); err != nil {
			t.Fatal(err)
		}
		return waits
	})
	s.stop()
	if s.mrbRebound(t, idA) {
		t.Fatal("the range was computed before the server stopped: the test stopped nothing in the middle")
	}
	if err := hold.Rollback(); err != nil {
		t.Fatal(err)
	}
	s.irwServer, s.clock = splServe(t, s.args...)
	s.splApplied(t, "merge", 1)
	want := "shown=srvA1 name=srvA1 manufacturer=Acme serial=SNA-1 uuid=uuid-b1 host=gpu-b1.example.test address=192.0.2.10"
	if got := s.mrbValues(t, idB); got != want {
		t.Errorf("after the restart the server holds\n  %s\nwant\n  %s", got, want)
	}
}

// The values an earlier release lost, by computing the survivor from the records of one source, come back with the upgrade: the records are all there.
//
// [REQ-2012]
func TestCvgTheUpgradeBringsBackTheValuesThatWereLost(t *testing.T) {
	s, idB := mrbMerged(t, "b")
	idA := s.mrbAbsorbed(t, idB)
	// the first source is read once after the merge, so that the merge has left nothing that a later read of it has to do
	s.splRunClean(t, "src_a", "source_conflict")
	// the mark is taken away only after the loss: the earlier release lost the value before the upgrade, and a server that could do the work already might do it first
	s.mrbAgeRecords(t, idA, idB)
	s.b.set("/servers", splServerB("srvB1", "uuid-b1", "192.0.2.10", "gpu-b1x.example.test"))
	s.splRunClean(t, "src_b", "source_conflict")
	// the values are computed from the records and the decisions at every run (ADR-0266 decision 1), so the state of the earlier release does not lose them again
	if o := s.splGet(t, idB); o.attrs["serial_number"] != "SNA-1" {
		t.Errorf("the run in the state of the earlier release lost the value: %s", s.mrbValues(t, idB))
	}
	s.mrbUnmark(t, idA)
	ask := func() {
		s.splCall(t, "POST", "/v1/kgs/main/duplicate-scans:rescan", splKeyOf("rescan"), `{"object_type":"PhysicalServer"}`)
	}
	splWait(t, "the upgrade is done", ask, func() bool { return s.mrbRebound(t, idA) })
	want := "shown=srvA1 name=srvA1 manufacturer=Acme serial=SNA-1 uuid=uuid-b1 host=gpu-b1x.example.test address=192.0.2.10"
	for _, source := range []string{"src_a", "src_b", "src_a", "src_b"} {
		s.splRunClean(t, source, "source_conflict")
	}
	if got := s.mrbValues(t, idB); got != want {
		t.Errorf("after the upgrade and two reads of each source the server holds\n  %s\nwant\n  %s", got, want)
	}
}

// The children of the servers go back with the split, also when a source was read while the two were one.
//
// [REQ-2013]
func TestCvgASplitGivesTheChildrenBack(t *testing.T) {
	s := mprUp(t, mprChildren)
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idA, idB := ids["a-1"], ids["b-1"]
	s.splRunClean(t, "src_c")
	own := s.mprParents(t) // the processors stand on the server of the first source, the deployments on it and on their image
	s.splDecide(t, s.splCandidate(t, idA, idB), "same", idB)
	s.splApplied(t, "merge", 1)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.14"))
	s.splRunClean(t, "src_a", "source_conflict")
	s.splRevert(t, idA)
	s.splApplied(t, "split", 1)
	s.mprHolds(t, "just after the split", 2, 2, own)
	for _, source := range []string{"src_a", "src_b", "src_c"} {
		s.splRunClean(t, source)
	}
	s.mprHolds(t, "after each source was read", 2, 2, own)
}

// Each server of a split merge has the identifier its own record claims as soon as the split is applied.
//
// [REQ-2014]
func TestCvgASplitGivesEachObjectItsIdentifierAtOnce(t *testing.T) {
	s := cvgUp(t)
	data := cvgStart()
	s.cvgPublish(data)
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idA, idB := ids["a-1"], ids["b-1"]
	s.splDecide(t, s.splCandidate(t, idA, idB), "same", idB)
	s.splApplied(t, "merge", 1)
	data.a[0].ip = "192.0.2.11"
	s.cvgPublish(data)
	s.splRunClean(t, "src_a", "source_conflict")
	data.b[0].host = "h1x.example.test"
	s.cvgPublish(data)
	s.splRunClean(t, "src_b", "source_conflict")
	s.splRevert(t, idA)
	s.splApplied(t, "split", 1)
	for id, want := range map[string]string{idA: "redfish_system_id=rf-a1", idB: "redfish_system_id=rf-b1"} {
		splWait(t, "the split is over", nil, func() bool { return s.splGet(t, id).status == 200 })
		if got := s.splGet(t, id).idents; len(got) != 1 || got[0] != want {
			t.Errorf("just after the split the identifiers of %s are %v, wanted %s", id, got, want)
		}
	}
}

// A record that changed its natural key while its object was merged goes back with the split with what it says now.
//
// [REQ-2015]
func TestCvgASplitGivesTheValuesTheSourceSaysNow(t *testing.T) {
	s, idS := mrbMerged(t, "a")
	idR := s.mrbAbsorbed(t, idS)
	s.b.set("/servers", splServerB("srvB2", "uuid-b1", "192.0.2.10", "gpu-b1x.example.test"))
	s.splRunClean(t, "src_b", "source_conflict")
	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	s.splIs(t, "just after the split", idS, "src_a", "name=srvA1", "manufacturer=Acme", "serial_number=SNA-1", "hostname=", "system_uuid=")
	s.splIs(t, "just after the split", idR, "src_b", "name=srvB2", "manufacturer=", "hostname=gpu-b1x.example.test", "system_uuid=uuid-b1")
}

// The rows of the whole KG that wait for a source that is not collected are told by one read of the KG, and are gone from it once the source is collected.
//
// [REQ-2020]
func TestCvgTheHealthOfTheKgTellsTheRowsThatWait(t *testing.T) {
	s := mprUp(t, mprChildren)
	s.splRun(t, "src_c")
	waiting := func() string {
		a := s.splCall(t, "GET", "/v1/kgs/main/health", "", "")
		return fmt.Sprint(irwAt(a.doc, "meta", "summary", "waiting"))
	}
	splWait(t, "the health tells what waits", nil, func() bool { return strings.Contains(waiting(), "source_id:src_a") })
	s.splRun(t, "src_a")
	splWait(t, "the source that was collected is not waited for", nil, func() bool { return !strings.Contains(waiting(), "source_id:src_a") })
}
