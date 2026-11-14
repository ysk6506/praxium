package query

import "testing"

// Shape C: leaf-spine (an L3 Clos): equal-cost paths, leaf pairs, a border, a super-spine over several pods.
// Shape D: an overlay (EVPN-VXLAN) over such an underlay.

// nsClos builds spines and leaves that are all cabled to each other, and gives each leaf an ECMP group over its
// uplinks. With sessions the members of the group are the routing sessions to the spines: a session needs the
// port of each end, so a dead spine ends its sessions. With ports (style "ports") the members are the leaf's own
// ports, which is how the generator of the synthetic world builds it.
func nsClos(w *nsWorld, spines, leaves []string, style string) {
	w.sw(spines...)
	w.sw(leaves...)
	for _, l := range leaves {
		g := "ecmp-" + l
		w.group("EcmpGroup", g, 1, l)
		for _, s := range spines {
			if style == "sessions" {
				w.member(g, w.session(l, s))
				continue
			}
			pl, ps := w.wire(l, s)
			w.member(g, pl)
			_ = ps
		}
		w.link("UPLINKED_VIA", l, g)
	}
}

// [REQ-300] [REQ-301]
func TestNetworkShapesCLeafSpineWithSessions(t *testing.T) {
	w := newNS(t)
	nsClos(w, nsNames("S", 4), nsNames("L", 4), "sessions")
	w.set("MlagDomain", "pair12", []string{"L1", "L2"}, itFact("min_alive", int64(1)))
	w.member("pair12", "L1", "L2")
	w.srv("sv")
	w.link("UPLINKED_VIA", "sv", "pair12")
	w.load()
	w.skip["RoutingSession"] = true
	// the answer carries the numbers of the group, so the loss of capacity can be read: three of four uplinks left
	if g := w.ask(ImpactInput{Dead: w.tp.itIDs("S1")}).groups["ecmp-L1"]; g.Alive != 3 || g.N != 4 {
		t.Fatalf("group of a leaf with one spine lost: %+v", g)
	}
	w.run(nsQ{shape: "C", name: "one spine of four", dead: []string{"S1"}, got: "L1=degraded L2=degraded L3=degraded L4=degraded"})
	w.run(nsQ{shape: "C", name: "two spines of four", dead: []string{"S1", "S2"}, got: "L1=degraded L2=degraded L3=degraded L4=degraded"})
	w.run(nsQ{shape: "C", name: "three spines of four", dead: []string{"S1", "S2", "S3"}, got: "L1=exposed_direct L2=exposed_direct L3=exposed_direct L4=exposed_direct"})
	w.run(nsQ{shape: "C", name: "all four spines", dead: []string{"S1", "S2", "S3", "S4"}, got: "L1=down L2=down L3=down L4=down ecmp-L1=down ecmp-L2=down ecmp-L3=down ecmp-L4=down pair12=down sv=down"})
	w.run(nsQ{shape: "C", name: "one leaf of the pair", dead: []string{"L1"}, got: "ecmp-L1=down sv=exposed_direct"})
	w.run(nsQ{shape: "C", name: "both leaves of the pair", dead: []string{"L1", "L2"}, got: "ecmp-L1=down ecmp-L2=down pair12=down sv=down"})
	w.run(nsQ{shape: "C", name: "upstream of the server", up: "sv", got: "L1=exposed_direct L2=exposed_direct"})
}

// The same fabric with the members of the group being the leaf's own ports (CABLED_TO to the spine's port).
// A dead spine does not touch the leaf's ports, so nothing happens: the answer is "nothing" even when all
// four spines are gone. The model can say it right (with sessions above); this is a way of saying it that
// looks right and gives no answer, and the guidance does not warn against it.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesCLeafSpineWithPortsGivesNoAnswer(t *testing.T) {
	w := newNS(t)
	nsClos(w, nsNames("S", 4), nsNames("L", 2), "ports")
	w.load()
	w.run(nsQ{shape: "C", name: "ports style: one spine of four", dead: []string{"S1"}, got: "",
		real: "both leaves degraded (three of four uplinks)", cause: gapGuidance})
	w.run(nsQ{shape: "C", name: "ports style: all four spines", dead: []string{"S1", "S2", "S3", "S4"}, got: "",
		real: "both leaves down (no uplink)", cause: gapGuidance})
}

