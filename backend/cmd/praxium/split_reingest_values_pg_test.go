package main

import (
	"fmt"
	"net/http"
	"testing"
)

// [REQ-1930] [REQ-1934]
// Both sources are read again while their servers are one thing, and the merge is reverted. The moment the split is applied, with no run in between, each object holds the
// values its own records give now: the survivor the address its source reads now and the absorbed one the host name its source reads now, not what the KG held before the merge
// and not what the merge left on the survivor. A run that follows changes nothing.
func TestSplTheValuesOfASplitAreMadeFromTheirOwnRecordsAtOnce(t *testing.T) {
	s := splUp(t, false)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h1.example.test"))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idR := ids["a-1"], ids["b-1"]
	s.splDecide(t, s.splCandidate(t, idS, idR), "same", idS)
	s.splApplied(t, "merge", 1)

	// both sources read other values while the two are one thing
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.11"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h2.example.test"))
	s.splRunClean(t, "src_a", "source_conflict")
	s.splRunClean(t, "src_b", "source_conflict")
	s.splIsMerged(t, "read while merged", idR, idS)

	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	s.splIs(t, "the split, no run after it", idS, "src_a", "name=a-1", "primary_address=192.0.2.11", "hostname=", "system_uuid=")
	s.splIs(t, "the split, no run after it", idR, "src_b", "name=b-1", "primary_address=192.0.2.10", "hostname=h2.example.test", "system_uuid=uuid-1")

	s.splRunClean(t, "src_a")
	s.splRunClean(t, "src_b")
	s.splIs(t, "a run after the split", idS, "src_a", "name=a-1", "primary_address=192.0.2.11", "hostname=", "system_uuid=")
	s.splIs(t, "a run after the split", idR, "src_b", "name=b-1", "primary_address=192.0.2.10", "hostname=h2.example.test", "system_uuid=uuid-1")
}

// [REQ-1930] [REQ-1934]
// A chain: one server absorbs a second and is itself merged into a third, the sources are read again, and the inner merge is reverted. The object that holds what was merged
// keeps the values of the records of the two objects that stay in it, as their sources read them now, and the object that was split off has the values of its own record.
func TestSplTheValuesOfAnInnerSplitKeepWhatTheChainHolds(t *testing.T) {
	s := splUp(t, false)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h1.example.test"), splServerB("b-2", "uuid-2", "192.0.2.10", "h2.example.test"))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idB, idC := ids["a-1"], ids["b-1"], ids["b-2"]
	s.splDecide(t, s.splCandidate(t, idS, idC), "same", idS) // the second goes into the first
	s.splApplied(t, "merge", 1)
	s.splDecide(t, s.splCandidate(t, idS, idB), "same", idB) // the first goes into the third
	s.splApplied(t, "merge", 2)

	// the sources read other values while the three are one thing
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.12"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h9.example.test"), splServerB("b-2", "uuid-2", "192.0.2.10", "h8.example.test"))
	s.splRunClean(t, "src_a", "source_conflict")
	s.splRunClean(t, "src_b", "source_conflict")

	s.splRevert(t, idC)
	s.splApplied(t, "split", 1)
	s.splIs(t, "the inner split", idC, "src_b", "name=b-2", "hostname=h8.example.test", "system_uuid=uuid-2")
	s.splIsMerged(t, "the survivor stays merged", idS, idB)
	s.splIs(t, "the inner split", idB, "src_a,src_b", "name=a-1", "hostname=h9.example.test", "system_uuid=uuid-1")
	if o := s.splGet(t, idB); o.attrs["primary_address"] == "" {
		t.Errorf("the object that holds the chain lost the address: %v", o.attrs)
	}

	s.splRunClean(t, "src_a", "source_conflict")
	s.splRunClean(t, "src_b", "source_conflict")
	s.splIs(t, "a run after the inner split", idC, "src_b", "name=b-2", "hostname=h8.example.test", "system_uuid=uuid-2")
	s.splIs(t, "a run after the inner split", idB, "src_a,src_b", "name=a-1", "hostname=h9.example.test", "system_uuid=uuid-1")
}

