package query

import "testing"

// Shape E: networks for GPU and other high-performance servers (a back-end network with one rail per NIC, a
// front-end, a storage network and an out-of-band network; InfiniBand with a subnet manager; breakout cables).
// Shape G: the management network and the controllers of a fabric.

// nsRails builds four rail leaves and two GPU servers whose NIC n goes to rail leaf n, with no pair in between.
// The style says how a server depends on its rails:
//
//	direct: one UPLINKED_VIA to each rail leaf (what the model lets a server say about a device)
//	far:    a LAG whose members are the leaf-side ports (the ports that die with the leaf), min_alive 3
//	group:  a pair-type group of the four rail leaves (needs a binding the model lacks), min_alive 3
func nsRails(w *nsWorld, style string) {
	leaves := nsNames("RL", 4)
	w.sw(leaves...)
	servers := []string{"G1", "G2"}
	for _, s := range servers {
		w.srv(s)
	}
	if style == "group" {
		w.group("HaPair", "rails", 3, "RL1")
		w.member("rails", leaves...)
	}
	for _, s := range servers {
		switch style {
		case "direct":
			for _, l := range leaves {
				w.link("UPLINKED_VIA", s, l)
			}
		case "far":
			w.group("Lag", "rails-"+s, 3, s, itFact("lag_kind", "static"))
			w.obj("NetworkAdapter", "adapter-"+s, s)
			w.part("adapter-"+s, s)
			for _, l := range leaves {
				nic := w.obj("Interface", s+">nic-"+l, "adapter-"+s)
				w.part(nic, "adapter-"+s)
				far := w.ifc(l, s)
				w.link("CABLED_TO", nic, far)
				w.link("RUNS_ON", far, nic)
				w.member("rails-"+s, far)
			}
			w.link("UPLINKED_VIA", s, "rails-"+s)
		case "group":
			w.link("UPLINKED_VIA", s, "rails")
		}
	}
}

// [REQ-300] [REQ-301]
func TestNetworkShapesERailsAsDirectUplinksTakeTheServerDown(t *testing.T) {
	w := newNS(t)
	nsRails(w, "direct")
	w.load()
	w.run(nsQ{shape: "E", name: "rails direct: one rail leaf", dead: []string{"RL1"}, got: "G1=down G2=down",
		real: "G1 and G2 lose one rail of four: they run slower (degraded), they are not down", cause: gapModel})
	w.run(nsQ{shape: "E", name: "rails direct: upstream of a server", up: "G1", got: "RL1=spof RL2=spof RL3=spof RL4=spof",
		real: "no single rail is a single point of failure for the server", cause: gapModel})
}

// With the members being the leaf-side ports the model can say it today. A leaf and a NIC port both end a
// member, and min_alive says how many rails the work needs.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesERailsAsAGroupOfFarPortsWorkToday(t *testing.T) {
	w := newNS(t)
	nsRails(w, "far")
	w.load()
	w.run(nsQ{shape: "E", name: "rails far ports: one rail leaf", dead: []string{"RL1"}, got: "G1=exposed_direct G2=exposed_direct"})
	w.run(nsQ{shape: "E", name: "rails far ports: two rail leaves", dead: []string{"RL1", "RL2"}, got: "G1=down G2=down adapter-G1=down adapter-G2=down rails-G1=down rails-G2=down"})
	w.run(nsQ{shape: "E", name: "rails far ports: one NIC port of a server", dead: []string{"G1>nic-RL3"}, got: "G1=exposed_direct"})
	w.run(nsQ{shape: "E", name: "rails far ports: upstream of a server", up: "G1", got: "RL1=exposed_direct RL2=exposed_direct RL3=exposed_direct RL4=exposed_direct adapter-G1=spof"})
}

