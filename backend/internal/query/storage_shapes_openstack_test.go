package query

import "testing"

// itOpenStack builds configuration K on the types of a hypervisor platform, with the choices that the model leaves:
//
//   - an instance is a VirtualMachine; a block volume is a VirtualDisk of the instance, backed by a Datastore that stands
//     for the volume service's backend; the backend stands on a pool of the storage system under it;
//
//   - the local ephemeral disk is a VirtualDisk on a local Datastore on a pool of a StorageArray that stands for the host
//     (a pool needs an array to run on) on the drives of the host's server;
//
//   - the compute service and the volume service are two VirtualizationManagers.
//
//     i1 (nc1): boot = ephemeral disk on local storage of srv1 ; i2 (nc1): boot volume on beCeph ; i3 (nc2): boot volume on beArr
//     beCeph <- cpool <- cpd {csd1 csd2 csd3, min_alive 2} ; beArr <- poolArr (array arrB, one HA pair) ; novaM manages hosts and instances, cinderM the backends
func itOpenStack(t *testing.T) *shape {
	s := newShape(t, "K")
	s.add("VirtualizationManager", "novaM", "")
	s.add("VirtualizationManager", "cinderM", "")
	s.add("ComputeCluster", "cc", "novaM", itFact("min_alive", int64(1)), itFact("mode", "ha_pool"))
	for _, n := range []string{"1", "2"} {
		s.add("PhysicalServer", "srv"+n, "")
		s.add("HypervisorHost", "nc"+n, "")
		s.link("RUNS_ON", "srv"+n, "nc"+n)
		s.link("MEMBER_OF", "cc", "nc"+n)
		s.link("MANAGED_BY", "novaM", "nc"+n)
	}
	itOpenStackLocal(s)
	itOpenStackBackends(s)
	itOpenStackInstances(s)
	for _, az := range []string{"az1", "az2"} {
		s.add("FailureDomain", az, "", itFact("domain_kind", "availability_zone"), itFact("scope", "region1"))
	}
	s.link("IN_FAILURE_DOMAIN", "az1", "srv1", "csrv1", "csrv2", "csrv3")
	s.link("IN_FAILURE_DOMAIN", "az2", "srv2", "arrB")
	return s
}

func itOpenStackLocal(s *shape) {
	s.add("StorageArray", "locArr", "", itFact("array_kind", "block"))
	s.add("Drive", "ld1", "")
	s.link("PART_OF", "srv1", "ld1")
	s.add("StoragePool", "locPool", "locArr")
	s.link("RUNS_ON", "locArr", "locPool")
	s.link("BACKED_BY", "ld1", "locPool")
	s.add("VirtualDatacenter", "vdc", "novaM")
	s.add("Datastore", "locDs", "vdc", itFact("datastore_kind", "local"))
	s.link("BACKED_BY", "locPool", "locDs")
}

func itOpenStackBackends(s *shape) {
	s.add("StorageArray", "ceph", "", itFact("array_kind", "sds_cluster"))
	daemons, _ := itNodesNamed(s, "c", 3, 0)
	s.group("RaidGroup", "cpd", "ceph", "replicated", 2, daemons...)
	s.add("StoragePool", "cpool", "ceph")
	s.link("RUNS_ON", "ceph", "cpool")
	s.link("BACKED_BY", "cpd", "cpool")
	s.add("StorageArray", "arrB", "", itFact("array_kind", "block"))
	s.addAll("ArrayController", "arrB", "bA", "bB")
	s.group("HaPair", "bha", "arrB", "active_active", 1, "bA", "bB")
	s.add("StoragePool", "poolArr", "arrB")
	s.link("RUNS_ON", "arrB", "poolArr")
	s.add("StorageVolume", "bvol", "bha")
	s.link("RUNS_ON", "bha", "bvol")
	s.link("BACKED_BY", "poolArr", "bvol")
	for _, b := range []string{"beCeph", "beArr"} {
		s.add("Datastore", b, "vdc")
		s.link("MANAGED_BY", "cinderM", b)
	}
	s.link("BACKED_BY", "cpool", "beCeph")
	s.link("BACKED_BY", "bvol", "beArr")
}

