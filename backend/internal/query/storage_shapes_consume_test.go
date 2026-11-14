package query

import "testing"

// itVmware builds configuration J: one array (an HA pair, a pool, two LUNs, a file system and an NFS export), the
// management server, two hosts in a cluster, a datastore made of two LUNs (two extents), an NFS datastore and a datastore
// of its own for data disks, and two VMs.
//
//	vmfs1 <- lunA, lunB (extents) ; nfs1 <- share ; vmfs2 <- lunC
//	vmA on host1: boot disk vdA on vmfs1 (BOOTS_FROM), home vmfs1 (HOMED_ON), data disk vdD on vmfs2
//	vmB on host2: disk vdB on nfs1, home nfs1
func itVmware(t *testing.T) *shape {
	s := newShape(t, "J")
	s.add("StorageArray", "arr", "", itFact("array_kind", "unified"))
	s.addAll("ArrayController", "arr", "ctlA", "ctlB")
	s.link("PART_OF", "arr", "ctlA", "ctlB")
	s.group("HaPair", "ha", "arr", "active_active", 1, "ctlA", "ctlB")
	s.add("StoragePool", "pool", "arr")
	s.link("RUNS_ON", "arr", "pool")
	for _, v := range []string{"lunA", "lunB", "lunC"} {
		s.add("StorageVolume", v, "ha")
		s.link("RUNS_ON", "ha", v)
		s.link("BACKED_BY", "pool", v)
	}
	s.add("FileSystem", "fs", "ha", itFact("fs_kind", "nas"))
	s.link("RUNS_ON", "ha", "fs")
	s.link("BACKED_BY", "pool", "fs")
	s.add("FileShare", "share", "fs", itFact("export_path", "/nfs1"), itFact("protocol", "nfs"))
	s.link("PART_OF", "fs", "share")
	s.add("VirtualizationManager", "vmgr", "")
	s.add("VirtualDatacenter", "vdc", "vmgr")
	for _, d := range []string{"vmfs1", "nfs1", "vmfs2"} {
		s.add("Datastore", d, "vdc")
		s.link("MANAGED_BY", "vmgr", d)
	}
	s.link("BACKED_BY", "lunA", "vmfs1")
	s.link("BACKED_BY", "lunB", "vmfs1")
	s.link("BACKED_BY", "share", "nfs1")
	s.link("BACKED_BY", "lunC", "vmfs2")
	s.add("ComputeCluster", "cc", "vmgr", itFact("min_alive", int64(1)), itFact("mode", "ha_pool"))
	for _, h := range []string{"1", "2"} {
		s.add("PhysicalServer", "srv"+h, "")
		s.add("HypervisorHost", "host"+h, "")
		s.link("RUNS_ON", "srv"+h, "host"+h)
		s.link("MEMBER_OF", "cc", "host"+h)
		s.link("MANAGED_BY", "vmgr", "host"+h)
		s.link("MOUNTS", "vmfs1", "host"+h)
	}
	itVmwareVMs(s)
	return s
}

func itVmwareVMs(s *shape) {
	s.add("VirtualMachine", "vmA", "")
	s.add("VirtualMachine", "vmB", "")
	s.link("RUNS_ON", "host1", "vmA")
	s.link("RUNS_ON", "host2", "vmB")
	s.link("MANAGED_BY", "vmgr", "vmA", "vmB")
	s.add("VirtualDisk", "vdA", "vmA")
	s.add("VirtualDisk", "vdD", "vmA")
	s.add("VirtualDisk", "vdB", "vmB")
	s.link("PART_OF", "vmA", "vdA", "vdD")
	s.link("PART_OF", "vmB", "vdB")
	s.link("BACKED_BY", "vmfs1", "vdA")
	s.link("BACKED_BY", "vmfs2", "vdD")
	s.link("BACKED_BY", "nfs1", "vdB")
	s.link("BOOTS_FROM", "vdA", "vmA")
	s.link("HOMED_ON", "vmfs1", "vmA")
	s.link("BOOTS_FROM", "vdB", "vmB")
	s.link("HOMED_ON", "nfs1", "vmB")
}