// A group of the rail leaves themselves, shared by every server of the pod, is the shortest way to say it,
// and the same answers come out. It needs one binding: a server may uplink to a pair-type group.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesERailsAsAGroupOfLeavesWithTheFix(t *testing.T) {
	std := newNS(t)
	nsRails(std, "direct")
	std.load()
	if std.nsLinkOK("E", "a server uplinks to a group of devices", "UPLINKED_VIA", "G1", "RL1") != true {
		t.Fatal("a server may uplink to one device")
	}
	w := newNSVariant(t, nsAdd{link: "UPLINKED_VIA", from: "PhysicalServer", to: "HaPair"})
	nsRails(w, "group")
	w.load()
	w.run(nsQ{shape: "E+", name: "rails group: one rail leaf", dead: []string{"RL1"}, got: "G1=exposed_direct G2=exposed_direct"})
	w.run(nsQ{shape: "E+", name: "rails group: two rail leaves", dead: []string{"RL1", "RL2"}, got: "G1=down G2=down rails=down"})
}

// The back-end, the storage network and the out-of-band network are all "network" to the calculation: the
// property network_role of UPLINKED_VIA is not read, so a server that loses only its management network is
// reported down, not unmanageable.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesEThreeNetworksAreOneChannel(t *testing.T) {
	w := newNS(t)
	w.sw("FE", "ST", "OOB")
	w.srv("G1")
	w.link("UPLINKED_VIA", "G1", "FE")
	w.linkWith("UPLINKED_VIA", "G1", "ST", attrNetworkRole, "storage")
	w.linkWith("UPLINKED_VIA", "G1", "OOB", attrNetworkRole, "management")
	w.load()
	w.run(nsQ{shape: "E", name: "front-end switch", dead: []string{"FE"}, got: "G1=down"})
	w.run(nsQ{shape: "E", name: "storage switch (role storage)", dead: []string{"ST"}, got: "G1=down",
		real: "G1 runs but loses its storage: the storage channel, not the whole server", cause: gapModel})
	w.run(nsQ{shape: "E", name: "out-of-band switch (role management)", dead: []string{"OOB"}, got: "G1=down",
		real: "G1 runs, only its management is lost: unmanageable", cause: gapModel})
}

// A breakout cable: one port of 400 Gb/s that splits in four channels of 100 Gb/s, each to a server. A channel
// is a port that runs on the parent port, so the parent ends the four.
//
// [REQ-300]
func TestNetworkShapesEBreakoutChannelsFollowTheirParentPort(t *testing.T) {
	w := newNS(t)
	w.sw("LF")
	parent := w.ifc("LF", "p1")
	w.skip["Interface"] = true
	var servers []string
	for i := 1; i <= 4; i++ {
		ch := w.obj("Interface", "LF>p1/"+string(rune('0'+i)), "LF", itFact("interface_kind", "breakout_channel"), itFact("breakout_channel_id", int64(i)))
		w.part(ch, "LF")
		w.link("RUNS_ON", ch, parent)
		s := w.srv("bs" + string(rune('0'+i)))
		w.link("UPLINKED_VIA", s, ch)
		servers = append(servers, s)
	}
	w.load()
	w.run(nsQ{shape: "E", name: "breakout: the parent port", dead: []string{parent}, got: "bs1=down bs2=down bs3=down bs4=down"})
	w.run(nsQ{shape: "E", name: "breakout: one channel", dead: []string{"LF>p1/2"}, got: "bs2=down"})
	w.run(nsQ{shape: "E", name: "breakout: the leaf", dead: []string{"LF"}, got: "bs1=down bs2=down bs3=down bs4=down"})
}

// nsOOB builds a server with a management controller, one out-of-band switch that the controller reaches, and
// a data switch that the server reaches.
func nsOOB(w *nsWorld) {
	w.sw("DATA", "OOBSW")
	w.srv("sv")
	w.obj("Bmc", "bmc-sv", "")
	w.part("bmc-sv", "sv")
	w.link("MANAGED_BY", "sv", "bmc-sv")
	w.link("UPLINKED_VIA", "sv", "DATA")
}

