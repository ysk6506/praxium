package query

import "testing"

// Shape F: service devices (firewall pair, load balancer pair, the edge to the internet, links between sites).

// nsFirewall builds a border leaf that sends its traffic through a firewall pair to a pair of edge routers.
func nsFirewall(w *nsWorld, members int) {
	w.sw("BL", "E1", "E2")
	w.group("HaPair", "edge-pair", 1, "E1")
	w.member("edge-pair", "E1", "E2")
	fws := nsNames("FW", members)
	for _, f := range fws {
		w.obj("Firewall", f, "")
		w.link("UPLINKED_VIA", f, "edge-pair")
	}
	w.group("HaPair", "fw-pair", members-1, "FW1")
	w.member("fw-pair", fws...)
	w.link("UPLINKED_VIA", "BL", "fw-pair")
}

// [REQ-300] [REQ-301]
func TestNetworkShapesFFirewallPairAndCluster(t *testing.T) {
	w := newNS(t)
	nsFirewall(w, 2)
	w.load()
	w.run(nsQ{shape: "F", name: "firewall pair: the active one", dead: []string{"FW1"}, got: "BL=exposed_direct"})
	w.run(nsQ{shape: "F", name: "firewall pair: the standby one", dead: []string{"FW2"}, got: "BL=exposed_direct"})
	w.run(nsQ{shape: "F", name: "firewall pair: both", dead: []string{"FW1", "FW2"}, got: "BL=down fw-pair=down"})
	w.run(nsQ{shape: "F", name: "firewall pair: one edge router", dead: []string{"E1"}, got: "FW1=exposed_direct FW2=exposed_direct"})
	w.run(nsQ{shape: "F", name: "firewall pair: upstream of the border leaf", up: "BL", got: "FW1=exposed_direct FW2=exposed_direct"})
}

// [REQ-300] [REQ-301]
func TestNetworkShapesFFirewallClusterOfThreeNeedsTwo(t *testing.T) {
	w := newNS(t)
	nsFirewall(w, 3)
	w.load()
	w.run(nsQ{shape: "F", name: "firewall cluster: one of three", dead: []string{"FW1"}, got: "BL=exposed_direct"})
	w.run(nsQ{shape: "F", name: "firewall cluster: two of three", dead: []string{"FW1", "FW2"}, got: "BL=down fw-pair=down"})
}

// nsBalancer builds a virtual server on a load balancer pair, with a pool of two members that are VMs.
func nsBalancer(w *nsWorld, pair bool) {
	w.obj("LoadBalancerAppliance", "LB1", "")
	w.obj("LoadBalancerAppliance", "LB2", "")
	home := "LB1"
	if pair {
		w.group("HaPair", "lb-pair", 1, "LB1")
		w.member("lb-pair", "LB1", "LB2")
		home = "lb-pair"
	}
	w.obj("LbVirtualServer", "vip", home, itFact("vip_address", "192.0.2.10"))
	w.link("RUNS_ON", "vip", home)
	w.obj("LbPool", "pool", "LB1", itFact("min_alive", int64(1)))
	w.link("FORWARDS_TO", "vip", "pool")
	for _, n := range []string{"1", "2"} {
		w.obj("VirtualMachine", "vm"+n, "")
		m := w.obj("LbPoolMember", "member"+n, "pool", itFact("member_address", "198.51.100."+n), itFact("member_port", int64(80)))
		w.link("MEMBER_OF", m, "pool")
		w.link("FORWARDS_TO", m, "vm"+n)
	}
}

// [REQ-300] [REQ-301]
func TestNetworkShapesFLoadBalancerPairCannotBeSaid(t *testing.T) {
	probe := newNS(t)
	nsBalancer(probe, false)
	probe.load()
	if probe.nsLinkOK("F", "a load balancer appliance is a member of a pair", "MEMBER_OF", "LB2", "pool") {
		t.Fatal("an appliance may now be a member of a pool group: update the shape")
	}
	w := newNS(t)
	nsBalancer(w, false)
	w.load()
	w.run(nsQ{shape: "F", name: "load balancer: the appliance of a pair", dead: []string{"LB1"}, got: "vip=down",
		real: "its partner takes the virtual server over: the virtual server is exposed_direct, not down", cause: gapModel})
	w.run(nsQ{shape: "F", name: "load balancer: one pool member", dead: []string{"vm1"}, got: "member1=down vip=exposed_direct"})
	w.run(nsQ{shape: "F", name: "load balancer: both pool members", dead: []string{"vm1", "vm2"}, got: "member1=down member2=down pool=down vip=down"})
}

