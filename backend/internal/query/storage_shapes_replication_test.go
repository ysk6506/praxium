package query

import "testing"

// itTwoSites builds configuration I in its two forms: two arrays in two sites, each with a controller, a pool and a
// volume, a mediator in a third site, and a VM on a datastore on the volumes.
//
//	form "aa": the datastore stands on both volumes (an active-active pair), and a ReplicationGroup holds the two volumes
//	form "ha": the volume runs on a group of three that holds one controller of each array and the mediator (majority)
//	form "hapool": the same, and the volume is also backed by the pool of the first array
func itTwoSites(t *testing.T, form string) *shape {
	s := newShape(t, "I-"+form)
	for _, n := range []string{"1", "2"} {
		s.add("Site", "site"+n, "")
		s.add("StorageArray", "arr"+n, "", itFact("array_kind", "block"))
		s.link("LOCATED_IN", "site"+n, "arr"+n)
		s.add("ArrayController", "c"+n, "arr"+n)
		s.link("PART_OF", "arr"+n, "c"+n)
		s.add("StoragePool", "pool"+n, "arr"+n)
		s.link("RUNS_ON", "arr"+n, "pool"+n)
	}
	s.add("PhysicalServer", "srvM", "")
	s.add("OperatingSystem", "osM", "")
	s.link("RUNS_ON", "srvM", "osM")
	s.add("SoftwareInstance", "mediator", "osM")
	s.link("RUNS_ON", "osM", "mediator")
	s.add("VirtualizationManager", "vmgr", "")
	s.add("VirtualDatacenter", "vdc", "vmgr")
	s.add("Datastore", "ds", "vdc")
	s.add("VirtualMachine", "vm", "")
	s.link("HOMED_ON", "ds", "vm")
	if form == "aa" {
		itTwoSitesActiveActive(s)
	} else {
		itTwoSitesGroupOfThree(s, form == "hapool")
	}
	return s
}

func itTwoSitesActiveActive(s *shape) {
	for _, n := range []string{"1", "2"} {
		s.add("StorageVolume", "v"+n, "arr"+n)
		s.link("RUNS_ON", "arr"+n, "v"+n)
		s.link("BACKED_BY", "pool"+n, "v"+n)
		s.link("BACKED_BY", "v"+n, "ds")
	}
	s.group("ReplicationGroup", "pair", "arr1", "replicated", 1, "v1", "v2")
}

func itTwoSitesGroupOfThree(s *shape, withPool bool) {
	s.group("HaPair", "trio", "arr1", "quorum", 2, "c1", "c2", "mediator")
	s.add("StorageVolume", "v1", "trio")
	s.link("RUNS_ON", "trio", "v1")
	if withPool {
		s.link("BACKED_BY", "pool1", "v1")
	}
	s.link("BACKED_BY", "v1", "ds")
}

// I: an active-active pair written as a datastore on two volumes. The datastore needs both, so one site lost takes
// the datastore and the VM down, where a real pair keeps serving from the other site. The group that holds the two
// volumes is not depended on by anything the datastore can say.
func TestStorageShapeReplicationActiveActiveVolumes(t *testing.T) {
	s := itTwoSites(t, "aa")
	s.mustLoad()
	s.run(q{name: "one site", site: []string{"site1"},
		got:  []string{"arr1=down", "c1=down", "ds=down", "pool1=down", "v1=down", "vm=down"},
		real: []string{"arr1=down", "c1=down", "pool1=down", "v1=down", "pair=exposed_direct", "ds=exposed_inherited", "vm=exposed_inherited"}, gap: "b"})
	s.checkBindings(
		bound{link: "BACKED_BY", from: "Datastore", to: "ReplicationGroup", gap: "b", why: "a datastore cannot stand on a pair of volumes"},
		bound{link: "REALIZED_BY", from: "ApplicationService", to: "ReplicationGroup", allowed: true},
		bound{link: "REPLICATES_TO", from: "StorageVolume", to: "StorageVolume", allowed: true},
	)
}