// [REQ-300]
func TestNetworkShapesGOutOfBandSwitchLosesOnlyManagement(t *testing.T) {
	std := newNS(t)
	nsOOB(std)
	std.load()
	if std.nsLinkOK("G", "a management controller uplinks to a switch", "UPLINKED_VIA", "bmc-sv", "OOBSW") {
		t.Fatal("a controller may now uplink to a switch: the check changed, update the shape")
	}
	std.link("UPLINKED_VIA", "sv", "OOBSW") // the only way left to say that the server needs the management network
	std.load()
	std.run(nsQ{shape: "G", name: "out-of-band switch, as the model is", dead: []string{"OOBSW"}, got: "bmc-sv=down sv=down",
		real: "sv runs and carries data: it is unmanageable, not down", cause: gapModel})
	w := newNSVariant(t, nsAdd{link: "UPLINKED_VIA", from: "Bmc", to: "NetworkDevice"})
	nsOOB(w)
	w.link("UPLINKED_VIA", "bmc-sv", "OOBSW")
	w.load()
	w.skip["Bmc"] = true
	w.run(nsQ{shape: "G+", name: "out-of-band switch, with the fix", dead: []string{"OOBSW"}, got: "sv=unmanageable"})
	w.run(nsQ{shape: "G+", name: "data switch, with the fix", dead: []string{"DATA"}, got: "sv=down"})
	w.run(nsQ{shape: "G+", name: "the controller, with the fix", dead: []string{"bmc-sv"}, got: "sv=unmanageable"})
}

// nsController builds a controller cluster of three instances that need two for a quorum, each on its own
// operating system, and a leaf and a spine that the cluster manages. The controllers run on servers.
func nsController(w *nsWorld) {
	w.sw("LEAF", "SPINE")
	var inst []string
	for _, n := range nsNames("c", 3) {
		w.srv("host-" + n)
		w.obj("OperatingSystem", "os-"+n, "")
		w.link("RUNS_ON", "os-"+n, "host-"+n)
		inst = append(inst, w.obj("SoftwareInstance", "ctl-"+n, "os-"+n, itFact("software_kind", "other"), itFact("instance_name", n)))
		w.link("RUNS_ON", "ctl-"+n, "os-"+n)
	}
	w.group("QuorumGroup", "ctl-quorum", 2, "ctl-c1")
	w.member("ctl-quorum", inst...)
	w.link("MANAGED_BY", "LEAF", "ctl-quorum")
	w.link("MANAGED_BY", "SPINE", "ctl-quorum")
}

// [REQ-300] [REQ-301]
func TestNetworkShapesGControllerClusterLosesOnlyManagement(t *testing.T) {
	std := newNS(t)
	std.sw("LEAF")
	std.group("QuorumGroup", "q", 1, "LEAF")
	std.load()
	if std.nsLinkOK("G", "a switch is managed by a controller cluster", "MANAGED_BY", "LEAF", "q") {
		t.Fatal("a switch may now be managed by a quorum group: the check changed, update the shape")
	}
	std.run(nsQ{shape: "G", name: "controllers: no way to say the switch is managed by them", dead: []string{"LEAF"}, got: "",
		real: "nothing depends on LEAF here: the question can only be asked once a switch can be managed by a controller group", cause: gapModel})
	w := newNSVariant(t, nsAdd{link: "MANAGED_BY", from: "NetworkDevice", to: "QuorumGroup"})
	nsController(w)
	w.load()
	w.skip["OperatingSystem"] = true
	w.run(nsQ{shape: "G+", name: "controllers: one instance of three", dead: []string{"ctl-c1"}, got: ""})
	w.run(nsQ{shape: "G+", name: "controllers: quorum lost, the data path stays", dead: []string{"ctl-c1", "ctl-c2"}, got: "LEAF=unmanageable SPINE=unmanageable ctl-quorum=down"})
	w.run(nsQ{shape: "G+", name: "controllers: the server of one instance", dead: []string{"host-c1"}, got: "ctl-c1=down"})
	w.run(nsQ{shape: "G+", name: "controllers: upstream of a switch", up: "LEAF", got: ""})
}
