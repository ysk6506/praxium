package main

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
)

// splServerBL is the line src_b gives of a server that has a redfish id and stands in a rack.
func splServerBL(asset, uuid, ip, host, rf, rack string) string {
	return fmt.Sprintf(`{"asset_id":%q,"uuid":%q,"ip":%q,"host":%q,"rf":%q,"rack":%q}`, asset, uuid, ip, host, rf, rack)
}

// splLinks are the links of an object as the read of its neighbours tells them: the direction, the link type and the id of the object at the other end.
func (s *splServer) splLinks(t *testing.T, id string) string {
	t.Helper()
	a := s.splCall(t, http.MethodGet, "/v1/kgs/main/objects/"+id+"/links?limit=100", "", "")
	if a.status != http.StatusOK {
		t.Fatalf("the links of %s: %d %s", id, a.status, a.text)
	}
	var out []string
	list, _ := irwAt(a.doc, "data").([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		out = append(out, fmt.Sprint(m["direction"])+" "+fmt.Sprint(m["link_type"])+" "+fmt.Sprint(m["peer_object_id"]))
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

// splHolds holds that an object has these identifiers ("scheme=value"), and no other.
func (s *splServer) splHolds(t *testing.T, what, id string, idents ...string) {
	t.Helper()
	got := s.splGet(t, id).idents
	if strings.Join(got, ",") != strings.Join(idents, ",") {
		t.Errorf("%s: the identifiers of %s are %v, wanted %v", what, id, got, idents)
	}
}

// [REQ-1932] [REQ-1933] [REQ-1934] [REQ-1936] [REQ-1939]
// A server of one source stands in a rack, has a management controller that is part of it and an identifier. The two sources are merged and the merge is reverted: the links
// the merge moved to the survivor (the one that goes out to the rack and the one that comes in from the controller) and the identifier go back to the server of the
// source, the survivor has none of them, and a read of the source again keeps it so. The rack and the controller have one link each, to the server of the source.
func TestSplASplitGivesBackTheLinksAndIdentifiersTheMergeMoved(t *testing.T) {
	s := splUp(t, true)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerBL("b-1", "uuid-1", "192.0.2.10", "h1.example.test", "RF-1", "TAG-1"))
	s.b.set("/racks", `{"rack_id":"r-1","tag":"TAG-1"}`)
	s.b.set("/bmcs", `{"bmc_id":"bmc-1","mfr":"Acme","serial":"BMC-1","mac":"AA:BB:CC:00:00:01","uuid":"uuid-1"}`)
	s.splRunClean(t, "src_a")
	s.splRunClean(t, "src_b")
	ids := s.splServers(t)
	idS, idR := ids["a-1"], ids["b-1"]
	var idRack, idBmc string
	for _, id := range s.splList(t, "Rack") {
		idRack = id
	}
	for _, id := range s.splList(t, "Bmc") {
		idBmc = id
	}
	if idS == "" || idR == "" || idRack == "" || idBmc == "" {
		t.Fatalf("the objects: %v rack %q bmc %q", ids, idRack, idBmc)
	}
	linksR := s.splLinks(t, idR)
	if !strings.Contains(linksR, "MOUNTED_IN "+idRack) || !strings.Contains(linksR, "PART_OF "+idBmc) {
		t.Fatalf("the links of the server of src_b before the merge: %s", linksR)
	}
	s.splHolds(t, "before the merge", idR, "redfish_system_id=RF-1")
	s.splHolds(t, "before the merge", idS)
	if got := s.splLinks(t, idS); got != "" {
		t.Fatalf("the server of src_a has links before the merge: %s", got)
	}

	candidate := s.splCandidate(t, idS, idR)
	s.splDecide(t, candidate, "same", idS)
	s.splApplied(t, "merge", 1)
	if got := s.splLinks(t, idS); got != linksR {
		t.Errorf("after the merge the survivor has the links %q, wanted %q", got, linksR)
	}
	s.splHolds(t, "after the merge", idS, "redfish_system_id=RF-1")

	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	check := func(what string) {
		t.Helper()
		s.splIs(t, what, idR, "src_b", "name=b-1", "system_uuid=uuid-1")
		s.splIs(t, what, idS, "src_a", "name=a-1", "system_uuid=", "hostname=")
		if got := s.splLinks(t, idR); got != linksR {
			t.Errorf("%s: the server of src_b has the links %q, wanted %q", what, got, linksR)
		}
		if got := s.splLinks(t, idS); got != "" {
			t.Errorf("%s: the server of src_a has the links %q, wanted none", what, got)
		}
		if got := s.splLinks(t, idRack); strings.Count(got, "MOUNTED_IN") != 1 || !strings.Contains(got, idR) {
			t.Errorf("%s: the links of the rack: %q", what, got)
		}
		if got := s.splLinks(t, idBmc); strings.Count(got, "PART_OF") != 1 || !strings.Contains(got, idR) {
			t.Errorf("%s: the links of the controller: %q", what, got)
		}
		s.splHolds(t, what, idR, "redfish_system_id=RF-1")
		s.splHolds(t, what, idS)
	}
	check("after the split")
	s.splRunClean(t, "src_b")
	check("after the read of src_b")
	s.splRunClean(t, "src_a")
	check("after the read of both")
}

// [REQ-1934] [REQ-1936] [REQ-1937] [REQ-1939]
// One server of src_a absorbs two servers of src_b, one after the other. The merge of the first is reverted: that one comes back as itself with its own values and keeps its
// key, the other stays merged, and a read of src_b binds each record to its own object. Then the merge of the second is reverted too, and the three are read again.
func TestSplASplitInAChainOfMergesGivesBackOnlyThatMerge(t *testing.T) {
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
	s.splDecide(t, s.splCandidate(t, idS, idB), "same", idS)
	s.splApplied(t, "merge", 1)
	s.splDecide(t, s.splCandidate(t, idS, idC), "same", idS)
	s.splApplied(t, "merge", 2)
	s.splIsMerged(t, "merged", idB, idS)
	s.splIsMerged(t, "merged", idC, idS)
	if got := s.splServers(t); len(got) != 1 {
		t.Fatalf("one server is live: %v", got)
	}

	s.splRevert(t, idB)
	s.splApplied(t, "split", 1)
	s.splIs(t, "the first is split", idB, "src_b", "name=b-1", "system_uuid=uuid-1", "hostname=h1.example.test")
	s.splIsMerged(t, "the second is merged", idC, idS)
	if o := s.splGet(t, idS); o.attrs["hostname"] != "" || o.attrs["system_uuid"] == "uuid-1" || o.attrs["name"] != "a-1" {
		t.Errorf("the survivor keeps values of the first: %v", o.attrs)
	}
	s.splRunClean(t, "src_b", "source_conflict")
	s.splIs(t, "src_b is read", idB, "src_b", "name=b-1", "system_uuid=uuid-1", "hostname=h1.example.test")
	s.splIs(t, "src_b is read", idS, "src_a,src_b", "name=a-1", "system_uuid=uuid-2", "hostname=")
	if got := s.splServers(t); len(got) != 2 || got["b-1"] != idB || got["a-1"] != idS {
		t.Errorf("two servers are live: %v", got)
	}

	// the merge of the second is reverted too: each of the three is its own object again
	s.splRevert(t, idC)
	s.splApplied(t, "split", 2)
	s.splIs(t, "the second is split", idC, "src_b", "name=b-2", "system_uuid=uuid-2")
	s.splIs(t, "the second is split", idS, "src_a", "name=a-1", "system_uuid=", "hostname=")
	s.splRunClean(t, "src_b")
	s.splRunClean(t, "src_a")
	s.splIs(t, "all are read again", idB, "src_b", "name=b-1", "system_uuid=uuid-1", "hostname=h1.example.test")
	s.splIs(t, "all are read again", idC, "src_b", "name=b-2", "system_uuid=uuid-2")
	s.splIs(t, "all are read again", idS, "src_a", "name=a-1", "system_uuid=", "hostname=")
	if got := s.splServers(t); len(got) != 3 || got["b-1"] != idB || got["b-2"] != idC || got["a-1"] != idS {
		t.Errorf("the three servers are live: %v", got)
	}
	var kinds []string
	for _, e := range s.splEvents(t) {
		kinds = append(kinds, e.kind)
	}
	if got := strings.Join(kinds, " "); got != "split split merge merge" {
		t.Errorf("the history of identity (newest first): %s", got)
	}
}

// [REQ-1933] [REQ-1937]
// A server of src_b stands in a rack and is merged with a server of src_a. While they are merged, the source says the server stands in another rack. The link of the merged
// server follows the record during the merge (it ends at the other rack and the first rack has none), and when the merge is reverted the server of src_b has the link to the
// other rack and the server of src_a has none, also after the sources are read again: the link is not left on the rack the record no longer names.
func TestSplALinkThatChangesWhileMergedIsAppliedAndStaysOnTheRightServerAfterTheSplit(t *testing.T) {
	splLinkChangedWhileMerged(t, true)
}

// [REQ-1933] [REQ-1937]
// The same, when no run reads the source while the objects are merged: the split gives back the link the server had, and the first read after it makes the link to the other rack
// and takes the first one out (the records stand under the links that were given back, so the link does not stay as one no ingestion made).
func TestSplALinkThatChangesWhileMergedIsMadeByTheFirstReadAfterTheSplit(t *testing.T) {
	splLinkChangedWhileMerged(t, false)
}

func splLinkChangedWhileMerged(t *testing.T, readWhileMerged bool) {
	t.Helper()
	s := splUp(t, true)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerBL("b-1", "uuid-1", "192.0.2.10", "h1.example.test", "RF-1", "TAG-1"))
	s.b.set("/racks", `{"rack_id":"r-1","tag":"TAG-1"}`, `{"rack_id":"r-2","tag":"TAG-2"}`)
	s.b.set("/bmcs", `{"bmc_id":"bmc-1","mfr":"Acme","serial":"BMC-1","mac":"AA:BB:CC:00:00:01","uuid":"uuid-1"}`)
	s.splRunClean(t, "src_a")
	s.splRunClean(t, "src_b")
	ids := s.splServers(t)
	idS, idR := ids["a-1"], ids["b-1"]
	racks := s.splList(t, "Rack")
	idRack1, idRack2 := racks["r-1"], racks["r-2"]
	if idS == "" || idR == "" || idRack1 == "" || idRack2 == "" || idRack1 == idRack2 {
		t.Fatalf("the objects: %v racks %v", ids, racks)
	}
	s.splDecide(t, s.splCandidate(t, idS, idR), "same", idS)
	s.splApplied(t, "merge", 1)
	if got := s.splLinks(t, idS); !strings.Contains(got, "MOUNTED_IN "+idRack1) {
		t.Fatalf("after the merge the survivor has the links %q", got)
	}

	s.b.set("/servers", splServerBL("b-1", "uuid-1", "192.0.2.10", "h1.example.test", "RF-1", "TAG-2"))
	if readWhileMerged {
		s.splRunClean(t, "src_b", "source_conflict")
		if got := s.splLinks(t, idS); !strings.Contains(got, "MOUNTED_IN "+idRack2) || strings.Contains(got, idRack1) {
			t.Errorf("while merged the survivor has the links %q, wanted the rack %s and not %s", got, idRack2, idRack1)
		}
	}

	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	check := func(what string) {
		t.Helper()
		if got := s.splLinks(t, idR); !strings.Contains(got, "MOUNTED_IN "+idRack2) || strings.Contains(got, idRack1) {
			t.Errorf("%s: the server of src_b has the links %q, wanted the rack %s and not %s", what, got, idRack2, idRack1)
		}
		if got := s.splLinks(t, idS); got != "" {
			t.Errorf("%s: the server of src_a has the links %q, wanted none", what, got)
		}
		if got := s.splLinks(t, idRack1); got != "" {
			t.Errorf("%s: the first rack has the links %q, wanted none", what, got)
		}
		if got := s.splLinks(t, idRack2); strings.Count(got, "MOUNTED_IN") != 1 || !strings.Contains(got, idR) {
			t.Errorf("%s: the links of the other rack: %q", what, got)
		}
	}
	if readWhileMerged {
		check("after the split")
	}
	s.splRunClean(t, "src_b")
	check("after the read of src_b")
	s.splRunClean(t, "src_a")
	check("after the read of both")
}