// Capacity is only a count here. If the fabric needs three of four spines to carry its load, the operator sets
// min_alive to three; losing a second spine then reads as "down", though the leaves are still connected and only
// slower. The count cannot say "connected but short of capacity" apart from "cut off".
//
// [REQ-300] [REQ-301]
func TestNetworkShapesCCapacityThresholdReadsAsDown(t *testing.T) {
	w := newNS(t)
	w.sw(nsNames("S", 4)...)
	w.sw("L1")
	w.group("EcmpGroup", "ecmp-L1", 3, "L1")
	for _, s := range nsNames("S", 4) {
		w.member("ecmp-L1", w.session("L1", s))
	}
	w.link("UPLINKED_VIA", "L1", "ecmp-L1")
	w.load()
	w.skip["RoutingSession"] = true
	w.run(nsQ{shape: "C", name: "capacity: one spine of four (three needed)", dead: []string{"S1"}, got: "L1=exposed_direct"})
	w.run(nsQ{shape: "C", name: "capacity: two spines of four (three needed)", dead: []string{"S1", "S2"}, got: "L1=down ecmp-L1=down",
		real: "L1 is still connected, over half the capacity: degraded for the load, not down", cause: gapMeaning})
}

// nsFiveStage builds two pods of two spines and two leaves, two super-spines over the pods, and a border leaf
// in the first pod that uplinks to a pair of edge routers.
func nsFiveStage(w *nsWorld) {
	supers := []string{"X1", "X2"}
	w.sw(supers...)
	for _, pod := range []string{"1", "2"} {
		spines := []string{"PS" + pod + "1", "PS" + pod + "2"}
		leaves := []string{"PL" + pod + "1", "PL" + pod + "2"}
		nsClos(w, spines, leaves, "sessions")
		for _, sp := range spines {
			g := "ecmp-" + sp
			w.group("EcmpGroup", g, 1, sp)
			for _, x := range supers {
				w.member(g, w.session(sp, x))
			}
			w.link("UPLINKED_VIA", sp, g)
		}
	}
	w.sw("BL", "E1", "E2")
	w.group("HaPair", "edge-pair", 1, "E1")
	w.member("edge-pair", "E1", "E2")
	w.link("UPLINKED_VIA", "BL", "edge-pair")
	w.srv("sv1")
	w.link("UPLINKED_VIA", "sv1", "PL11")
	w.srv("sv2")
	w.link("UPLINKED_VIA", "sv2", "PL21")
}

// [REQ-300] [REQ-301]
func TestNetworkShapesCFiveStageWithSuperSpines(t *testing.T) {
	w := newNS(t)
	nsFiveStage(w)
	w.load()
	w.skip["RoutingSession"] = true
	w.run(nsQ{shape: "C", name: "5-stage: one super-spine", dead: []string{"X1"}, got: "PS11=exposed_direct PS12=exposed_direct PS21=exposed_direct PS22=exposed_direct",
		real: "pod spines exposed_direct, and the leaves and servers below them exposed_inherited", cause: gapMeaning})
	w.run(nsQ{shape: "C", name: "5-stage: one pod spine", dead: []string{"PS11"}, got: "PL11=exposed_direct PL12=exposed_direct ecmp-PS11=down sv1=exposed_inherited"})
	w.run(nsQ{shape: "C", name: "5-stage: both super-spines", dead: []string{"X1", "X2"}, got: "PL11=down PL12=down PL21=down PL22=down PS11=down PS12=down PS21=down PS22=down ecmp-PL11=down ecmp-PL12=down ecmp-PL21=down ecmp-PL22=down ecmp-PS11=down ecmp-PS12=down ecmp-PS21=down ecmp-PS22=down sv1=down sv2=down",
		real: "inter-pod and outbound traffic lost; traffic inside a pod still works, so the servers are cut off only from what is in other pods or outside", cause: gapMeaning})
	w.run(nsQ{shape: "C", name: "5-stage: one edge router", dead: []string{"E1"}, got: "BL=exposed_direct"})
	w.run(nsQ{shape: "C", name: "5-stage: both edge routers", dead: []string{"E1", "E2"}, got: "BL=down edge-pair=down"})
}

