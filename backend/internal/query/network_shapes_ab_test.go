package query

import "testing"

// Shape A: the three tiers (core, distribution, access) with a gateway pair, and a modular chassis.
// Shape B: two devices used as one (a pair with a peer link) and stacks.

// nsHierarchy builds core C1 C2, distribution D1 D2 that are the gateway pair (HSRP or VRRP), three access
// switches that uplink to the gateway pair, and a server on each of two of them. The spanning tree needs no
// object: which uplink forwards is a state, and either uplink carries the access switch.
func nsHierarchy(t *testing.T) *nsWorld {
	w := newNS(t)
	w.sw("C1", "C2", "D1", "D2", "A1", "A2", "A3")
	w.group("HaPair", "core-pair", 1, "C1")
	w.member("core-pair", "C1", "C2")
	w.group("HaPair", "gw-pair", 1, "D1")
	w.member("gw-pair", "D1", "D2")
	w.link("UPLINKED_VIA", "D1", "core-pair")
	w.link("UPLINKED_VIA", "D2", "core-pair")
	for _, a := range []string{"A1", "A2", "A3"} {
		w.link("UPLINKED_VIA", a, "gw-pair")
	}
	for i, a := range []string{"A1", "A2"} {
		s := w.srv("sv" + string(rune('1'+i)))
		w.link("UPLINKED_VIA", s, a)
	}
	w.load()
	return w
}

// [REQ-300] [REQ-301]
func TestNetworkShapesAThreeTiers(t *testing.T) {
	w := nsHierarchy(t)
	w.run(nsQ{shape: "A", name: "access switch", dead: []string{"A1"}, got: "sv1=down"})
	w.run(nsQ{shape: "A", name: "one distribution switch (gateway)", dead: []string{"D1"}, got: "A1=exposed_direct A2=exposed_direct A3=exposed_direct sv1=exposed_inherited sv2=exposed_inherited"})
	w.run(nsQ{shape: "A", name: "both distribution switches", dead: []string{"D1", "D2"}, got: "A1=down A2=down A3=down gw-pair=down sv1=down sv2=down"})
	w.run(nsQ{shape: "A", name: "one core switch", dead: []string{"C1"}, got: "D1=exposed_direct D2=exposed_direct",
		real: "D1 D2 exposed_direct, and A1 A2 A3 sv1 sv2 exposed_inherited: one more core failure takes the whole campus down", cause: gapMeaning})
	w.run(nsQ{shape: "A", name: "both core switches", dead: []string{"C1", "C2"}, got: "A1=down A2=down A3=down D1=down D2=down core-pair=down gw-pair=down sv1=down sv2=down"})
	w.run(nsQ{shape: "A", name: "upstream of a server", up: "sv1", got: "A1=spof D1=exposed_inherited D2=exposed_inherited",
		real: "A1=spof, D1 D2 C1 C2 exposed_inherited (each leaves one core switch standing)", cause: gapMeaning})
}

// nsChassis builds a modular core chassis: two line cards that carry the two members of a LAG to a distribution
// switch, and two supervisors. The standard model has no type for a supervisor and no way to put a line card in
// a group, so the supervisors are line cards (slot "sup1", "sup2") that are only parts of the chassis.
func nsChassis(w *nsWorld, supervisorGroup bool) {
	w.sw("CH", "D1")
	for _, lc := range []string{"lc1", "lc2", "sup1", "sup2"} {
		w.obj("LineCard", lc, "CH", itFact("slot", lc))
		if supervisorGroup && lc[0] == 's' {
			continue // a supervisor is a part of the chassis through the pair, not on its own
		}
		w.part(lc, "CH")
	}
	w.group("Lag", "po-CH-D1", 1, "CH", itFact("lag_kind", "lacp"))
	for _, lc := range []string{"lc1", "lc2"} {
		p := w.obj("Interface", "CH>"+lc+">1", lc)
		w.part(p, lc)
		w.link("RUNS_ON", p, lc)
		w.member("po-CH-D1", p)
	}
	w.link("UPLINKED_VIA", "D1", "po-CH-D1")
	if supervisorGroup {
		w.group("HaPair", "sup-pair", 1, "CH")
		w.member("sup-pair", "sup1", "sup2")
		w.link("PART_OF", "sup-pair", "CH")
	}
}

