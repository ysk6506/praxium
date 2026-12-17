package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// splSourceB2 and splFeedB2 are a src_b whose servers have two keys, the system uuid and the manufacturer with the serial number: a source that changes one of them is read
// into the object the other still finds.
const (
	splSourceB2 = `{"version":1,"id":"src_b","adapter":"http","push":{"enabled":true},"connection":{"base_url":%q,"auth":{"kind":"bearer","credential":{"secret_id":"sec_b"}}},
	  "datasets":[{"id":"ds_servers","request":{"path":"/servers"},"response_format":"json_lines","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"uuid"},{"name":"ip"},{"name":"host"},{"name":"rf"},{"name":"mfr"},{"name":"sn"}]}]}`
	splFeedB2 = `{"id":"f_src_b","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"system_uuid","column":"uuid"},{"attribute":"primary_address","column":"ip"},{"attribute":"hostname","column":"host"},
	    {"attribute":"manufacturer","column":"mfr"},{"attribute":"serial_number","column":"sn"}],
	  "identity":[{"components":[{"property":"system_uuid","column":"uuid"}],"priority":1},{"scheme":"redfish_system_id","column":"rf","priority":2},
	    {"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"sn"}],"priority":3}]}`
)

// splUpTwoKeys starts the server with the source src_b of three keys.
func splUpTwoKeys(t *testing.T) *splServer {
	t.Helper()
	return splStart(t, func(b *splAPI) (string, string) {
		return fmt.Sprintf(splSourceB2, "http://"+b.hostPort()+"/v1"), impMapping("src_b", splFeedB2)
	})
}

// splServerB2 is the line src_b gives of a server of several keys; a key it has no value of is left empty.
func splServerB2(asset, uuid, rf, ip, host, serial string) string {
	mfr := ""
	if serial != "" {
		mfr = "Beta"
	}
	return fmt.Sprintf(`{"asset_id":%q,"uuid":%q,"rf":%q,"ip":%q,"host":%q,"mfr":%q,"sn":%q}`, asset, uuid, rf, ip, host, mfr, serial)
}

// splApply is how far the decision of a pair is applied, as the candidate tells it: the state and the places of its problems.
func (s *splServer) splApply(t *testing.T, candidate string) string {
	t.Helper()
	a := s.splCall(t, http.MethodGet, "/v1/kgs/main/duplicate-candidates/"+candidate, "", "")
	var out []string
	out = append(out, fmt.Sprint(irwAt(a.doc, "data", "apply_state")))
	list, _ := irwAt(a.doc, "data", "problems").([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		out = append(out, fmt.Sprint(m["kind"])+":"+fmt.Sprint(m["location"]))
	}
	return strings.Join(out, " ")
}

// [REQ-1934]
// A source changes a key value while its object is merged into another one: the new key binds to the survivor. The split gives that key back to the absorbed side, since the
// source that made it has records only there, so that reading both sources again leaves two objects, each with its own values and the id it had, and nothing mixed.
func TestSplAKeyThatChangedWhileMergedGoesBackToTheSplitOffObject(t *testing.T) {
	s := splUpTwoKeys(t)
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", splServerB2("b-1", "uuid-1", "RF-1", "192.0.2.10", "h1.example.test", ""))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idR := ids["a-1"], ids["b-1"]
	s.splDecide(t, s.splCandidate(t, idS, idR), "same", idS)
	s.splApplied(t, "merge", 1)

	// the source of the absorbed side changes its key while the two are one thing
	s.b.set("/servers", splServerB2("b-1", "uuid-2", "RF-1", "192.0.2.10", "h1.example.test", ""))
	s.splRunClean(t, "src_b", "source_conflict")
	s.splIsMerged(t, "merged, the key changed", idR, idS)
	if got := s.splServers(t); len(got) != 1 {
		t.Fatalf("one server is live: %v", got)
	}

	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	s.splIs(t, "split", idS, "src_a", "name=a-1", "system_uuid=", "hostname=")
	s.splRunClean(t, "src_b")
	s.splRunClean(t, "src_a")
	s.splIs(t, "read again", idR, "src_b", "name=b-1", "system_uuid=uuid-2", "hostname=h1.example.test")
	s.splIs(t, "read again", idS, "src_a", "name=a-1", "system_uuid=", "hostname=")
	if got := s.splServers(t); len(got) != 2 || got["b-1"] != idR || got["a-1"] != idS {
		t.Errorf("the servers: %v", got)
	}
}

// [REQ-1934]
// Both sides are records of one source, and the source changes the key of the absorbed side while they are merged. The key cannot be told to be the absorbed side's (an identifier
// is held by the object, not by the values of one side's records), so the split is refused with the reason, and the two stay one object: nothing is mixed by a guess.
func TestSplAKeyThatCannotBeAttributedStopsTheSplit(t *testing.T) {
	s := splUpTwoKeys(t)
	s.a.set("/servers", splServerA("a-9", "SN-9", "192.0.2.99"))
	s.b.set("/servers", splServerB2("b-1", "", "RF-1", "192.0.2.10", "h1.example.test", "SNB-1"), splServerB2("b-2", "uuid-2", "", "192.0.2.10", "h2.example.test", ""))
	s.splRun(t, "src_a")
	s.splRun(t, "src_b")
	ids := s.splServers(t)
	idS, idR := ids["b-2"], ids["b-1"]
	candidate := s.splCandidate(t, idS, idR)
	s.splDecide(t, candidate, "same", idS)
	s.splApplied(t, "merge", 1)
	s.b.set("/servers", splServerB2("b-1", "", "RF-1b", "192.0.2.10", "h1.example.test", "SNB-1"), splServerB2("b-2", "uuid-2", "", "192.0.2.10", "h2.example.test", ""))
	s.splRunClean(t, "src_b", "source_conflict")

	s.splRevert(t, idR)
	splWait(t, "the split is told as refused", func() {
		s.splCall(t, http.MethodPost, "/v1/kgs/main/duplicate-scans:rescan", splKeyOf("rescan"), `{"object_type":"PhysicalServer"}`)
	}, func() bool { return strings.Contains(s.splApply(t, candidate), "key_origin_unclear") })
	s.splIsMerged(t, "still merged", idR, idS)
	if got := s.splServers(t); len(got) != 2 { // the merged server and the one of the other source
		t.Errorf("the two are still one: %v", got)
	}
	if got := splKinds(s.splEvents(t)); strings.Contains(got, "split") {
		t.Errorf("the history of identity has a split: %s", got)
	}
}