// nsOverlay builds three leaves on a two-spine underlay (sessions style) that are the VTEPs of an overlay
// segment: a loopback port with an address on each leaf, a tunnel between each two addresses, and the segment
// that the three tunnels realize. A VTEP address is the end of its tunnels, so a dead leaf ends them.
func nsOverlay(w *nsWorld) {
	nsClos(w, nsNames("S", 2), nsNames("V", 3), "sessions")
	w.obj("NetworkInstance", "vrf1", "", itFact("route_distinguisher", "65000:1"))
	w.obj("Prefix", "lo-net", "vrf1", itFact("cidr", "10.0.0.0/24"))
	for _, v := range nsNames("V", 3) {
		lo := w.ifc(v, "lo0")
		ip := w.obj("IpAddress", "ip-"+v, "lo-net", itFact("address", "10.0.0."+v[1:]))
		w.link("ASSIGNED_TO", ip, lo)
	}
	var tunnels []string
	for _, p := range [][2]string{{"V1", "V2"}, {"V1", "V3"}, {"V2", "V3"}} {
		name := "vxlan-" + p[0] + p[1]
		w.set("Tunnel", name, []string{"ip-" + p[0], "ip-" + p[1]}, itFact("tunnel_kind", "vxlan_vtep_pair"))
		w.link("TUNNELS_VIA", name, "ip-"+p[0])
		w.link("TUNNELS_VIA", name, "ip-"+p[1])
		tunnels = append(tunnels, name)
	}
	w.set("OverlaySegment", "vni10010", tunnels, itFact("vni", int64(10010)))
	for _, tn := range tunnels {
		w.link("REALIZED_BY", "vni10010", tn)
	}
}

// [REQ-300] [REQ-301]
func TestNetworkShapesDOverlayOnAnUnderlay(t *testing.T) {
	w := newNS(t)
	nsOverlay(w)
	w.srv("sv1")
	w.load()
	if w.nsLinkOK("D", "a server is attached to an overlay segment", "UPLINKED_VIA", "sv1", "vni10010") {
		t.Fatal("a server may now uplink to an overlay segment: the check changed, update the shape")
	}
	w.skip["RoutingSession"] = true
	w.skip["IpAddress"] = true
	w.run(nsQ{shape: "D", name: "overlay: one spine (underlay loses a path)", dead: []string{"S1"}, got: "V1=exposed_direct V2=exposed_direct V3=exposed_direct"})
	w.run(nsQ{shape: "D", name: "overlay: both spines (underlay is gone)", dead: []string{"S1", "S2"}, got: "V1=down V2=down V3=down ecmp-V1=down ecmp-V2=down ecmp-V3=down vni10010=down vxlan-V1V2=down vxlan-V1V3=down vxlan-V2V3=down"})
	w.run(nsQ{shape: "D", name: "overlay: one VTEP leaf", dead: []string{"V1"}, got: "ecmp-V1=down vni10010=down vxlan-V1V2=down vxlan-V1V3=down",
		real: "the segment stays up between V2 and V3; only what is attached to V1 is cut off", cause: gapModel})
	w.run(nsQ{shape: "D", name: "overlay: one tunnel", dead: []string{"vxlan-V1V2"}, got: "vni10010=down",
		real: "the segment is degraded (V1 and V2 can reach each other through V3 only if the control plane relays, which is a design choice)", cause: gapModel})
}
