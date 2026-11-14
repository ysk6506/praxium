package query

import "testing"

// itObjectStore builds configuration F: six nodes with erasure coding 4+2 (the group of node daemons needs four), an
// object store that runs on the group, a bucket, two S3 gateways on the first two nodes, and in front of them a
// load balancer (a virtual server and a pool of two members) and the endpoint that clients use.
func itObjectStore(t *testing.T) *shape {
	s := newShape(t, "F")
	s.add("StorageArray", "s3cl", "", itFact("array_kind", "object"))
	daemons, _ := itNodes(s, 6, 0)
	s.group("HaPair", "nodes", "s3cl", "n_plus_k", 4, daemons...)
	s.link("PART_OF", "s3cl", "nodes")
	s.addKeyed("ObjectStore", "s3", "endpoint", itFact("api", "s3"))
	s.link("RUNS_ON", "nodes", "s3")
	s.add("ObjectBucket", "bucket1", "s3")
	s.link("PART_OF", "s3", "bucket1")
	s.add("SoftwareInstance", "gw1", "os1")
	s.add("SoftwareInstance", "gw2", "os2")
	s.link("RUNS_ON", "os1", "gw1")
	s.link("RUNS_ON", "os2", "gw2")
	s.add("PhysicalServer", "srvLB", "")
	s.add("OperatingSystem", "osLB", "")
	s.link("RUNS_ON", "srvLB", "osLB")
	s.add("SoftwareInstance", "lbsw", "osLB")
	s.link("RUNS_ON", "osLB", "lbsw")
	s.add("LbVirtualServer", "lbvs", "lbsw")
	s.link("RUNS_ON", "lbsw", "lbvs")
	s.group("LbPool", "lbp", "lbvs", "load_shared", 1)
	for _, m := range []struct{ member, gw string }{{"mem1", "gw1"}, {"mem2", "gw2"}} {
		s.add("LbPoolMember", m.member, "lbp", itFact("member_address", m.gw), itFact("member_port", int64(443)))
		s.link("MEMBER_OF", "lbp", m.member)
		s.link("FORWARDS_TO", m.gw, m.member)
	}
	s.link("FORWARDS_TO", "lbp", "lbvs")
	s.add("Endpoint", "ep", "")
	s.link("REALIZED_BY", "lbvs", "ep")
	return s
}

// F: nodes, gateways and the balancer. Two nodes lost leave the store exposed, but the bucket (a part of the store)
// is not told (the same gap as the export of a file system). Three nodes lost take the store and the bucket down while
// the endpoint stays up, because nothing links the endpoint to the store: the endpoint depends on the balancer and the
// gateways, the gateways do not depend on the store.
func TestStorageShapeObjectStoreNodesAndGateways(t *testing.T) {
	s := itObjectStore(t)
	s.mustLoad()
	s.run(
		q{name: "one node without a gateway", dead: []string{"srv4"}, got: []string{"os4=down", "s3=degraded", "sd4=down"}},
		q{name: "one node with a gateway", dead: []string{"srv1"}, got: []string{"ep=exposed_inherited", "gw1=down", "lbvs=exposed_direct", "mem1=down", "os1=down", "s3=degraded", "sd1=down"}},
		q{name: "two nodes with the gateways", dead: []string{"srv1", "srv2"},
			got:  []string{"ep=down", "gw1=down", "gw2=down", "lbp=down", "lbvs=down", "mem1=down", "mem2=down", "os1=down", "os2=down", "s3=exposed_direct", "sd1=down", "sd2=down"},
			real: []string{"bucket1=exposed_inherited", "ep=down", "gw1=down", "gw2=down", "lbp=down", "lbvs=down", "mem1=down", "mem2=down", "os1=down", "os2=down", "s3=exposed_direct", "sd1=down", "sd2=down"}, gap: "c"},
		q{name: "three nodes without a gateway", dead: []string{"srv3", "srv4", "srv5"},
			got:  []string{"bucket1=down", "nodes=down", "os3=down", "os4=down", "os5=down", "s3=down", "s3cl=down", "sd3=down", "sd4=down", "sd5=down"},
			real: []string{"bucket1=down", "ep=down", "nodes=down", "os3=down", "os4=down", "os5=down", "s3=down", "s3cl=down", "sd3=down", "sd4=down", "sd5=down"}, gap: "b"},
		q{name: "the balancer", dead: []string{"lbsw"}, got: []string{"ep=down", "lbvs=down"}},
	)
}

