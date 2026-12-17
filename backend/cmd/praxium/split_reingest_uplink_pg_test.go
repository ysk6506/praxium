package main

import (
	"fmt"
	"strings"
	"testing"
)

// splSourceB3 is a src_b that reads the servers, which are uplinked to a network device, and the network devices.
const (
	splSourceB3 = `{"version":1,"id":"src_b","adapter":"http","push":{"enabled":true},"connection":{"base_url":%q,"auth":{"kind":"bearer","credential":{"secret_id":"sec_b"}}},
	  "datasets":[{"id":"ds_servers","request":{"path":"/servers"},"response_format":"json_lines","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"uuid"},{"name":"ip"},{"name":"host"},{"name":"swm"},{"name":"sws"}]},
	  {"id":"ds_switches","request":{"path":"/switches"},"response_format":"json_lines","natural_key":["sw_id"],
	  "columns":[{"name":"sw_id"},{"name":"mfr"},{"name":"sn"},{"name":"host"},{"name":"ip"}]}]}`
	splFeedSwitch = `{"id":"f_switch","dataset":"ds_switches","object_type":"NetworkDevice","creates_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"sw_id"},{"attribute":"manufacturer","column":"mfr"},{"attribute":"serial_number","column":"sn"},{"attribute":"primary_address","column":"ip"},{"attribute":"hostname","column":"host"}],
	  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"sn"}],"priority":1},{"components":[{"property":"hostname","column":"host"}],"priority":2}]}`
	splLinksUplink = `,"links":[{"id":"l_uplink","link_type":"UPLINKED_VIA","from":{"feed":"f_src_b","columns":["swm","sws"]},"to":{"feed":"f_switch","columns":["mfr","sn"]},"condition":"same_key","basis":"declared"}]`
)

// [REQ-1933]
// A server of src_b is uplinked to a network device. While the server is merged with the server of another source, the network device is merged into another one. The split gives
// the server its link, to the network device that stands for the old one now, and takes the link off the survivor; reading src_b again leaves it so.
func TestSplALinkEndThatWasMergedMeanwhileIsGivenBackToTheDeviceThatStandsForIt(t *testing.T) {
	s := splStart(t, func(b *splAPI) (string, string) {
		return fmt.Sprintf(splSourceB3, "http://"+b.hostPort()+"/v1"), strings.TrimSuffix(impMapping("src_b", fmt.Sprintf(splFeedB, ""), splFeedSwitch), "}") + splLinksUplink + "}"
	})
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", `{"asset_id":"b-1","uuid":"uuid-1","ip":"192.0.2.10","host":"h1.example.test","swm":"Gamma","sws":"SW-1"}`)
	s.b.set("/switches", `{"sw_id":"sw-1","mfr":"Gamma","sn":"SW-1","host":"","ip":"192.0.2.50"}`, `{"sw_id":"sw-2","mfr":"","sn":"","host":"sw2.example.test","ip":"192.0.2.50"}`)
	s.splRunClean(t, "src_a")
	s.splRunClean(t, "src_b")
	servers, switches := s.splServers(t), s.splList(t, "NetworkDevice")
	idS, idR, idOld, idNew := servers["a-1"], servers["b-1"], switches["sw-1"], switches["sw-2"]
	if idS == "" || idR == "" || idOld == "" || idNew == "" {
		t.Fatalf("the objects: %v %v", servers, switches)
	}
	if got, want := s.splLinks(t, idR), "out UPLINKED_VIA "+idOld; got != want {
		t.Fatalf("the links of the server of src_b: %q, wanted %q", got, want)
	}
	s.splDecide(t, s.splCandidate(t, idS, idR), "same", idS)
	s.splApplied(t, "merge", 1)
	s.splDecide(t, s.splCandidate(t, idNew, idOld), "same", idNew) // the old device goes into the new one while the servers are merged
	s.splAppliedOf(t, "NetworkDevice", "merge", 2)
	if got, want := s.splLinks(t, idS), "out UPLINKED_VIA "+idNew; got != want {
		t.Fatalf("after both merges the survivor has the links %q, wanted %q", got, want)
	}

	// the server of src_b is read again while its device is merged: the link ends at the object that holds the device now and is kept
	s.b.set("/servers", `{"asset_id":"b-1","uuid":"uuid-1","ip":"192.0.2.10","host":"h2.example.test","swm":"Gamma","sws":"SW-1"}`)
	s.splRunClean(t, "src_b", "source_conflict") // the servers are one object, and say two names of it
	if got, want := s.splLinks(t, idS), "out UPLINKED_VIA "+idNew; got != want {
		t.Fatalf("after the read of the server with its device merged the survivor has the links %q, wanted %q", got, want)
	}

	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	check := func(what string) {
		t.Helper()
		if got, want := s.splLinks(t, idR), "out UPLINKED_VIA "+idNew; got != want {
			t.Errorf("%s: the server of src_b has the links %q, wanted %q", what, got, want)
		}
		if got := s.splLinks(t, idS); got != "" {
			t.Errorf("%s: the server of src_a has the links %q, wanted none", what, got)
		}
		s.splIs(t, what, idR, "src_b", "name=b-1", "system_uuid=uuid-1")
		s.splIs(t, what, idS, "src_a", "name=a-1", "system_uuid=")
	}
	check("after the split")
	s.splRunClean(t, "src_b")
	check("after the read of src_b")
	s.splRunClean(t, "src_a", "source_conflict") // the two devices of src_b are one object still, and say two things of it
	check("after the read of both")
}

