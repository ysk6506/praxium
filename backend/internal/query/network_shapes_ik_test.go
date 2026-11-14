package query

import "testing"

// Shapes I, J, K: virtual networks (VMware), OpenStack and container networks.

// nsVmware builds two hosts in a cluster, each cabled to its own switch, a virtual switch and a port group, and
// two VMs that run on the hosts.
func nsVmware(w *nsWorld) {
	w.sw("SWA", "SWB")
	w.obj("HypervisorHost", "esx1", "")
	w.obj("HypervisorHost", "esx2", "")
	w.link("UPLINKED_VIA", "esx1", "SWA")
	w.link("UPLINKED_VIA", "esx2", "SWB")
	w.group("ComputeCluster", "cluster", 1, "esx1")
	w.member("cluster", "esx1", "esx2")
	w.obj("VirtualMachine", "vm1", "")
	w.obj("VirtualMachine", "vm2", "")
	w.link("RUNS_ON", "vm1", "esx1")
	w.link("RUNS_ON", "vm2", "esx2")
}

// [REQ-300] [REQ-301]
func TestNetworkShapesIHostsAndVirtualMachines(t *testing.T) {
	w := newNS(t)
	nsVmware(w)
	w.load()
	w.run(nsQ{shape: "I", name: "vmware: the switch of one host", dead: []string{"SWA"}, got: "esx1=down vm1=interrupted vm2=exposed_direct"})
	w.run(nsQ{shape: "I", name: "vmware: one host", dead: []string{"esx1"}, got: "vm1=interrupted vm2=exposed_direct"})
	w.run(nsQ{shape: "I", name: "vmware: both hosts", dead: []string{"esx1", "esx2"}, got: "cluster=down vm1=down vm2=down"})
	w.run(nsQ{shape: "I", name: "vmware: upstream of a machine", up: "vm1", got: "SWA=interrupted SWB=exposed_direct esx1=interrupted esx2=exposed_direct"})
	// What the virtual layer needs.
	w.nsLinkOK("I", "a machine is supplied a network by a port group", "UPLINKED_VIA", "vm1", "cluster")
}

// [REQ-300] [REQ-301]
func TestNetworkShapesIPortGroupNeedsALink(t *testing.T) {
	w := newNS(t)
	nsVmware(w)
	w.obj("VirtualSwitch", "vswitch", "esx1")
	w.obj("VirtualNetwork", "pg", "vswitch")
	w.load()
	w.nsLinkOK("I", "a machine uses a port group", "UPLINKED_VIA", "vm1", "pg")
	w.nsLinkOK("I", "a machine uses a virtual switch", "UPLINKED_VIA", "vm1", "vswitch")
	w.nsLinkOK("I", "a port group sits on a virtual switch", "RUNS_ON", "pg", "vswitch")
	w.nsLinkOK("I", "a port group sits on a virtual switch (uplink)", "UPLINKED_VIA", "pg", "vswitch")
	w.nsLinkOK("I", "a virtual switch sits on a host", "RUNS_ON", "vswitch", "esx1")
	w.nsLinkOK("I", "a virtual switch uplinks to a host", "UPLINKED_VIA", "vswitch", "esx1")
	w.nsLinkOK("I", "a virtual switch uplinks to a switch", "UPLINKED_VIA", "vswitch", "SWA")
	w.nsLinkOK("I", "a virtual switch is part of a host", "PART_OF", "vswitch", "esx1")
}

// With a machine allowed to use a port group, and a port group a virtual switch on a host, the virtual layer is
// read like any other.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesIPortGroupWithTheFix(t *testing.T) {
	w := newNSVariant(t,
		nsAdd{link: "UPLINKED_VIA", from: "VirtualMachine", to: "VirtualNetwork"},
		nsAdd{link: "UPLINKED_VIA", from: "VirtualNetwork", to: "VirtualSwitch"},
		nsAdd{link: "UPLINKED_VIA", from: "VirtualSwitch", to: "HypervisorHost"})
	nsVmware(w)
	w.obj("VirtualSwitch", "vswitch1", "esx1")
	w.obj("VirtualNetwork", "pg", "vswitch1")
	w.link("UPLINKED_VIA", "vswitch1", "esx1")
	w.link("UPLINKED_VIA", "pg", "vswitch1")
	w.link("UPLINKED_VIA", "vm1", "pg")
	w.load()
	w.skip["VirtualSwitch"] = false
	w.run(nsQ{shape: "I+", name: "port group: the switch of the host, with the fix", dead: []string{"SWA"}, got: "esx1=down pg=down vm1=down vm2=exposed_direct vswitch1=down"})
	w.run(nsQ{shape: "I+", name: "port group: the other host, with the fix", dead: []string{"esx2"}, got: "vm1=exposed_direct vm2=interrupted"})
}