// F: links the object store would need and the model does not have.
func TestStorageShapeObjectStoreBindings(t *testing.T) {
	s := itObjectStore(t)
	s.checkBindings(
		bound{link: "REALIZED_BY", from: "Endpoint", to: "ObjectStore", gap: "b", why: "an endpoint cannot say which store it serves"},
		bound{link: "RUNS_ON", from: "SoftwareInstance", to: "HaPair", gap: "b", why: "a gateway daemon cannot run on a group of nodes"},
		bound{link: "STORES_DATA_ON", from: "SoftwareInstance", to: "ObjectStore", gap: "b", why: "a gateway daemon cannot be said to store data on a store"},
		bound{link: "FORWARDS_TO", from: "LbPoolMember", to: "SoftwareInstance", allowed: true},
		bound{link: "BACKED_BY", from: "ObjectStore", to: "StoragePool", allowed: true},
	)
}

// itCeph builds configuration G: one cluster that gives blocks, files and objects. Six hosts, each with two storage
// daemons (a daemon joins one group, so one per device class: "sd" for the replicated pool on hard disks, "ssd" for the
// erasure-coded pool on flash); three monitors in a quorum group the cluster needs (a hard part of it); two pools,
// and on them a block volume, a file system and an object store. Each pool tolerates one host (min_alive 5 of 6).
func itCeph(t *testing.T, loose bool) *shape {
	s := newShape(t, "G")
	s.loose = loose
	s.add("StorageArray", "ceph", "", itFact("array_kind", "unified"))
	daemons, _ := itNodes(s, 6, 0)
	var flash []string
	for _, i := range []string{"1", "2", "3", "4", "5", "6"} {
		s.add("SoftwareInstance", "ssd"+i, "os"+i)
		s.link("RUNS_ON", "os"+i, "ssd"+i)
		flash = append(flash, "ssd"+i)
	}
	for _, m := range []string{"mon1", "mon2", "mon3"} {
		s.add("SoftwareInstance", m, "os"+m[3:])
		s.link("RUNS_ON", "os"+m[3:], m)
	}
	s.group("QuorumGroup", "monq", "ceph", "quorum", 2, "mon1", "mon2", "mon3")
	s.link("PART_OF", "ceph", "monq")
	s.group("RaidGroup", "repg", "ceph", "replicated", 5, daemons...)
	s.group("RaidGroup", "ecg", "ceph", "raid_parity", 5, flash...)
	s.groupOf("ceph", "repg", "ecg")
	s.addAll("StoragePool", "ceph", "poolRep", "poolEc")
	s.link("RUNS_ON", "ceph", "poolRep", "poolEc")
	s.link("BACKED_BY", "repg", "poolRep")
	s.link("BACKED_BY", "ecg", "poolEc")
	s.add("StorageVolume", "rbd1", "ceph")
	s.add("FileSystem", "cephfs", "ceph", itFact("fs_kind", "distributed"))
	s.addKeyed("ObjectStore", "rgw", "endpoint", itFact("api", "s3"))
	s.link("RUNS_ON", "ceph", "rbd1", "cephfs", "rgw")
	s.link("BACKED_BY", "poolRep", "rbd1")
	s.link("BACKED_BY", "poolEc", "cephfs", "rgw")
	for _, r := range []string{"rackA", "rackB"} {
		s.add("FailureDomain", r, "", itFact("domain_kind", "custom"), itFact("scope", "rack"))
	}
	s.link("IN_FAILURE_DOMAIN", "rackA", "srv1", "srv2", "srv3")
	s.link("IN_FAILURE_DOMAIN", "rackB", "srv4", "srv5", "srv6")
	return s
}