func itOpenStackInstances(s *shape) {
	for _, i := range []struct{ vm, host, disk, store string }{{"i1", "nc1", "vE", "locDs"}, {"i2", "nc1", "vV1", "beCeph"}, {"i3", "nc2", "vV2", "beArr"}} {
		s.add("VirtualMachine", i.vm, "")
		s.link("RUNS_ON", i.host, i.vm)
		s.link("MANAGED_BY", "novaM", i.vm)
		s.add("VirtualDisk", i.disk, i.vm)
		s.link("PART_OF", i.vm, i.disk)
		s.link("BACKED_BY", i.store, i.disk)
		s.link("BOOTS_FROM", i.disk, i.vm)
	}
}

// K: compute hosts, backends and the two control planes. The host with a local disk takes its instance down, and the
// instance on a volume only interrupted (it is rebuilt elsewhere), as in reality. Both backends pass their exposure
// up to the instances. The volume service lost leaves the instances alone and makes the backends unmanageable, but the
// volumes (disks) are not marked: a disk cannot be managed by a service in the model. A zone lost takes its instances.
func TestStorageShapeOpenStackInstancesAndVolumes(t *testing.T) {
	s := itOpenStack(t)
	s.mustLoad()
	s.run(
		q{name: "the compute host with a local disk", dead: []string{"srv1"},
			got: []string{"i1=down", "i2=interrupted", "i3=exposed_direct", "ld1=down", "locDs=down", "locPool=down", "nc1=down", "vE=down", "vV1=interrupted"}},
		q{name: "one node of the distributed backend", dead: []string{"csrv1"},
			got: []string{"beCeph=exposed_inherited", "cos1=down", "cpool=exposed_direct", "csd1=down", "i2=exposed_inherited", "vV1=exposed_inherited"}},
		q{name: "two nodes of the distributed backend", dead: []string{"csrv1", "csrv2"},
			got: []string{"beCeph=down", "cos1=down", "cos2=down", "cpd=down", "cpool=down", "csd1=down", "csd2=down", "i2=down", "vV1=down"}},
		q{name: "one controller of the array backend", dead: []string{"bA"}, got: []string{"beArr=exposed_inherited", "bvol=exposed_direct", "i3=exposed_inherited", "vV2=exposed_inherited"}},
		q{name: "the volume service", dead: []string{"cinderM"}, got: []string{"beArr=unmanageable", "beCeph=unmanageable"},
			real: []string{"beArr=unmanageable", "beCeph=unmanageable", "vV1=unmanageable", "vV2=unmanageable"}, gap: "b"},
		q{name: "the compute service", dead: []string{"novaM"}, got: []string{"i1=unmanageable", "i2=unmanageable", "i3=unmanageable", "nc1=unmanageable", "nc2=unmanageable"}},
		q{name: "one zone", site: []string{"az1"},
			got: []string{"beCeph=down", "cos1=down", "cos2=down", "cos3=down", "cpd=down", "cpool=down", "csd1=down", "csd2=down", "csd3=down", "csrv1=down", "csrv2=down", "csrv3=down", "i1=down", "i2=down", "i3=exposed_direct",
				"ld1=down", "locDs=down", "locPool=down", "nc1=down", "srv1=down", "vE=down", "vV1=down"}},
	)
}

// K: the other services of the platform: files, objects, images. None of them can be said to have a control plane or
// a place in the instance's dependency.
func TestStorageShapeOpenStackOtherServices(t *testing.T) {
	s := itOpenStack(t)
	s.checkBindings(
		bound{link: "MANAGED_BY", from: "FileShare", to: "VirtualizationManager", gap: "b", why: "a share of the file service has no control plane"},
		bound{link: "MANAGED_BY", from: "ObjectStore", to: "VirtualizationManager", gap: "b", why: "an object service has no control plane"},
		bound{link: "BACKED_BY", from: "VmTemplate", to: "ObjectStore", gap: "b", why: "an image is not tied to the store that holds it"},
		bound{link: "BACKED_BY", from: "VirtualDisk", to: "FileShare", gap: "b", why: "an instance disk on a share goes through a datastore only"},
		bound{link: "BACKED_BY", from: "Datastore", to: "FileShare", allowed: true},
		bound{link: "RUNS_ON", from: "VirtualizationManager", to: "OperatingSystem", allowed: true},
		bound{link: "IN_FAILURE_DOMAIN", from: "Datastore", to: "FailureDomain", allowed: true},
	)
}
