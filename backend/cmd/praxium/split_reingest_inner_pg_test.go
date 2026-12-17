package main

import "testing"

// [REQ-1937]
// One server absorbs a second, then is itself merged into a third. The merge of the second is reverted over REST while its survivor is merged: it is a revert like any other, the
// second comes back as itself and its source is read into it, and the survivor stays merged into the third without the values of the second. Then the outer merge is reverted,
// and the three are three objects again.
func TestSplAnInnerMergeOfAChainIsRevertedOverRest(t *testing.T) {
	s := splUp(t, false)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB("b-1", "uuid-1", "192.0.2.10", "h1.example.test"), splServerB("b-2", "uuid-2", "192.0.2.10", ""))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idB, idC := ids["a-1"], ids["b-1"], ids["b-2"]
	if len(ids) != 3 || idS == "" || idB == "" || idC == "" {
		t.Fatalf("the three servers: %v", ids)
	}
	s.splDecide(t, s.splCandidate(t, idS, idC), "same", idS) // the second goes into the first
	s.splApplied(t, "merge", 1)
	s.splDecide(t, s.splCandidate(t, idS, idB), "same", idB) // the first goes into the third
	s.splApplied(t, "merge", 2)
	s.splIsMerged(t, "chain", idS, idB)
	s.splIsMerged(t, "chain", idC, idB)
	if got := s.splServers(t); len(got) != 1 {
		t.Fatalf("one server is live: %v", got)
	}

	// the inner merge is listed and reverted, though its survivor is merged
	var inner splEvent
	for _, e := range s.splEvents(t) {
		if e.kind == "merge" && e.retired == idC {
			inner = e
		}
	}
	if inner.id == "" {
		t.Fatalf("the inner merge is not listed: %v", s.splEvents(t))
	}
	s.splRevert(t, idC)
	s.splApplied(t, "split", 1)
	s.splIs(t, "the inner merge is reverted", idC, "src_b", "name=b-2", "system_uuid=uuid-2")
	s.splIsMerged(t, "the survivor stays merged", idS, idB)
	if o := s.splGet(t, idB); o.attrs["system_uuid"] == "uuid-2" || o.attrs["name"] != "b-1" {
		t.Errorf("the third keeps values of the second: %v", o.attrs)
	}
	s.splRunClean(t, "src_b", "source_conflict")
	s.splRunClean(t, "src_a", "source_conflict")
	s.splIs(t, "read again", idC, "src_b", "name=b-2", "system_uuid=uuid-2")
	if got := s.splServers(t); len(got) != 2 || got["b-1"] != idB || got["b-2"] != idC {
		t.Errorf("two servers are live: %v", got)
	}

	// the outer merge is reverted too
	s.splRevert(t, idS)
	s.splApplied(t, "split", 2)
	s.splRunClean(t, "src_b")
	s.splRunClean(t, "src_a")
	s.splIs(t, "all are split", idS, "src_a", "name=a-1", "system_uuid=", "hostname=")
	s.splIs(t, "all are split", idB, "src_b", "name=b-1", "system_uuid=uuid-1", "hostname=h1.example.test")
	s.splIs(t, "all are split", idC, "src_b", "name=b-2", "system_uuid=uuid-2")
	if got := s.splServers(t); len(got) != 3 {
		t.Errorf("three servers are live: %v", got)
	}
}