// G: monitors, hosts, device classes and racks. One monitor lost leaves the quorum with no room, and nothing is
// exposed: the quorum is a part the cluster needs, and exposure does not pass from a part to its whole's users. Two
// hosts without monitors lost take both pools down (one pool partly, in reality) and the cluster with them. The flash
// daemons of two hosts take the erasure-coded pool down and with it the whole cluster, the replicated pool and its
// block volume included, which a real cluster survives: every group is a hard part of the cluster.
func TestStorageShapeCephMonitorsHostsAndRacks(t *testing.T) {
	s := itCeph(t, false)
	s.mustLoad()
	down := []string{"ceph=down", "cephfs=down", "ecg=down", "poolEc=down", "poolRep=down", "rbd1=down", "repg=down", "rgw=down"}
	s.run(
		q{name: "one monitor", dead: []string{"mon1"}, got: []string{},
			real: []string{"ceph=exposed_direct", "cephfs=exposed_inherited", "poolEc=exposed_inherited", "poolRep=exposed_inherited", "rbd1=exposed_inherited", "rgw=exposed_inherited"}, gap: "c"},
		q{name: "two monitors", dead: []string{"mon1", "mon2"}, got: append([]string{"monq=down"}, down...)},
		q{name: "one host", dead: []string{"srv1"},
			got: []string{"cephfs=exposed_inherited", "mon1=down", "os1=down", "poolEc=exposed_direct", "poolRep=exposed_direct", "rbd1=exposed_inherited", "rgw=exposed_inherited", "sd1=down", "ssd1=down"}},
		q{name: "two hosts without monitors", dead: []string{"srv4", "srv5"},
			got:  []string{"ceph=down", "cephfs=down", "ecg=down", "monq=down", "os4=down", "os5=down", "poolEc=down", "poolRep=down", "rbd1=down", "repg=down", "rgw=down", "sd4=down", "sd5=down", "ssd4=down", "ssd5=down"},
			real: []string{"cephfs=down", "ecg=down", "os4=down", "os5=down", "poolEc=down", "poolRep=unknown", "rbd1=unknown", "rgw=down", "sd4=down", "sd5=down", "ssd4=down", "ssd5=down"}, gap: "c"},
		q{name: "the flash daemons of two hosts", dead: []string{"ssd4", "ssd5"},
			got:  []string{"ceph=down", "cephfs=down", "ecg=down", "monq=down", "poolEc=down", "poolRep=down", "rbd1=down", "repg=down", "rgw=down"},
			real: []string{"cephfs=down", "ecg=down", "poolEc=down", "rgw=down"}, gap: "b"},
		q{name: "one rack", site: []string{"rackA"},
			got: []string{"ceph=down", "cephfs=down", "ecg=down", "mon1=down", "mon2=down", "mon3=down", "monq=down", "os1=down", "os2=down", "os3=down", "poolEc=down", "poolRep=down", "rbd1=down", "repg=down", "rgw=down", "sd1=down", "sd2=down", "sd3=down", "srv1=down", "srv2=down", "srv3=down", "ssd1=down", "ssd2=down", "ssd3=down"}},
	)
}

// G, loose: the pool groups are not linked as parts of the cluster, the monitor quorum still is. Then the flash
// daemons of two hosts take down the erasure-coded pool and what stands on it, and the block volume stays up.
func TestStorageShapeCephOneDeviceClassLostWithLooseGroups(t *testing.T) {
	s := itCeph(t, true)
	s.cfg = "G-loose"
	s.mustLoad()
	s.run(q{name: "the flash daemons of two hosts", dead: []string{"ssd4", "ssd5"}, got: []string{"cephfs=down", "ecg=down", "poolEc=down", "rgw=down"}})
}