// [REQ-1933] [REQ-1937]
// The server is merged, then its device is merged into another one, then the server is split and read again, and then the device is split: the link of the server of src_b
// ends at the device it names (the one that was split out again), not at the one that held it, and stays so after every later read. The split of the device cannot give the
// link back by itself, because the merge of the servers had made the link of the device a link of the survivor and the split of the server gave it to a record of another object:
// the split marks the records that make a link to the objects it touches, so that the next read makes their links again.
func TestSplALinkOfAServerSplitBeforeItsDeviceIsSplitEndsAtTheDeviceItNames(t *testing.T) {
	splDeviceSplitAfterServerSplit(t, false, true)
}

// The same, when no read of src_b comes between the split of the server and the split of the device.
func TestSplALinkOfAServerSplitBeforeItsDeviceIsSplitEndsAtTheDeviceWithNoReadBetween(t *testing.T) {
	splDeviceSplitAfterServerSplit(t, false, false)
}

// The same, when src_b is read while both are merged, before the server is split.
func TestSplALinkOfAServerSplitAfterAReadWhileMergedEndsAtTheDeviceItNames(t *testing.T) {
	splDeviceSplitAfterServerSplit(t, true, false)
}

func splDeviceSplitAfterServerSplit(t *testing.T, readWhileMerged, readBetween bool) {
	t.Helper()
	s := splStart(t, func(b *splAPI) (string, string) {
		return fmt.Sprintf(splSourceB3, "http://"+b.hostPort()+"/v1"), strings.TrimSuffix(impMapping("src_b", fmt.Sprintf(splFeedB, ""), splFeedSwitch), "}") + splLinksUplink + "}"
	})
	s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"))
	s.b.set("/servers", `{"asset_id":"b-1","uuid":"uuid-1","ip":"192.0.2.10","host":"h1.example.test","swm":"Gamma","sws":"SW-1"}`)
	s.b.set("/switches", `{"sw_id":"sw-1","mfr":"Gamma","sn":"SW-1","host":"","ip":"192.0.2.50"}`, `{"sw_id":"sw-2","mfr":"","sn":"","host":"sw2.example.test","ip":"192.0.2.50"}`)
	s.splRunClean(t, "src_a")
	s.splRunClean(t, "src_b")
	servers, switches := s.splServers(t), s.splList(t, "NetworkDevice")
	idS, idR, idOld, idNew := servers["a-1"], servers["b-1"], switches["sw-1"], switches["sw-2"]
	if idS == "" || idR == "" || idOld == "" || idNew == "" {
		t.Fatalf("the objects: %v %v", servers, switches)
	}
	s.splDecide(t, s.splCandidate(t, idS, idR), "same", idS)
	s.splApplied(t, "merge", 1)
	s.splDecide(t, s.splCandidate(t, idNew, idOld), "same", idNew)
	s.splAppliedOf(t, "NetworkDevice", "merge", 2)
	if readWhileMerged {
		s.splRunClean(t, "src_b", "source_conflict")
	}
	if got, want := s.splLinks(t, idS), "out UPLINKED_VIA "+idNew; got != want {
		t.Fatalf("after both merges the survivor has the links %q, wanted %q", got, want)
	}

	s.splRevert(t, idR)
	s.splApplied(t, "split", 1)
	if got, want := s.splLinks(t, idR), "out UPLINKED_VIA "+idNew; got != want {
		t.Errorf("after the split of the server its links are %q, wanted %q (the device is merged still)", got, want)
	}
	if readBetween {
		s.splRunClean(t, "src_b", "source_conflict")
	}
	s.splRevert(t, idOld)
	s.splAppliedOf(t, "NetworkDevice", "split", 2)
	// the link of the server ends at the device that holds the key it names after the next read of its record (the split marks the record, and the records of the devices);
	// until then it is at the device that held it
	if got := s.splLinks(t, idS); got != "" {
		t.Errorf("after the split of the device the server of src_a has the links %q, wanted none", got)
	}
	check := func(what string) {
		t.Helper()
		if got, want := s.splLinks(t, idR), "out UPLINKED_VIA "+idOld; got != want {
			t.Errorf("%s: the server of src_b has the links %q, wanted %q", what, got, want)
		}
		if got := s.splLinks(t, idS); got != "" {
			t.Errorf("%s: the server of src_a has the links %q, wanted none", what, got)
		}
		if got := s.splLinks(t, idNew); got != "" {
			t.Errorf("%s: the device that held the other has the links %q, wanted none", what, got)
		}
		if got, want := s.splLinks(t, idOld), "in UPLINKED_VIA "+idR; got != want {
			t.Errorf("%s: the device that was split out has the links %q, wanted %q", what, got, want)
		}
	}
	s.splRunClean(t, "src_b")
	check("after the read of src_b")
	s.splRunClean(t, "src_a")
	check("after the read of both")
	s.splRunClean(t, "src_b")
	check("after the second read of src_b")
}