// I: the same pair written as a group of three that holds one controller of each array and a mediator, with the volume
// running on the group. A site lost, or the mediator lost, leaves the volume exposed; a site and the mediator, down.
// This follows the real behaviour for the loss of controllers and of the mediator, but the pools are not in the answer:
// the loss of the pool that holds the surviving copy changes nothing.
func TestStorageShapeReplicationGroupOfThree(t *testing.T) {
	s := itTwoSites(t, "ha")
	s.mustLoad()
	s.run(
		q{name: "one site", site: []string{"site1"}, got: []string{"arr1=down", "c1=down", "ds=exposed_inherited", "pool1=down", "v1=exposed_direct", "vm=exposed_inherited"}},
		q{name: "the mediator", dead: []string{"srvM"}, got: []string{"ds=exposed_inherited", "mediator=down", "osM=down", "v1=exposed_direct", "vm=exposed_inherited"}},
		q{name: "one site and the mediator", site: []string{"site2"}, dead: []string{"srvM"},
			got: []string{"arr2=down", "c2=down", "ds=down", "mediator=down", "osM=down", "pool2=down", "trio=down", "v1=down", "vm=down"}},
		q{name: "the pool of the surviving side", dead: []string{"pool2"}, got: []string{},
			real: []string{"ds=exposed_inherited", "v1=exposed_direct", "vm=exposed_inherited"}, gap: "b"},
	)
}

// I: the group of three with the volume also backed by the pool of the first array. One site lost takes the volume down,
// because the pool is gone with the site, where the real pair serves from the other copy. A volume stands on one pool.
func TestStorageShapeReplicationGroupOfThreeWithThePoolOfOneSide(t *testing.T) {
	s := itTwoSites(t, "hapool")
	s.mustLoad()
	s.run(q{name: "one site", site: []string{"site1"},
		got:  []string{"arr1=down", "c1=down", "ds=down", "pool1=down", "v1=down", "vm=down"},
		real: []string{"arr1=down", "c1=down", "ds=exposed_inherited", "pool1=down", "v1=exposed_direct", "vm=exposed_inherited"}, gap: "b"})
}

// H: a layer that virtualizes the arrays behind it, and a parallel file system. The virtualizer is an array of its own
// whose pool stands on volumes of the arrays behind it; the model has no such link (a pool stands on RAID groups or
// drives only), so the shape is refused. The parallel file system is written like the scale-out file system of
// configuration C: servers that serve disks as a group, a file system on the group, a quorum of nodes as a hard part.
func TestStorageShapeVirtualizerIsRefused(t *testing.T) {
	s := newShape(t, "H")
	s.add("StorageArray", "svc", "", itFact("array_kind", "block"))
	s.add("StorageArray", "back", "", itFact("array_kind", "block"))
	s.add("StorageVolume", "mdisk", "back")
	s.add("StoragePool", "vpool", "svc")
	s.link("BACKED_BY", "mdisk", "vpool")
	s.mustRefuse("no binding")
	s.checkBindings(
		bound{link: "BACKED_BY", from: "StoragePool", to: "StorageVolume", gap: "b", why: "the pool of a virtualizer stands on volumes of another array"},
		bound{link: "BACKED_BY", from: "StorageVolume", to: "StorageVolume", gap: "b", why: "a volume of a virtualizer stands on a volume behind it"},
		bound{link: "BACKED_BY", from: "StoragePool", to: "RaidGroup", allowed: true},
		bound{link: "BACKED_BY", from: "StoragePool", to: "Drive", allowed: true},
	)
}

// H: a parallel file system with a quorum of nodes and servers of disks. One server lost leaves it exposed, the quorum
// lost takes it down.
func TestStorageShapeParallelFileSystem(t *testing.T) {
	s := newShape(t, "H-pfs")
	s.add("StorageArray", "gpfs", "", itFact("array_kind", "file"))
	daemons, _ := itNodes(s, 4, 0)
	s.group("HaPair", "nsd", "gpfs", "n_plus_k", 3, daemons...)
	s.add("SoftwareInstance", "q1", "os1")
	s.add("SoftwareInstance", "q2", "os2")
	s.add("SoftwareInstance", "q3", "os3")
	s.link("RUNS_ON", "os1", "q1")
	s.link("RUNS_ON", "os2", "q2")
	s.link("RUNS_ON", "os3", "q3")
	s.group("QuorumGroup", "quorum", "gpfs", "quorum", 2, "q1", "q2", "q3")
	s.link("PART_OF", "gpfs", "nsd", "quorum")
	s.add("FileSystem", "pfs", "nsd", itFact("fs_kind", "parallel"))
	s.link("RUNS_ON", "nsd", "pfs")
	s.mustLoad()
	s.run(
		q{name: "one server", dead: []string{"srv4"}, got: []string{"os4=down", "pfs=exposed_direct", "sd4=down"}},
		q{name: "two servers with quorum nodes", dead: []string{"srv1", "srv2"},
			got: []string{"gpfs=down", "nsd=down", "os1=down", "os2=down", "pfs=down", "q1=down", "q2=down", "quorum=down", "sd1=down", "sd2=down"}},
	)
}
