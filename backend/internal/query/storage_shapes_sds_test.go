package query

import (
	"strings"
	"testing"
)

// itSdsHci builds configurations D and E on one graph: five servers, each with a hypervisor host, a storage daemon
// and two drives; the daemons form a protection domain (min_alive 4: two copies of every chunk, one server may go);
// a pool stands on the domain, a volume on the pool, a datastore on the pool. Two VMs run on two hosts (the
// hosts are a compute cluster that tolerates two lost hosts) and boot from the volume. For the two-layer form of D,
// the hosts are left out and the VMs are left to the compute side.
//
//	sds (StorageArray, sds_cluster) <- pd (RaidGroup of sd1..sd5) <- pool <- vol, hciDs
func itSdsHci(t *testing.T, k int, loose bool, domain ...itAttr) *shape {
	s := newShape(t, "D")
	s.loose = loose
	s.add("StorageArray", "sds", "", itFact("array_kind", "sds_cluster"))
	daemons, _ := itNodes(s, 5, 2)
	s.groupWith("RaidGroup", "pd", "sds", "replicated", k, domain, daemons...)
	s.groupOf("sds", "pd")
	s.add("StoragePool", "pool", "sds")
	s.link("RUNS_ON", "sds", "pool")
	s.link("BACKED_BY", "pd", "pool")
	s.add("StorageVolume", "vol", "sds")
	s.link("RUNS_ON", "sds", "vol")
	s.link("BACKED_BY", "pool", "vol")
	s.add("VirtualizationManager", "vmgr", "")
	s.add("VirtualDatacenter", "vdc", "vmgr")
	s.add("Datastore", "hciDs", "vdc", itFact("datastore_kind", "hci"))
	s.link("BACKED_BY", "pool", "hciDs")
	s.add("ComputeCluster", "cc", "vmgr", itFact("min_alive", int64(3)), itFact("mode", "ha_pool"))
	for _, i := range []string{"1", "2", "3", "4", "5"} {
		s.add("HypervisorHost", "h"+i, "")
		s.link("RUNS_ON", "srv"+i, "h"+i)
		s.link("MEMBER_OF", "cc", "h"+i)
	}
	for _, v := range []struct{ vm, host string }{{"vm1", "h1"}, {"vm2", "h3"}} {
		s.add("VirtualMachine", v.vm, "")
		s.link("RUNS_ON", v.host, v.vm)
		s.link("HOMED_ON", "hciDs", v.vm)
	}
	return s
}

// D: hyperconverged form. A server is lost: its host and its daemon with it. The protection domain is exposed
// (no server may go now) and the datastore and the VMs inherit the exposure; the VM on the lost host is interrupted
// (it restarts on another host). Two servers take everything down, which is the worst case: with two copies only the
// chunks that sat on both servers are lost, so the real answer is "partly, and which part depends on the placement".
// One drive is not seen: the drives are not members of the group, and the group counts servers, not drives.
func TestStorageShapeSdsHciServers(t *testing.T) {
	s := itSdsHci(t, 4, false)
	s.mustLoad()
	s.run(
		q{name: "one server", dead: []string{"srv1"},
			got: []string{"d1_1=down", "d1_2=down", "h1=down", "hciDs=exposed_inherited", "os1=down", "pool=exposed_direct", "sd1=down", "vm1=interrupted", "vm2=exposed_inherited", "vol=exposed_inherited"}},
		q{name: "two servers", dead: []string{"srv1", "srv2"},
			got:  []string{"d1_1=down", "d1_2=down", "d2_1=down", "d2_2=down", "h1=down", "h2=down", "hciDs=down", "os1=down", "os2=down", "pd=down", "pool=down", "sd1=down", "sd2=down", "sds=down", "vm1=down", "vm2=down", "vol=down"},
			real: []string{"d1_1=down", "d1_2=down", "d2_1=down", "d2_2=down", "h1=down", "h2=down", "hciDs=unknown", "os1=down", "os2=down", "pool=unknown", "sd1=down", "sd2=down", "vm1=unknown", "vm2=unknown", "vol=unknown"}, gap: "c"},
		q{name: "one drive", dead: []string{"d1_1"}, got: []string{"srv1=degraded"},
			real: []string{"pool=degraded", "srv1=degraded"}, gap: "c"},
	)
}

// D: spare capacity. The domain needs enough free capacity left to rebuild after a server is lost; that is a
// condition on the sum of capacities, which the calculation does not read (a capacity group is unknown, with a warning).
func TestStorageShapeSdsSpareCapacity(t *testing.T) {
	s := itSdsHci(t, 4, false, itFact("threshold_kind", "capacity_sum"))
	s.mustLoad()
	a := itImpactOf(s.r, ImpactInput{Dead: s.tp.itIDs("srv1"), Mode: ModeFactsOnly})
	got := s.names(itResults(a.Data.FactsOnly))
	want := []string{"d1_1=down", "d1_2=down", "h1=down", "hciDs=unknown", "os1=down", "pd=unknown", "pool=unknown", "sd1=down", "sds=unknown", "vm1=interrupted", "vm2=unknown", "vol=unknown"}
	if len(a.Meta.Warnings) != 1 || a.Meta.Warnings[0] != "capacity_group_unknown" || strings.Join(got, ",") != strings.Join(sorted(want), ",") {
		t.Fatalf("capacity group: got %v, warnings %v", got, a.Meta.Warnings)
	}
	s.verdict("down", "one server, spare capacity as the rule", []string{"d1_1=down", "d1_2=down", "h1=down", "hciDs=exposed_inherited", "os1=down", "pool=exposed_direct", "sd1=down", "vm1=interrupted", "vm2=exposed_inherited", "vol=exposed_inherited"}, got, "c")
}