// With a binding for an appliance in a pair and a virtual server on the pair (as a storage volume already may
// run on a pair), the pair is read like any other.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesFLoadBalancerPairWithTheFix(t *testing.T) {
	w := newNSVariant(t, nsAdd{link: "MEMBER_OF", from: "LoadBalancerAppliance", to: "HaPair"}, nsAdd{link: "RUNS_ON", from: "LbVirtualServer", to: "HaPair"})
	nsBalancer(w, true)
	w.load()
	w.run(nsQ{shape: "F+", name: "load balancer pair: one appliance, with the fix", dead: []string{"LB1"}, got: "vip=exposed_direct"})
	w.run(nsQ{shape: "F+", name: "load balancer pair: both appliances, with the fix", dead: []string{"LB1", "LB2"}, got: "lb-pair=down vip=down"})
}

// nsInternet builds two edge routers that each have a circuit to an internet provider and a routing session over
// it. The circuit is a thing that fails (a cut fibre), the session is what the router counts.
func nsInternet(w *nsWorld, circuitsInGroup bool) {
	w.obj("Organization", "isp", "")
	w.sw("E1", "E2")
	w.group("EcmpGroup", "internet", 1, "E1")
	for _, n := range []string{"1", "2"} {
		w.obj("Circuit", "circuit"+n, "isp", itFact("circuit_id", "CKT"+n), itFact("circuit_type", "internet"))
		if circuitsInGroup {
			w.member("internet", "circuit"+n)
			continue
		}
		e := "E" + n
		wan := w.ifc(e, "wan")
		w.link("TERMINATES_AT", "circuit"+n, wan)
		s := w.obj("RoutingSession", "bgp-isp"+n, e)
		w.link("PEERS_VIA", s, wan)
		w.member("internet", s)
	}
	w.link("UPLINKED_VIA", "E1", "internet")
	w.link("UPLINKED_VIA", "E2", "internet")
}

// [REQ-300] [REQ-301]
func TestNetworkShapesFInternetEdgeWithTwoCircuits(t *testing.T) {
	w := newNS(t)
	nsInternet(w, false)
	w.load()
	w.skip["RoutingSession"] = true
	w.run(nsQ{shape: "F", name: "internet edge: one circuit is cut", dead: []string{"circuit1"}, got: "",
		real: "one of two uplinks is gone: both routers exposed_direct", cause: gapModel})
	w.run(nsQ{shape: "F", name: "internet edge: both circuits are cut", dead: []string{"circuit1", "circuit2"}, got: "",
		real: "both routers lose the internet: down", cause: gapModel})
	w.run(nsQ{shape: "F", name: "internet edge: the BGP session of one circuit", dead: []string{"bgp-isp1"}, got: "E1=exposed_direct E2=exposed_direct"})
	w.run(nsQ{shape: "F", name: "internet edge: one router", dead: []string{"E1"}, got: "E2=exposed_direct"})
}

// With a circuit allowed as a member of the group, the same questions are answered by the circuit itself.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesFInternetEdgeWithTheFix(t *testing.T) {
	w := newNSVariant(t, nsAdd{link: "MEMBER_OF", from: "Circuit", to: "EcmpGroup"})
	nsInternet(w, true)
	w.load()
	w.run(nsQ{shape: "F+", name: "internet edge: one circuit is cut, with the fix", dead: []string{"circuit1"}, got: "E1=exposed_direct E2=exposed_direct"})
	w.run(nsQ{shape: "F+", name: "internet edge: both circuits are cut, with the fix", dead: []string{"circuit1", "circuit2"}, got: "E1=down E2=down internet=down"})
}