// nsNSX builds a gateway on an edge cluster of two virtual routers that run on VMs, and a segment that needs it.
func nsNSX(w *nsWorld) {
	w.obj("VirtualMachine", "edge-vm1", "")
	w.obj("VirtualMachine", "edge-vm2", "")
	w.obj("Router", "t0-1", "")
	w.obj("Router", "t0-2", "")
	w.group("HaPair", "t0", 1, "t0-1")
	w.member("t0", "t0-1", "t0-2")
}

// [REQ-300] [REQ-301]
func TestNetworkShapesINsxEdgeIsARouterOnAMachine(t *testing.T) {
	w := newNS(t)
	nsNSX(w)
	w.load()
	w.nsLinkOK("I", "a virtual router runs on a machine", "RUNS_ON", "t0-1", "edge-vm1")
	w.nsLinkOK("I", "a virtual router is a member of an edge pair", "MEMBER_OF", "t0-1", "t0")
}

// nsOpenStack builds two network nodes with a router agent each, a router that runs on the pair, and a VM on a
// compute node.
func nsOpenStack(w *nsWorld) {
	w.sw("SWC")
	w.obj("PhysicalServer", "net1", "")
	w.obj("PhysicalServer", "net2", "")
	w.obj("PhysicalServer", "compute1", "")
	for _, s := range []string{"net1", "net2", "compute1"} {
		w.link("UPLINKED_VIA", s, "SWC")
	}
}

// [REQ-300] [REQ-301]
func TestNetworkShapesJNetworkNodesAndRouters(t *testing.T) {
	w := newNS(t)
	nsOpenStack(w)
	w.obj("Router", "tenant-router", "")
	w.group("HaPair", "l3-agents", 1, "net1")
	w.load()
	w.run(nsQ{shape: "J", name: "openstack: the switch under the network nodes", dead: []string{"SWC"}, got: "compute1=down net1=down net2=down"})
	w.nsLinkOK("J", "a network node is a member of the agent pair", "MEMBER_OF", "net1", "l3-agents")
	w.nsLinkOK("J", "a tenant router runs on the agent pair", "RUNS_ON", "tenant-router", "l3-agents")
	w.nsLinkOK("J", "a tenant router runs on a server", "RUNS_ON", "tenant-router", "net1")
	w.nsLinkOK("J", "a server uplinks to the agent pair", "UPLINKED_VIA", "net1", "l3-agents")
}

// nsContainers builds a gateway, a route, a cluster service and a workload of three pods on three nodes, the
// nodes cabled to one switch each.
func nsContainers(w *nsWorld, minAlive int) {
	w.sw("SWK", "SWK2") // SWK stands for the namespace the keys need
	for _, n := range []string{"1", "2", "3"} {
		w.obj("ClusterNode", "n"+n, "SWK")
		w.obj("Pod", "p"+n, "SWK")
		w.link("RUNS_ON", "p"+n, "n"+n)
	}
	w.group("Workload", "web", minAlive, "SWK")
	w.member("web", "p1", "p2", "p3")
	w.obj("ClusterService", "svc", "SWK")
	w.obj("GatewayRoute", "route", "SWK")
	w.obj("Gateway", "gw", "SWK")
	w.link("FORWARDS_TO", "gw", "route")
	w.link("FORWARDS_TO", "route", "svc")
	w.link("FORWARDS_TO", "svc", "web")
}

// [REQ-300] [REQ-301]
func TestNetworkShapesKGatewayRouteServiceWorkload(t *testing.T) {
	w := newNS(t)
	nsContainers(w, 1)
	w.load()
	w.run(nsQ{shape: "K", name: "containers: one node", dead: []string{"n1"}, got: "p1=down svc=degraded"})
	w.run(nsQ{shape: "K", name: "containers: all nodes", dead: []string{"n1", "n2", "n3"}, got: "gw=down p1=down p2=down p3=down route=down svc=down web=down"})
	w.nsLinkOK("K", "a node is supplied a network by a switch", "UPLINKED_VIA", "n1", "SWK")
	w.nsLinkOK("K", "a node is supplied a network by a host or server", "UPLINKED_VIA", "n1", "p1")
	w.run(nsQ{shape: "K", name: "containers: upstream of the gateway", up: "gw", got: "route=spof svc=spof web=spof"})
	w.nsLinkOK("K", "a service forwards to a single pod", "FORWARDS_TO", "svc", "p1")
	w.nsLinkOK("K", "a node is a member of a node group", "MEMBER_OF", "n1", "web")
}
