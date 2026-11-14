package query

import "testing"

// itNasCluster builds configuration B: a clustered NAS of two HA pairs. Each pair owns an aggregate (a pool on a RAID
// group), a file system on it with an NFS export, and a logical interface (an address) on a port of each node.
// An NFS datastore stands on the export of the first file system and one VM lives on the datastore.
//
//	cl (StorageArray, unified) <- n1 n2 n3 n4 (ArrayController, PART_OF) ; ha1 {n1 n2} ha2 {n3 n4} (HaPair, PART_OF cl)
//	aggr1 (StoragePool, RUNS_ON cl) <- rgA {a1..a4, min_alive 2} ; aggr2 <- rgB {b1..b4}
//	fs1 (RUNS_ON ha1, BACKED_BY aggr1) <- share1 (PART_OF) <- nfsds <- vm ; fs2 (RUNS_ON ha2, BACKED_BY aggr2)
//	lif1 (IpAddress) ASSIGNED_TO ifN1 (port of n1) and ifN2 (port of n2)
func itNasCluster(t *testing.T) *shape {
	s := newShape(t, "B")
	s.add("StorageArray", "cl", "", itFact("array_kind", "unified"))
	s.addAll("ArrayController", "cl", "n1", "n2", "n3", "n4")
	s.link("PART_OF", "cl", "n1", "n2", "n3", "n4")
	s.group("HaPair", "ha1", "cl", "active_active", 1, "n1", "n2")
	s.group("HaPair", "ha2", "cl", "active_active", 1, "n3", "n4")
	s.link("PART_OF", "cl", "ha1", "ha2")
	for i, g := range []string{"rgA", "rgB"} {
		var ds []string
		for _, d := range []string{"1", "2", "3", "4"} {
			ds = append(ds, string(rune('a'+i))+d)
		}
		s.addAll("Drive", "", ds...)
		s.group("RaidGroup", g, "cl", "raid_parity", 2, ds...)
		s.link("PART_OF", "cl", g)
	}
	s.addAll("StoragePool", "cl", "aggr1", "aggr2")
	s.link("RUNS_ON", "cl", "aggr1", "aggr2")
	s.link("BACKED_BY", "rgA", "aggr1")
	s.link("BACKED_BY", "rgB", "aggr2")
	s.add("FileSystem", "fs1", "ha1", itFact("fs_kind", "nas"))
	s.add("FileSystem", "fs2", "ha2", itFact("fs_kind", "nas"))
	s.link("RUNS_ON", "ha1", "fs1")
	s.link("RUNS_ON", "ha2", "fs2")
	s.link("BACKED_BY", "aggr1", "fs1")
	s.link("BACKED_BY", "aggr2", "fs2")
	s.add("FileShare", "share1", "fs1", itFact("export_path", "/fs1"), itFact("protocol", "nfs"))
	s.link("PART_OF", "fs1", "share1")
	s.add("VirtualizationManager", "vmgr", "")
	s.add("VirtualDatacenter", "vdc", "vmgr")
	s.add("Datastore", "nfsds", "vdc", itFact("datastore_kind", "nfs"))
	s.link("BACKED_BY", "share1", "nfsds")
	s.add("VirtualMachine", "vm1", "")
	s.link("HOMED_ON", "nfsds", "vm1")
	s.add("Interface", "ifN1", "n1")
	s.add("Interface", "ifN2", "n2")
	s.link("PART_OF", "n1", "ifN1")
	s.link("PART_OF", "n2", "ifN2")
	s.add("IpAddress", "lif1", "n1", itFact("address", "192.0.2.10"))
	s.link("ASSIGNED_TO", "ifN1", "lif1")
	s.link("ASSIGNED_TO", "ifN2", "lif1")
	return s
}

// B: nodes of the pairs. One node of a pair leaves the file system exposed, but the export, the datastore and the
// VM are not told: the export is a PART_OF the file system, and exposure does not pass from a whole to its parts.
// The address (a logical interface) is down when either node is down, with the node that owns it or with the partner:
// two runs_on edges are both required, and nothing says that the address moves to the partner.
func TestStorageShapeNasClusterNodes(t *testing.T) {
	s := itNasCluster(t)
	s.mustLoad()
	s.run(
		q{name: "one node", dead: []string{"n1"}, got: []string{"fs1=exposed_direct", "ifN1=down", "lif1=down"},
			real: []string{"fs1=exposed_direct", "ifN1=down", "lif1=interrupted", "nfsds=exposed_inherited", "share1=exposed_inherited", "vm1=exposed_inherited"}, gap: "c"},
		q{name: "the partner node", dead: []string{"n2"}, got: []string{"fs1=exposed_direct", "ifN2=down", "lif1=down"},
			real: []string{"fs1=exposed_direct", "ifN2=down", "nfsds=exposed_inherited", "share1=exposed_inherited", "vm1=exposed_inherited"}, gap: "c"},
	)
}

