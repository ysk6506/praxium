package query

import "testing"

// Shape H: the physical layer (transceivers, cables, patch panels, members of a LAG, bonding of a server).
// Shape L: the services that names, time and addresses come from.

// nsLinks builds two switches that are joined by a LAG of two links. Each link is two ports (the one on the
// first switch is a member), each with a transceiver, and a cable between them. A server bonds two ports to
// the first switch. When viaCable is set, the ports of the first switch run on their cable (not in the model).
func nsLinks(w *nsWorld, viaCable bool) {
	w.sw("SA", "SB")
	w.group("Lag", "po1", 1, "SA", itFact("lag_kind", "lacp"))
	for _, n := range []string{"1", "2"} {
		pa := w.ifc("SA", "to-SB-"+n)
		pb := w.ifc("SB", "to-SA-"+n)
		x := w.obj("Transceiver", "xcvr-"+n, pa)
		w.part(x, pa)
		c := w.obj("Cable", "cable-"+n, "", itFact("label", "c"+n))
		w.link("TERMINATES_AT", c, pa)
		w.link("TERMINATES_AT", c, pb)
		w.link("CABLED_TO", pa, pb)
		w.member("po1", pa)
		if viaCable {
			w.link("RUNS_ON", pa, c)
			w.link("RUNS_ON", pb, c)
		}
	}
	w.link("UPLINKED_VIA", "SA", "po1")
	w.srv("sv")
	w.obj("NetworkAdapter", "nic-sv", "sv")
	w.part("nic-sv", "sv")
	w.group("Lag", "bond0", 1, "sv", itFact("lag_kind", "active_backup"))
	for _, n := range []string{"p0", "p1"} {
		p := w.obj("Interface", "sv>"+n, "nic-sv")
		w.part(p, "nic-sv")
		w.member("bond0", p)
	}
	w.link("UPLINKED_VIA", "sv", "bond0")
	w.srv("single")
	w.link("UPLINKED_VIA", "single", "SA")
}

// [REQ-300] [REQ-301]
func TestNetworkShapesHPhysicalLayer(t *testing.T) {
	w := newNS(t)
	nsLinks(w, false)
	w.load()
	w.skip["Interface"] = true
	w.skip["Cable"] = true
	w.skip["NetworkAdapter"] = true
	w.run(nsQ{shape: "H", name: "transceiver of one LAG member", dead: []string{"xcvr-1"}, got: "SA=exposed_direct single=exposed_inherited"})
	w.run(nsQ{shape: "H", name: "member port of the LAG", dead: []string{"SA>to-SB-1"}, got: "SA=exposed_direct single=exposed_inherited"})
	w.run(nsQ{shape: "H", name: "cable of one LAG member", dead: []string{"cable-1"}, got: "",
		real: "the member loses its link: po1 has no slack left, SA is exposed_direct", cause: gapModel})
	w.run(nsQ{shape: "H", name: "both cables of the LAG", dead: []string{"cable-1", "cable-2"}, got: "",
		real: "po1 is down and SA loses its uplink: SA and what is on it are down", cause: gapModel})
	w.run(nsQ{shape: "H", name: "one port of the bonded server (active-backup)", dead: []string{"sv>p0"}, got: "sv=exposed_direct"})
	w.run(nsQ{shape: "H", name: "both ports of the bonded server", dead: []string{"sv>p0", "sv>p1"}, got: "bond0=down sv=down"})
	w.run(nsQ{shape: "H", name: "the switch of the bonded server", dead: []string{"SA"}, got: "po1=down single=down",
		real: "sv (bonded to SA only here) is down, as is single", cause: gapGuidance})
	w.run(nsQ{shape: "H", name: "switch of a server with one cable", dead: []string{"SA"}, got: "po1=down single=down"})
}