// [REQ-300] [REQ-301]
func TestNetworkShapesAModularChassis(t *testing.T) {
	w := newNS(t)
	nsChassis(w, false)
	w.load()
	if w.nsLinkOK("A", "line card is a member of a group", "MEMBER_OF", "sup1", "po-CH-D1") {
		t.Fatal("a line card became a member of a LAG: the check changed, update the shape")
	}
	w.skip["Interface"] = true
	w.run(nsQ{shape: "A", name: "one line card", dead: []string{"lc1"}, got: "CH=degraded D1=exposed_direct"})
	w.run(nsQ{shape: "A", name: "both line cards", dead: []string{"lc1", "lc2"}, got: "CH=degraded D1=down po-CH-D1=down"})
	w.run(nsQ{shape: "A", name: "one supervisor", dead: []string{"sup1"}, got: "CH=degraded",
		real: "CH keeps working with its redundancy lost: whatever depends on CH is exposed_direct", cause: gapModel})
	w.run(nsQ{shape: "A", name: "both supervisors", dead: []string{"sup1", "sup2"}, got: "CH=degraded",
		real: "CH is down, so is every port on it: D1 loses po-CH-D1 and CH's other dependents", cause: gapModel})
}

// With the fix the model needs (a line card may be a member of a pair, and the pair is a hard part of the
// chassis) the same graph answers as reality does. The fix is applied to a copy of the model in memory.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesAModularChassisWithTheFixAnswersRight(t *testing.T) {
	w := newNSVariant(t, nsAdd{link: "MEMBER_OF", from: "LineCard", to: "HaPair"})
	nsChassis(w, true)
	w.load()
	w.run(nsQ{shape: "A+", name: "one supervisor, with the fix", dead: []string{"sup1"}, got: "",
		real: "CH keeps working with its redundancy lost: CH is exposed_direct and what depends on CH exposed_inherited", cause: gapMeaning})
	w.run(nsQ{shape: "A+", name: "both supervisors, with the fix", dead: []string{"sup1", "sup2"}, got: "CH=down D1=down lc1=down lc2=down po-CH-D1=down sup-pair=down"})
}

// nsPair builds a pair of switches that are used as one (MLAG, vPC, VSX): a domain of the two with a peer link,
// a server on both of them, a server on only the first, and a server on only the second.
func nsPair(t *testing.T, kind string) *nsWorld {
	w := newNS(t)
	w.sw("M1", "M2")
	w.set(kind, "pair", []string{"M1", "M2"}, itFact("min_alive", int64(1)))
	w.member("pair", "M1", "M2")
	w.group("Lag", "peer", 1, "M1", itFact("lag_kind", "lacp"))
	for _, m := range []string{"M1", "M2"} {
		w.member("peer", w.ifc(m, "peer1"), w.ifc(m, "peer2"))
	}
	w.srv("both")
	w.srv("only1")
	w.srv("only2")
	return w
}

// [REQ-300] [REQ-301]
func TestNetworkShapesBPairOfDevices(t *testing.T) {
	w := nsPair(t, "MlagDomain")
	w.link("USES_PEER_LINK", "pair", "peer")
	w.link("UPLINKED_VIA", "both", "pair")
	w.link("UPLINKED_VIA", "only1", "M1")
	w.link("UPLINKED_VIA", "only2", "M2")
	w.load()
	w.run(nsQ{shape: "B", name: "pair: one switch", dead: []string{"M1"}, got: "both=exposed_direct only1=down"})
	w.run(nsQ{shape: "B", name: "pair: both switches", dead: []string{"M1", "M2"}, got: "both=down only1=down only2=down pair=down peer=down"})
	w.run(nsQ{shape: "B", name: "pair: peer link lost (all its ports)", dead: []string{"M1>peer1", "M1>peer2", "M2>peer1", "M2>peer2"}, got: "pair=degraded peer=down",
		real: "the secondary switch suspends its member ports: dual-homed servers keep one path (exposed_direct)", cause: gapMeaning})
	w.run(nsQ{shape: "B", name: "pair: upstream of the dual-homed server", up: "both", got: "M1=exposed_direct M2=exposed_direct"})
}

// The pair and the stack differ in what a failure is, not in how the calculation reads them: with the same
// members and the same links the answers are the same, because the calculation reads the group, not its type.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesBStackReadsLikeAPairAndNeedsALinkToBeUsed(t *testing.T) {
	pair := nsPair(t, "MlagDomain")
	pair.link("UPLINKED_VIA", "both", "pair")
	pair.load()
	if pair.nsLinkOK("B", "server uplinks to a stack", "UPLINKED_VIA", "both", "pair") != true {
		t.Fatal("the pair is a valid uplink target")
	}
	stack := newNS(t)
	stack.sw("W1", "W2", "W3")
	stack.group("VirtualChassis", "stk", 1, "W1", itFact("stack_protocol", "ring"))
	stack.member("stk", "W1", "W2", "W3")
	stack.srv("sv")
	stack.load()
	if stack.nsLinkOK("B", "server uplinks to a stack", "UPLINKED_VIA", "sv", "stk") {
		t.Fatal("a server may now uplink to a stack: the check changed, update the shape")
	}
	if stack.nsLinkOK("B", "switch uplinks to a stack", "UPLINKED_VIA", "W1", "stk") {
		t.Fatal("a switch may now uplink to a stack: the check changed, update the shape")
	}
}

