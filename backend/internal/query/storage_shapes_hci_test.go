package query

import "testing"

// itStretched adds the sites of a stretched cluster to the hyperconverged graph: servers 1 and 2 are in site A,
// 3 and 4 in site B, and server 5 holds the witness (its daemon is the fifth member of the group). The group needs
// three of five members, which is the count of the vote.
func itStretched(t *testing.T) *shape {
	s := itSdsHci(t, 3, false)
	s.cfg = "E"
	for _, site := range []string{"siteA", "siteB", "siteW"} {
		s.add("FailureDomain", site, "", itFact("domain_kind", "availability_zone"), itFact("scope", "stretched"))
	}
	s.link("IN_FAILURE_DOMAIN", "siteA", "srv1", "srv2")
	s.link("IN_FAILURE_DOMAIN", "siteB", "srv3", "srv4")
	s.link("IN_FAILURE_DOMAIN", "siteW", "srv5")
	return s
}

// E: stretched hyperconverged cluster with a witness. A site is lost, and the vote still holds with no room left:
// exposed, as it should be. The witness alone is lost: the group still has a spare, but the real cluster cannot
// take a site now (the witness is the tie), so the answer "degraded" is too mild. A site and the witness: down.
func TestStorageShapeHciStretchedSites(t *testing.T) {
	s := itStretched(t)
	s.mustLoad()
	s.run(
		q{name: "one host", dead: []string{"srv1"}, got: []string{"d1_1=down", "d1_2=down", "h1=down", "os1=down", "pool=degraded", "sd1=down", "vm1=interrupted", "vm2=degraded"}},
		q{name: "site A", site: []string{"siteA"},
			got: []string{"d1_1=down", "d1_2=down", "d2_1=down", "d2_2=down", "h1=down", "h2=down", "hciDs=exposed_inherited", "os1=down", "os2=down", "pool=exposed_direct", "sd1=down", "sd2=down", "srv1=down", "srv2=down", "vm1=interrupted", "vm2=exposed_direct", "vol=exposed_inherited"}},
		q{name: "the witness", dead: []string{"srv5"}, got: []string{"d5_1=down", "d5_2=down", "h5=down", "os5=down", "pool=degraded", "sd5=down", "vm1=degraded", "vm2=degraded"},
			real: []string{"d5_1=down", "d5_2=down", "h5=down", "hciDs=exposed_inherited", "os5=down", "pool=exposed_direct", "sd5=down", "vm1=exposed_inherited", "vm2=exposed_inherited", "vol=exposed_inherited"}, gap: "c"},
		q{name: "site A and the witness", site: []string{"siteA"}, dead: []string{"srv5"},
			got: []string{"cc=down", "d1_1=down", "d1_2=down", "d2_1=down", "d2_2=down", "d5_1=down", "d5_2=down", "h1=down", "h2=down", "h5=down", "hciDs=down", "os1=down", "os2=down", "os5=down", "pd=down", "pool=down", "sd1=down", "sd2=down", "sd5=down", "sds=down", "srv1=down", "srv2=down", "vm1=down", "vm2=down", "vol=down"}},
	)
}

// E: tolerance per object. One group has one min_alive, so objects with a different number of tolerated failures need a
// group each: a second set of daemon objects on the same servers (a daemon joins only one group), a second pool and a
// second datastore. With that, two servers lost take the datastore of the one-failure policy down and leave the datastore
// of the two-failure policy exposed, which is the real answer; but the second daemon per server is not a thing that exists.
// The groups are not linked as parts of the array (loose): the binding says the array needs every part (hard), so one lost
// group would take the other down with the array.
func TestStorageShapeHciToleranceByPolicy(t *testing.T) {
	s := itSdsHci(t, 4, true)
	s.cfg = "E-policy"
	var proxies []string
	for _, i := range []string{"1", "2", "3", "4", "5"} {
		s.add("SoftwareInstance", "sdb"+i, "os"+i)
		s.link("RUNS_ON", "os"+i, "sdb"+i)
		proxies = append(proxies, "sdb"+i)
	}
	s.group("RaidGroup", "pdB", "sds", "replicated", 3, proxies...)
	s.groupOf("sds", "pdB")
	s.add("StoragePool", "poolB", "sds")
	s.link("RUNS_ON", "sds", "poolB")
	s.link("BACKED_BY", "pdB", "poolB")
	s.add("Datastore", "dsFtt2", "vdc", itFact("datastore_kind", "hci"))
	s.link("BACKED_BY", "poolB", "dsFtt2")
	s.add("VirtualMachine", "vm3", "")
	s.link("RUNS_ON", "h5", "vm3")
	s.link("HOMED_ON", "dsFtt2", "vm3")
	s.mustLoad()
	s.run(q{name: "two servers", dead: []string{"srv1", "srv2"},
		got: []string{"d1_1=down", "d1_2=down", "d2_1=down", "d2_2=down", "dsFtt2=exposed_inherited", "h1=down", "h2=down", "hciDs=down", "os1=down", "os2=down", "pd=down", "pool=down", "poolB=exposed_direct",
			"sd1=down", "sd2=down", "sdb1=down", "sdb2=down", "vm1=down", "vm2=down", "vm3=exposed_direct", "vol=down"}})
}