// The members of a LAG are one object each, and the model gives a cable and a patch panel no way to take a
// port with them. With a binding that says a port runs on its cable (a stand-in for a new link type that
// means "the port needs the cable"), a dead cable is found.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesHCableWithTheFix(t *testing.T) {
	std := newNS(t)
	nsLinks(std, false)
	std.load()
	if std.nsLinkOK("H", "a port needs its cable", "RUNS_ON", "SA>to-SB-1", "cable-1") {
		t.Fatal("a port may now run on a cable: the check changed, update the shape")
	}
	w := newNSVariant(t, nsAdd{link: "RUNS_ON", from: "Interface", to: "Cable"})
	nsLinks(w, true)
	w.load()
	w.skip["Interface"] = true
	w.skip["Cable"] = true
	w.skip["NetworkAdapter"] = true
	w.run(nsQ{shape: "H+", name: "cable of one LAG member, with the fix", dead: []string{"cable-1"}, got: "SA=exposed_direct single=exposed_inherited"})
	w.run(nsQ{shape: "H+", name: "both cables of the LAG, with the fix", dead: []string{"cable-1", "cable-2"}, got: "SA=down po1=down single=down"})
}

// nsNames3 builds a name service (two DNS servers), a time server and an application that needs them. Each
// server is a software instance on an operating system on a physical server.
func nsServices(w *nsWorld) {
	for _, n := range []string{"d1", "d2", "t1", "a1"} {
		w.srv("h-" + n)
		w.obj("OperatingSystem", "os-"+n, "")
		w.link("RUNS_ON", "os-"+n, "h-"+n)
	}
	for _, n := range []string{"d1", "d2"} {
		w.obj("SoftwareInstance", "dns-"+n, "os-"+n, itFact("software_kind", "dns_server"), itFact("instance_name", n))
		w.link("RUNS_ON", "dns-"+n, "os-"+n)
	}
	w.obj("SoftwareInstance", "ntp-t1", "os-t1", itFact("software_kind", "ntp_server"), itFact("instance_name", "t1"))
	w.link("RUNS_ON", "ntp-t1", "os-t1")
	w.obj("SoftwareInstance", "app-a1", "os-a1", itFact("software_kind", "app_server"), itFact("instance_name", "a1"))
	w.link("RUNS_ON", "app-a1", "os-a1")
	w.obj("DnsZone", "zone", "", itFact("zone_name", "example.test"), itFact("visibility", "internal"))
}

// [REQ-300] [REQ-301]
func TestNetworkShapesLNameAndTimeServices(t *testing.T) {
	probe := newNS(t)
	nsServices(probe)
	probe.load()
	if probe.nsLinkOK("L", "an operating system needs the name service", "DEPENDS_ON", "os-a1", "zone") {
		t.Fatal("an operating system may now depend on a zone: the check changed, update the shape")
	}
	w := newNS(t)
	nsServices(w)
	w.link("RUNS_ON", "zone", "dns-d1")
	w.link("DEPENDS_ON", "app-a1", "zone")
	w.link("DEPENDS_ON", "app-a1", "ntp-t1")
	w.load()
	w.skip["OperatingSystem"] = true
	w.run(nsQ{shape: "L", name: "the DNS server that serves the zone", dead: []string{"h-d1"}, got: "app-a1=down dns-d1=down zone=down"})
	w.run(nsQ{shape: "L", name: "the time server (a soft dependency in reality)", dead: []string{"h-t1"}, got: "app-a1=down ntp-t1=down",
		real: "the application keeps running and drifts in time: degraded, not down", cause: gapModel})
}

// A zone served by two DNS servers cannot be said: RUNS_ON allows one target. The zone is then tied to one
// server, and losing the other does nothing, while losing that one takes the zone down, where reality has the
// other server answer.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesLZoneServedByTwoServersCannotBeSaid(t *testing.T) {
	w := newNS(t)
	nsServices(w)
	w.link("RUNS_ON", "zone", "dns-d1")
	w.link("DEPENDS_ON", "app-a1", "zone")
	w.load()
	if w.nsLinkOK("L", "a zone runs on a second DNS server", "RUNS_ON", "zone", "dns-d2") {
		t.Fatal("a zone may now run on two instances: the check changed, update the shape")
	}
	w.skip["OperatingSystem"] = true
	w.run(nsQ{shape: "L", name: "two DNS servers: the one the zone is tied to dies", dead: []string{"h-d1"}, got: "app-a1=down dns-d1=down zone=down",
		real: "the zone is still served by the other: the application is exposed_direct, not down", cause: gapModel})
	w.run(nsQ{shape: "L", name: "two DNS servers: the other dies", dead: []string{"h-d2"}, got: "dns-d2=down",
		real: "the zone loses its redundancy: the application is exposed_direct", cause: gapModel})
}