// B: both nodes of one pair take the whole cluster down, including the other pair, because the pair is a part the
// array needs (hard) and the array is the cluster. Reality: the other pair, its aggregate and file system stay up.
func TestStorageShapeNasClusterOnePairLost(t *testing.T) {
	s := itNasCluster(t)
	s.mustLoad()
	s.run(q{name: "both nodes of one pair", dead: []string{"n1", "n2"},
		got:  []string{"aggr1=down", "aggr2=down", "cl=down", "fs1=down", "fs2=down", "ha1=down", "ha2=down", "ifN1=down", "ifN2=down", "lif1=down", "n3=down", "n4=down", "nfsds=down", "rgA=down", "rgB=down", "share1=down", "vm1=down"},
		real: []string{"aggr1=down", "fs1=down", "ha1=down", "ifN1=down", "ifN2=down", "lif1=down", "nfsds=down", "share1=down", "vm1=down"}, gap: "b"})
}

// B: what the binding of a file system, a pool and an address would have to say for the takeover of a pair.
func TestStorageShapeNasClusterBindingsForTakeover(t *testing.T) {
	s := itNasCluster(t)
	s.checkFailover("RUNS_ON", "FileSystem", "ArrayController")
	s.checkFailover("RUNS_ON", "FileSystem", "HaPair")
	s.checkFailover("ASSIGNED_TO", "IpAddress", "Interface")
	s.checkFailover("RUNS_ON", "VirtualMachine", "HypervisorHost", "ot.compute_cluster")
	s.checkBindings(
		bound{link: "RUNS_ON", from: "StoragePool", to: "HaPair", gap: "b", why: "an aggregate runs on its pair, but a pool runs on the array only"},
		bound{link: "RUNS_ON", from: "StoragePool", to: "ArrayController", gap: "b", why: "an aggregate is owned by one node, but a pool runs on the array only"},
		bound{link: "REALIZED_BY", from: "FileShare", to: "IpAddress", gap: "b", why: "an export is reached through an address, and nothing says so"},
		bound{link: "MEMBER_OF", from: "ArrayController", to: "QuorumGroup", gap: "b", why: "the cluster quorum of nodes has no group to live in"},
		bound{link: "MEMBER_OF", from: "HaPair", to: "RedundancyGroup", gap: "b", why: "a pair cannot be a member of a cluster group"},
	)
}

// B (alternative): each HA pair is an array of its own; the cluster is only a name. Then one pair that is lost takes
// down what it owns and nothing else. The array for each pair is the representation to recommend until a pair can
// be a part of a cluster that does not need it.
func TestStorageShapeNasClusterEachPairAsItsOwnArray(t *testing.T) {
	s := newShape(t, "B-alt")
	for _, p := range []string{"1", "2"} {
		arr, ha, rg, aggr, fs := "arr"+p, "ha"+p, "rg"+p, "aggr"+p, "fs"+p
		a, b := "n"+p+"a", "n"+p+"b"
		s.add("StorageArray", arr, "", itFact("array_kind", "file"))
		s.addAll("ArrayController", arr, a, b)
		s.link("PART_OF", arr, a, b)
		s.group("HaPair", ha, arr, "active_active", 1, a, b)
		s.link("PART_OF", arr, ha)
		ds := []string{"d" + p + "1", "d" + p + "2", "d" + p + "3", "d" + p + "4"}
		s.addAll("Drive", "", ds...)
		s.group("RaidGroup", rg, arr, "raid_parity", 2, ds...)
		s.link("PART_OF", arr, rg)
		s.add("StoragePool", aggr, arr)
		s.link("RUNS_ON", arr, aggr)
		s.link("BACKED_BY", rg, aggr)
		s.add("FileSystem", fs, ha)
		s.link("RUNS_ON", ha, fs)
		s.link("BACKED_BY", aggr, fs)
	}
	s.mustLoad()
	s.run(
		q{name: "one node", dead: []string{"n1a"}, got: []string{"fs1=exposed_direct"}},
		q{name: "both nodes of one pair", dead: []string{"n1a", "n1b"},
			got: []string{"aggr1=down", "arr1=down", "fs1=down", "ha1=down", "rg1=down"}},
	)
}