// With the fix (servers and switches may uplink to a stack, as they may to a pair) one question of each shape
// is answered; the third switch is what shows a stack of three losing members one by one.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesBStackWithTheFix(t *testing.T) {
	w := newNSVariant(t, nsAdd{link: "UPLINKED_VIA", from: "PhysicalServer", to: "VirtualChassis"})
	w.sw("W1", "W2", "W3")
	w.group("VirtualChassis", "stk", 1, "W1", itFact("stack_protocol", "ring"))
	w.member("stk", "W1", "W2", "W3")
	w.srv("sv")
	w.link("UPLINKED_VIA", "sv", "stk")
	w.load()
	w.run(nsQ{shape: "B+", name: "stack of three: one member", dead: []string{"W2"}, got: "sv=degraded"})
	w.run(nsQ{shape: "B+", name: "stack of three: two members", dead: []string{"W1", "W2"}, got: "sv=exposed_direct"})
	w.run(nsQ{shape: "B+", name: "stack of three: all members", dead: []string{"W1", "W2", "W3"}, got: "stk=down sv=down"})
	w.run(nsQ{shape: "B+", name: "stack: its control plane (the group itself)", dead: []string{"stk"}, got: "sv=down"})
}

// A pair of two read as a stack of two gives the same answers as the pair: the type of the group is not read.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesBPairAndStackOfTwoAnswerTheSame(t *testing.T) {
	pair := nsPair(t, "MlagDomain")
	pair.link("UPLINKED_VIA", "both", "pair")
	pair.load()
	stack := newNSVariant(t, nsAdd{link: "UPLINKED_VIA", from: "PhysicalServer", to: "VirtualChassis"})
	stack.sw("M1", "M2") // the peer link and the single-homed servers are left out: only the group is compared
	stack.group("VirtualChassis", "pair", 1, "M1", itFact("stack_protocol", "ring"))
	stack.member("pair", "M1", "M2")
	stack.srv("both")
	stack.link("UPLINKED_VIA", "both", "pair")
	stack.load()
	for _, dead := range [][]string{{"M1"}, {"M2"}, {"M1", "M2"}, {"pair"}} {
		a := pair.ask(ImpactInput{Dead: pair.tp.itIDs(dead...)}).res
		b := stack.ask(ImpactInput{Dead: stack.tp.itIDs(dead...)}).res
		if a["both"] != b["both"] || a["pair"] != b["pair"] {
			t.Fatalf("%v: pair %q %q, stack %q %q", dead, a["both"], a["pair"], b["both"], b["pair"])
		}
		t.Logf("NSQ|B|pair and stack of two, dead %v|right|", dead)
	}
}

// Two access switches that are cabled to each other and each to one distribution switch (a ring that the
// spanning tree opens). Each is also an uplink of the other, so the groups can only say "D or the other
// access switch". When both distribution switches are gone nothing reaches the core, but each access switch
// counts the other as a live uplink: the dependency calculation cannot see it, which is what the connectivity
// calculation of kg-queries.md 5.3 is for. The anchor there would be the core switch.
//
// [REQ-300] [REQ-301]
func TestNetworkShapesAAccessRingNeedsConnectivity(t *testing.T) {
	w := newNS(t)
	w.sw("CORE", "D1", "D2", "A1", "A2")
	w.group("HaPair", "up-A1", 1, "A1")
	w.member("up-A1", "D1", "A2")
	w.group("HaPair", "up-A2", 1, "A2")
	w.member("up-A2", "D2", "A1")
	w.link("UPLINKED_VIA", "A1", "up-A1")
	w.link("UPLINKED_VIA", "A2", "up-A2")
	w.srv("sv")
	w.link("UPLINKED_VIA", "sv", "A1")
	for _, e := range [][2]string{{"CORE", "D1"}, {"CORE", "D2"}, {"D1", "A1"}, {"D2", "A2"}, {"A1", "A2"}} {
		w.link("ADJACENT_TO", e[0], e[1])
	}
	w.load()
	w.run(nsQ{shape: "A", name: "ring: one distribution switch", dead: []string{"D1"}, got: "A1=exposed_direct sv=exposed_inherited"})
	w.run(nsQ{shape: "A", name: "ring: both distribution switches", dead: []string{"D1", "D2"}, got: "A1=exposed_direct A2=exposed_direct sv=exposed_inherited",
		real: "A1 A2 sv down: no path to the core is left (each access switch is only held up by the other)", cause: gapConnectivity})
}