// [REQ-1930] [REQ-1934]
// A value a stream wrote while the two servers were one thing belongs to the record that sent it: the moment the split is applied it is on the object of that record, and the
// other object has none of it.
func TestSplAValueOfTheStreamGoesToTheObjectOfItsRecordAtTheSplit(t *testing.T) {
	s := splUp(t, false)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h1.example.test"))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idR := ids["a-1"], ids["b-1"]
	s.splDecide(t, s.splCandidate(t, idS, idR), "same", idS)
	s.splApplied(t, "merge", 1)

	event := `[{"event_id":"spl-event-0100","record":` + splServerB("b-1", "uuid-1", "192.0.2.10", "h5.example.test") + `}]`
	if a := s.splCall(t, http.MethodPost, "/v1/sources/src_b/datasets/ds_servers/change-events", "", event); a.status != http.StatusAccepted {
		t.Fatalf("the push: %d %s", a.status, a.text)
	}
	splWait(t, "the change of the stream is applied", nil, func() bool { return s.splGet(t, idS).attrs["hostname"] == "h5.example.test" })

	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	s.splIs(t, "the split, no run after it", idR, "src_b", "name=b-1", "hostname=h5.example.test", "system_uuid=uuid-1")
	s.splIs(t, "the split, no run after it", idS, "src_a", "name=a-1", "hostname=", "system_uuid=")
}

// splUpRetiring starts the server with a src_b whose feed retires the objects no record stands under, as the feeds of a source that drops what it no longer has do.
func splUpRetiring(t *testing.T) *splServer {
	t.Helper()
	return splStart(t, func(b *splAPI) (string, string) {
		return fmt.Sprintf(splSourceB, "http://"+b.hostPort()+"/v1", ""), impMapping("src_b", fmt.Sprintf(splFeedB, `,"retires_objects":true`))
	})
}

// [REQ-1930] [REQ-1934]
// A record whose only key changes makes an object of its own, and the object it stood under is retired by the run that reads the change when nothing else stands under it. A
// server that was merged into another one cannot be retired then. The split gives it back, and it has no record under it, so it is retired again: the KG ends with the two
// servers the person decided there are, and the one of the changed record, as it ends for a server that was never merged, and no ghost of the first is left.
func TestSplAKeyThatChangedOnASingleKeyLeavesNoGhostAfterTheSplit(t *testing.T) {
	s := splUpRetiring(t)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h1.example.test"))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idR := ids["a-1"], ids["b-1"]
	s.splDecide(t, s.splCandidate(t, idS, idR), "same", idS)
	s.splApplied(t, "merge", 1)

	// the key of the record of the absorbed side changes while the two are one thing
	s.b.set("/servers", splServerB("b-1", "uuid-2", "192.0.2.10", "h1.example.test"))
	s.splRunClean(t, "src_b", "source_conflict")

	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	got := s.splServers(t)
	if n := s.splCount(t, "PhysicalServer"); n != 2 || len(got) != 2 || got["a-1"] != idS || got["b-1"] == "" || got["b-1"] == idR {
		t.Fatalf("the servers after the split: %d live, %v (the absorbed one was %s)", n, got, idR)
	}
	s.splIs(t, "the split", idS, "src_a", "name=a-1", "hostname=", "system_uuid=")
	s.splIs(t, "the split", got["b-1"], "src_b", "name=b-1", "system_uuid=uuid-2", "hostname=h1.example.test")

	s.splRunClean(t, "src_b")
	s.splRunClean(t, "src_a")
	if again, n := s.splServers(t), s.splCount(t, "PhysicalServer"); n != 2 || len(again) != 2 || again["a-1"] != idS || again["b-1"] != got["b-1"] {
		t.Errorf("the servers after the runs: %d live, %v, wanted %v", n, again, got)
	}
}