// J: the datastores and the VMs on them. One controller exposes everything on the block side down to the VM, but the
// NFS side stops at the file system: the export is a PART_OF the file system, so the datastore, the disk and the VM on
// NFS are not told (the same gap as B and F). A datastore of two extents is down when either extent is (the
// supplying links all have to hold); a real datastore loses less when the extent is not the first, so the answer is the
// worst case. A data disk on a lost datastore only degrades its VM (a data disk is a soft part), a boot disk or a home
// datastore takes it down. The management server takes every management channel and nothing of the data path.
func TestStorageShapeVmwareDatastores(t *testing.T) {
	s := itVmware(t)
	s.mustLoad()
	s.run(
		q{name: "one controller", dead: []string{"ctlA"},
			got:  []string{"fs=exposed_direct", "lunA=exposed_direct", "lunB=exposed_direct", "lunC=exposed_direct", "vdA=exposed_inherited", "vdD=exposed_inherited", "vmA=exposed_inherited", "vmfs1=exposed_inherited", "vmfs2=exposed_inherited"},
			real: []string{"fs=exposed_direct", "lunA=exposed_direct", "lunB=exposed_direct", "lunC=exposed_direct", "nfs1=exposed_inherited", "share=exposed_inherited", "vdA=exposed_inherited", "vdB=exposed_inherited", "vdD=exposed_inherited", "vmA=exposed_inherited", "vmB=exposed_inherited", "vmfs1=exposed_inherited", "vmfs2=exposed_inherited"}, gap: "c"},
		q{name: "one extent", dead: []string{"lunB"}, got: []string{"host1=degraded", "host2=degraded", "vdA=down", "vdD=down", "vmA=down", "vmfs1=down"}},
		q{name: "the LUN of the data disk", dead: []string{"lunC"}, got: []string{"vdD=down", "vmA=degraded", "vmfs2=down"}},
		q{name: "one host", dead: []string{"srv1"}, got: []string{"host1=down", "vdA=interrupted", "vdD=interrupted", "vmA=interrupted", "vmB=exposed_direct"}},
		q{name: "the management server", dead: []string{"vmgr"},
			got: []string{"host1=unmanageable", "host2=unmanageable", "nfs1=unmanageable", "vmA=unmanageable", "vmB=unmanageable", "vmfs1=unmanageable", "vmfs2=unmanageable"}},
	)
}

// J: what the VM stands on, upward: the host and the server under it, the datastores that hold its boot disk and home,
// the LUNs of the datastore and what is under them. A LUN is a single point only when the VM stands on it alone.
func TestStorageShapeVmwareWhatTheVMStandsOn(t *testing.T) {
	s := itVmware(t)
	s.mustLoad()
	s.runUp(
		up{name: "single points of the VM on the block datastore", target: "vmA", got: []string{"arr", "ha", "lunA", "lunB", "pool", "vdA", "vmfs1"}},
		up{name: "single points of the VM on the NFS datastore", target: "vmB", got: []string{"arr", "fs", "ha", "nfs1", "pool", "share", "vdB"}},
	)
}

// J: the forms of VMware storage that need a link the model does not have.
func TestStorageShapeVmwareFormsTheModelCannotSay(t *testing.T) {
	s := itVmware(t)
	s.checkBindings(
		bound{link: "BACKED_BY", from: "VirtualDisk", to: "StorageVolume", gap: "b", why: "a raw device mapping and a virtual volume are a disk on a volume"},
		bound{link: "BACKED_BY", from: "VirtualDisk", to: "StoragePool", gap: "b", why: "a virtual volume sits in a pool, not in a datastore"},
		bound{link: "BACKED_BY", from: "Datastore", to: "StoragePool", allowed: true},
		bound{link: "MEMBER_OF", from: "Datastore", to: "LogicalGroup", gap: "b", why: "a datastore cluster has no members"},
		bound{link: "MOUNTS", from: "HypervisorHost", to: "Datastore", allowed: true},
		bound{link: "MANAGED_BY", from: "StorageVolume", to: "VirtualizationManager", gap: "b", why: "a LUN is not Manageable, a control plane cannot own it"},
		bound{link: "MANAGED_BY", from: "VirtualDisk", to: "VirtualizationManager", gap: "b", why: "a disk is not Manageable"},
	)
}

// itContainerVolumes builds configuration L: a block volume and an NFS export of one array, claimed by two pods of a
// workload through a persistent volume and a claim each; the pods run on two nodes.
//
//	pod1 (kn1) MOUNTS pvc1 BOUND_TO pv1 BACKED_BY vol ; pod2 (kn2) MOUNTS pvc2 BOUND_TO pv2 BACKED_BY share ; wl = {pod1 pod2}, min_alive 1
func itContainerVolumes(t *testing.T) *shape {
	s := newShape(t, "L")
	s.add("StorageArray", "arr", "", itFact("array_kind", "unified"))
	s.addAll("ArrayController", "arr", "ctlA", "ctlB")
	s.group("HaPair", "ha", "arr", "active_active", 1, "ctlA", "ctlB")
	s.add("StoragePool", "pool", "arr")
	s.link("RUNS_ON", "arr", "pool")
	s.add("StorageVolume", "vol", "ha")
	s.link("RUNS_ON", "ha", "vol")
	s.link("BACKED_BY", "pool", "vol")
	s.add("FileSystem", "fs", "ha", itFact("fs_kind", "nas"))
	s.link("RUNS_ON", "ha", "fs")
	s.link("BACKED_BY", "pool", "fs")
	s.add("FileShare", "share", "fs", itFact("export_path", "/pv2"), itFact("protocol", "nfs"))
	s.link("PART_OF", "fs", "share")
	s.addKeyed("ContainerCluster", "k8s", "k8s_cluster_uid")
	s.add("Namespace", "ns", "k8s")
	s.add("StorageClass", "sc", "k8s")
	s.addAll("ClusterNode", "k8s", "kn1", "kn2")
	s.add("PersistentVolume", "pv1", "k8s")
	s.add("PersistentVolume", "pv2", "k8s")
	s.addAll("PersistentVolumeClaim", "ns", "pvc1", "pvc2")
	s.link("BACKED_BY", "vol", "pv1")
	s.link("BACKED_BY", "share", "pv2")
	s.link("BOUND_TO", "pv1", "pvc1")
	s.link("BOUND_TO", "pv2", "pvc2")
	s.addAll("Pod", "ns", "pod1", "pod2")
	s.link("RUNS_ON", "kn1", "pod1")
	s.link("RUNS_ON", "kn2", "pod2")
	s.link("MOUNTS", "pvc1", "pod1")
	s.link("MOUNTS", "pvc2", "pod2")
	s.add("Workload", "wl", "ns", itFact("min_alive", int64(1)), itFact("mode", "replicated"), itFact("workload_kind", "statefulset"), itFact("desired_replicas", int64(2)))
	s.link("MEMBER_OF", "wl", "pod1", "pod2")
	return s
}

// L: claims and pods. A volume lost takes its volume, claim and pod down; the other pod is the workload's spare, so the
// workload is exposed. A controller lost exposes the volume and, through the claim, the pod. The NFS side stops at the
// file system again: the export is a part of it, so the volume, the claim and the pod on NFS are not told.
func TestStorageShapeContainerVolumes(t *testing.T) {
	s := itContainerVolumes(t)
	s.mustLoad()
	s.run(
		q{name: "the volume under a claim", dead: []string{"vol"}, got: []string{"pod1=down", "pv1=down", "pvc1=down"}},
		q{name: "one controller", dead: []string{"ctlA"},
			got:  []string{"fs=exposed_direct", "pod1=exposed_inherited", "pv1=exposed_inherited", "pvc1=exposed_inherited", "vol=exposed_direct"},
			real: []string{"fs=exposed_direct", "pod1=exposed_inherited", "pod2=exposed_inherited", "pv1=exposed_inherited", "pv2=exposed_inherited", "pvc1=exposed_inherited", "pvc2=exposed_inherited", "share=exposed_inherited", "vol=exposed_direct"}, gap: "c"},
		q{name: "one node", dead: []string{"kn1"}, got: []string{"pod1=down"}},
	)
}

// L: the class is only a record (a claim or volume names it, nothing depends on it), and a claim is bound to one volume.
func TestStorageShapeContainerClassAndClaimBindings(t *testing.T) {
	s := itContainerVolumes(t)
	s.checkBindings(
		bound{link: "BOUND_TO", from: "PersistentVolumeClaim", to: "PersistentVolume", allowed: true},
		bound{link: "BACKED_BY", from: "PersistentVolume", to: "StorageVolume", allowed: true},
		bound{link: "BACKED_BY", from: "PersistentVolume", to: "FileShare", allowed: true},
		bound{link: "BACKED_BY", from: "PersistentVolume", to: "VirtualDisk", allowed: true},
		bound{link: "RUNS_ON", from: "StorageClass", to: "StorageArray", gap: "b", why: "a class is not tied to the storage that provisions for it (and nothing would depend on it)"},
		bound{link: "MOUNTS", from: "Workload", to: "PersistentVolumeClaim", gap: "b", why: "a workload mounts through its pods only"},
	)
}
