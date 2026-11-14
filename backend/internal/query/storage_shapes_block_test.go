package query

import "testing"

// itBlockArray builds configuration A: a block array with two controllers (an HA pair), two drive shelves, two
// RAID groups with a pool each, three volumes, and below it a hypervisor cluster that uses one volume as a
// datastore. The SAN is two fabrics; each host reaches both through a group (see itBlockFabric).
//
//	arr (StorageArray) <- ctlA, ctlB (ArrayController, PART_OF) ; ha (HaPair, members ctlA ctlB, PART_OF arr)
//	shelf1 (d1 d2 d3 d7 d8) shelf2 (d4 d5 d6 d9 d10): Drive PART_OF shelf and PART_OF arr
//	rg1 (RaidGroup, d1..d6, RAID6 -> min_alive 4) <- pool1 <- vol1 vol2 ; rg2 (d7..d10, RAID5 -> 3) <- pool2 <- vol3
//	vol1 vol2 vol3 RUNS_ON ha ; ds BACKED_BY vol1 ; vm HOMED_ON ds and RUNS_ON host
func itBlockArray(t *testing.T, loose ...bool) *shape {
	s := newShape(t, "A")
	s.loose = len(loose) > 0 && loose[0]
	s.add("StorageArray", "arr", "", itFact("array_kind", "block"))
	s.addAll("ArrayController", "arr", "ctlA", "ctlB")
	s.link("PART_OF", "arr", "ctlA", "ctlB")
	s.group("HaPair", "ha", "arr", "active_active", 1, "ctlA", "ctlB")
	s.groupOf("arr", "ha")
	s.add("Chassis", "shelf1", "", itFact("chassis_type", "shelf"))
	s.add("Chassis", "shelf2", "", itFact("chassis_type", "shelf"))
	for _, d := range []string{"d1", "d2", "d3", "d7", "d8"} {
		s.add("Drive", d, "")
		s.link("PART_OF", "shelf1", d)
	}
	for _, d := range []string{"d4", "d5", "d6", "d9", "d10"} {
		s.add("Drive", d, "")
		s.link("PART_OF", "shelf2", d)
	}
	s.link("PART_OF", "arr", "d1", "d2", "d3", "d4", "d5", "d6", "d7", "d8", "d9", "d10")
	s.group("RaidGroup", "rg1", "arr", "raid_parity", 4, "d1", "d2", "d3", "d4", "d5", "d6")
	s.group("RaidGroup", "rg2", "arr", "raid_parity", 3, "d7", "d8", "d9", "d10")
	s.groupOf("arr", "rg1", "rg2")
	s.add("StoragePool", "pool1", "arr")
	s.add("StoragePool", "pool2", "arr")
	s.link("RUNS_ON", "arr", "pool1", "pool2")
	s.link("BACKED_BY", "rg1", "pool1")
	s.link("BACKED_BY", "rg2", "pool2")
	for _, v := range []string{"vol1", "vol2", "vol3"} {
		s.add("StorageVolume", v, "ha")
		s.link("RUNS_ON", "ha", v)
	}
	s.link("BACKED_BY", "pool1", "vol1", "vol2")
	s.link("BACKED_BY", "pool2", "vol3")
	s.add("VirtualizationManager", "vmgr", "")
	s.add("VirtualDatacenter", "vdc", "vmgr")
	s.add("Datastore", "ds", "vdc")
	s.link("BACKED_BY", "vol1", "ds")
	s.add("PhysicalServer", "srv1", "")
	s.add("HypervisorHost", "host1", "")
	s.link("RUNS_ON", "srv1", "host1")
	s.add("VirtualMachine", "vm", "")
	s.link("RUNS_ON", "host1", "vm")
	s.link("HOMED_ON", "ds", "vm")
	return s
}

// itBlockFabric adds the SAN as two fabrics and a group of them that each host uplinks to (option 4 in the report: the
// fabrics ride the network channel of the host, because no other link lets a host or a datastore stand on a fabric).
func itBlockFabric(s *shape) {
	s.addAll("SanSwitch", "", "fabA", "fabB")
	s.tp.itAddSet("MlagDomain", "sanpair", []string{"fabA", "fabB"}, itFact("min_alive", int64(1)), itFact("mode", "load_shared"))
	s.link("MEMBER_OF", "sanpair", "fabA", "fabB")
	s.link("UPLINKED_VIA", "sanpair", "host1")
}

// A: the controllers, drives, shelves and RAID groups of the array, without the SAN.
func TestStorageShapeBlockArrayInsideTheArray(t *testing.T) {
	s := itBlockArray(t)
	s.mustLoad()
	s.run(
		q{name: "one controller", dead: []string{"ctlA"}, got: []string{"ds=exposed_inherited", "vm=exposed_inherited", "vol1=exposed_direct", "vol2=exposed_direct", "vol3=exposed_direct"}},
		q{name: "both controllers", dead: []string{"ctlA", "ctlB"},
			got: []string{"arr=down", "d10=down", "d1=down", "d2=down", "d3=down", "d4=down", "d5=down", "d6=down", "d7=down", "d8=down", "d9=down", "ds=down", "ha=down", "pool1=down", "pool2=down", "rg1=down", "rg2=down", "shelf1=degraded", "shelf2=degraded", "vm=down", "vol1=down", "vol2=down", "vol3=down"}},
		q{name: "one drive", dead: []string{"d1"}, got: []string{"arr=degraded", "pool1=degraded", "shelf1=degraded"}},
		q{name: "two drives of one RAID6 group", dead: []string{"d1", "d2"},
			got: []string{"arr=degraded", "ds=exposed_inherited", "pool1=exposed_direct", "shelf1=degraded", "vm=exposed_inherited", "vol1=exposed_inherited", "vol2=exposed_inherited"}},
	)
}

// A: a RAID group that lost more drives than its parity takes the whole array down, controllers and the other RAID
// group's volume included, because RaidGroup is PART_OF the array and the binding says the array needs it (hard).
// Reality: only the pool and volumes on that group are lost; vol3 and the controllers stay up.
func TestStorageShapeBlockArrayOneRaidGroupLostTakesTheWholeArray(t *testing.T) {
	s := itBlockArray(t)
	s.mustLoad()
	all := []string{"arr=down", "ctlA=down", "ctlB=down", "d10=down", "d3=down", "d5=down", "d6=down", "d7=down", "d8=down", "d9=down", "ds=down", "ha=down",
		"pool1=down", "pool2=down", "rg1=down", "rg2=down", "shelf1=degraded", "shelf2=degraded", "vm=down", "vol1=down", "vol2=down", "vol3=down"}
	real := []string{"ds=down", "pool1=down", "rg1=down", "vm=down", "vol1=down", "vol2=down"}
	s.run(
		q{name: "three drives of one RAID6 group", dead: []string{"d1", "d2", "d4"}, got: all, real: real, gap: "b"},
	)
	s.checkBindings(bound{link: "PART_OF", from: "RaidGroup", to: "StorageArray", allowed: true})
}

// A, loose: the same question when the RAID groups and the HA pair are not linked as parts of the array. Only the pool and
// volumes on the lost RAID group go down, which is the real answer. The array and its controllers are not told that a
// group is gone, and the array does not need its HA pair any more (the volumes still run on the pair).
func TestStorageShapeBlockArrayWithoutThePartOfLinkOfTheGroups(t *testing.T) {
	s := itBlockArray(t, true)
	s.cfg = "A-loose"
	s.mustLoad()
	s.run(
		q{name: "three drives of one RAID6 group", dead: []string{"d1", "d2", "d4"},
			got: []string{"arr=degraded", "ds=down", "pool1=down", "rg1=down", "shelf1=degraded", "shelf2=degraded", "vm=down", "vol1=down", "vol2=down"}},
		q{name: "both controllers", dead: []string{"ctlA", "ctlB"}, got: []string{"ds=down", "ha=down", "vm=down", "vol1=down", "vol2=down", "vol3=down"},
			real: []string{"arr=down", "ds=down", "ha=down", "pool1=down", "pool2=down", "vm=down", "vol1=down", "vol2=down", "vol3=down"}, gap: "a"},
	)
}

// A: a shelf that dies takes the drives on it; the RAID groups spread over the shelf are then below their parity.
// The volumes, the datastore and the VM go down as in reality; the array and its controllers are reported down too (gap b above).
func TestStorageShapeBlockArrayOneShelfDown(t *testing.T) {
	s := itBlockArray(t)
	s.mustLoad()
	got := []string{"arr=down", "ctlA=down", "ctlB=down", "d10=down", "d1=down", "d2=down", "d3=down", "d4=down", "d5=down", "d6=down", "d7=down", "d8=down", "d9=down",
		"ds=down", "ha=down", "pool1=down", "pool2=down", "rg1=down", "rg2=down", "shelf2=degraded", "vm=down", "vol1=down", "vol2=down", "vol3=down"}
	real := []string{"d1=down", "d2=down", "d3=down", "d7=down", "d8=down", "ds=down", "pool1=down", "pool2=down", "rg1=down", "rg2=down", "vm=down", "vol1=down", "vol2=down", "vol3=down"}
	s.run(q{name: "one shelf", dead: []string{"shelf1"}, got: got, real: real, gap: "b"})
}

// A: the two fabrics ride the network channel of the host. One fabric leaves the host exposed, as it should; both
// fabrics take the VM down as they should, but through a host that is reported down (it is up and cannot reach its
// storage), and the datastore and the array are not reported at all (no link lets them stand on a fabric).
func TestStorageShapeBlockArrayFabricsThroughTheHost(t *testing.T) {
	s := itBlockArray(t)
	itBlockFabric(s)
	s.mustLoad()
	s.run(
		q{name: "one fabric", dead: []string{"fabA"}, got: []string{"host1=exposed_direct", "vm=exposed_inherited"}},
		q{name: "both fabrics", dead: []string{"fabA", "fabB"}, got: []string{"host1=down", "sanpair=down", "vm=down"},
			real: []string{"ds=down", "vm=down"}, gap: "b"},
	)
}

// A: the array uplinks to both fabrics with two links. Two supply links of one channel both have to hold, so one
// fabric takes the array and everything on it down. The array would need a group to stand on (it has none).
func TestStorageShapeBlockArrayFabricsOnTheArrayAreBothRequired(t *testing.T) {
	s := itBlockArray(t)
	s.addAll("SanSwitch", "", "fabA", "fabB")
	s.link("UPLINKED_VIA", "fabA", "arr")
	s.link("UPLINKED_VIA", "fabB", "arr")
	s.mustLoad()
	s.run(q{name: "one fabric", dead: []string{"fabA"},
		got:  []string{"arr=down", "ctlA=down", "ctlB=down", "d10=down", "d1=down", "d2=down", "d3=down", "d4=down", "d5=down", "d6=down", "d7=down", "d8=down", "d9=down", "ds=down", "ha=down", "pool1=down", "pool2=down", "rg1=down", "rg2=down", "shelf1=degraded", "shelf2=degraded", "vm=down", "vol1=down", "vol2=down", "vol3=down"},
		real: []string{"arr=exposed_direct", "ds=exposed_inherited", "vm=exposed_inherited", "vol1=exposed_inherited", "vol2=exposed_inherited", "vol3=exposed_inherited"}, gap: "b"})
}

// A: links that the configuration needs and the model does not allow: nothing can stand on a fabric group but a
// server, a host or a network device, and nothing lets a zone or a masking group matter.
func TestStorageShapeBlockArrayLinksTheModelDoesNotAllow(t *testing.T) {
	s := itBlockArray(t)
	s.checkBindings(
		bound{link: "UPLINKED_VIA", from: "StorageArray", to: "MlagDomain", gap: "b", why: "an array cannot uplink to a group of switches"},
		bound{link: "UPLINKED_VIA", from: "HypervisorHost", to: "MlagDomain", allowed: true},
		bound{link: "BACKED_BY", from: "Datastore", to: "MlagDomain", gap: "b", why: "a datastore cannot stand on a fabric"},
		bound{link: "BACKED_BY", from: "Datastore", to: "RedundancyGroup", gap: "b", why: "a datastore cannot stand on a group of volumes"},
		bound{link: "UPLINKED_VIA", from: "Interface", to: "SanSwitch", gap: "b", why: "a port cannot say which fabric it is cabled to, for the calculation"},
		bound{link: "BACKED_BY", from: "HypervisorHost", to: "SanSwitch", gap: "b", why: "a host has no storage channel to a fabric"},
		bound{link: "MEMBER_OF", from: "SanSwitch", to: "HaPair", gap: "b", why: "SanSwitch is a NetworkDevice, not a Switch"},
		bound{link: "MEMBER_OF", from: "ArrayController", to: "QuorumGroup", gap: "b", why: "a controller can join an HA pair only"},
		bound{link: "PART_OF", from: "Chassis", to: "StorageArray", gap: "b", why: "a shelf cannot be a part of an array"},
	)
}

// A: a zone and a masking group are LogicalGroups: nothing depends on them, so their loss changes nothing.
func TestStorageShapeBlockArrayZoneAndMaskingAreNotDependedOn(t *testing.T) {
	s := itBlockArray(t)
	s.add("Interface", "fcA1", "ctlA")
	s.add("SanZone", "zone1", "arr")
	s.add("InitiatorGroup", "igHosts", "arr")
	s.link("MEMBER_OF", "zone1", "fcA1")
	s.link("MEMBER_OF", "igHosts", "fcA1")
	s.link("EXPORTED_TO", "igHosts", "vol1")
	s.mustLoad()
	s.run(
		q{name: "zone deleted", dead: []string{"zone1"}, got: []string{}, real: []string{"ds=down", "vm=down"}, gap: "b"},
		q{name: "masking group deleted", dead: []string{"igHosts"}, got: []string{}, real: []string{"ds=down", "vm=down"}, gap: "c"},
	)
}

// A: what the VM stands on, upward. rg2 is reported as a single point of the VM although the VM's volume is not on
// it: RaidGroup is a part the array needs (hard), so losing any RAID group loses the array (gap b above). Both
// shelves are single points for this layout, which is right: each holds three drives of the six-drive RAID6 group.
func TestStorageShapeBlockArrayWhatTheVMStandsOn(t *testing.T) {
	s := itBlockArray(t)
	s.mustLoad()
	s.runUp(up{name: "single points of the VM", target: "vm",
		got:  []string{"arr", "ds", "ha", "host1", "pool1", "rg1", "rg2", "shelf1", "shelf2", "srv1", "vol1"},
		real: []string{"arr", "ds", "ha", "host1", "pool1", "rg1", "shelf1", "shelf2", "srv1", "vol1"}, gap: "b"})
}

// itBlockPower adds configuration M to the block array: two rack PDUs, and a pair of power supplies (2N) in the
// controller chassis and in each shelf. The controllers and the array are powered through the chassis group.
func itBlockPower(s *shape) {
	s.addAll("RackPdu", "", "pduA", "pduB")
	s.add("Chassis", "ctlchassis", "", itFact("chassis_type", "rack_mount"))
	for _, c := range []string{"ctlchassis", "shelf1", "shelf2"} {
		a, b, g := c+"-psuA", c+"-psuB", c+"-pg"
		s.addAll("PowerSupply", c, a, b)
		s.group("PowerRedundancyGroup", g, c, "two_n", 1, a, b)
		s.link("POWERED_BY", "pduA", a)
		s.link("POWERED_BY", "pduB", b)
		s.link("POWERED_BY", g, c)
	}
	s.link("POWERED_BY", "ctlchassis-pg", "ctlA", "ctlB", "arr")
}

// M: power of the controller chassis and of the shelves. One PDU exposes the chassis, the controllers and the array,
// and the exposure goes on to the pools, volumes, datastore and VM, because pools run on the array. A shelf that loses
// one of its two power supplies is exposed, but the pools whose RAID groups it would take down are not: exposure does
// not pass through a k-of-n group from a member (a drive) that is exposed by a cause it shares with other members.
func TestStorageShapePowerAndEnclosure(t *testing.T) {
	s := itBlockArray(t)
	s.cfg = "M"
	itBlockPower(s)
	s.mustLoad()
	chassis := []string{"arr=exposed_direct", "ctlA=exposed_direct", "ctlB=exposed_direct", "ctlchassis=exposed_direct", "ds=exposed_inherited", "pool1=exposed_inherited", "pool2=exposed_inherited",
		"vm=exposed_inherited", "vol1=exposed_inherited", "vol2=exposed_inherited", "vol3=exposed_inherited"}
	everything := []string{"arr=down", "ctlA=down", "ctlB=down", "d10=down", "d1=down", "d2=down", "d3=down", "d4=down", "d5=down", "d6=down", "d7=down", "d8=down", "d9=down", "ds=down", "ha=down",
		"pool1=down", "pool2=down", "rg1=down", "rg2=down", "vm=down", "vol1=down", "vol2=down", "vol3=down"}
	s.run(
		q{name: "one PDU", dead: []string{"pduA"}, got: append([]string{"ctlchassis-psuA=down", "shelf1-psuA=down", "shelf1=exposed_direct", "shelf2-psuA=down", "shelf2=exposed_direct"}, chassis...)},
		q{name: "one power supply of the controller chassis", dead: []string{"ctlchassis-psuB"}, got: chassis},
		q{name: "one power supply of one shelf", dead: []string{"shelf1-psuA"}, got: []string{"shelf1=exposed_direct"},
			real: []string{"ds=exposed_inherited", "pool1=exposed_inherited", "pool2=exposed_inherited", "shelf1=exposed_direct", "vm=exposed_inherited", "vol1=exposed_inherited", "vol2=exposed_inherited", "vol3=exposed_inherited"}, gap: "c"},
	)
	s.run(
		q{name: "both power supplies of one shelf", dead: []string{"shelf1-psuA", "shelf1-psuB"},
			got:  append([]string{"shelf1=down", "shelf1-pg=down", "shelf2=degraded"}, everything...),
			real: []string{"d1=down", "d2=down", "d3=down", "d7=down", "d8=down", "ds=down", "pool1=down", "pool2=down", "rg1=down", "rg2=down", "shelf1=down", "shelf1-pg=down", "vm=down", "vol1=down", "vol2=down", "vol3=down"}, gap: "b"},
	)
}

// M: both PDUs take the chassis group, the shelf groups and with them the controllers, the shelves and the array down.
func TestStorageShapePowerBothPdus(t *testing.T) {
	s := itBlockArray(t)
	s.cfg = "M"
	itBlockPower(s)
	s.mustLoad()
	got := []string{"arr=down", "ctlA=down", "ctlB=down", "ctlchassis=down", "ctlchassis-pg=down", "ctlchassis-psuA=down", "ctlchassis-psuB=down", "d10=down", "d1=down", "d2=down", "d3=down", "d4=down",
		"d5=down", "d6=down", "d7=down", "d8=down", "d9=down", "ds=down", "ha=down", "pool1=down", "pool2=down", "rg1=down", "rg2=down", "shelf1=down", "shelf1-pg=down", "shelf1-psuA=down", "shelf1-psuB=down",
		"shelf2=down", "shelf2-pg=down", "shelf2-psuA=down", "shelf2-psuB=down", "vm=down", "vol1=down", "vol2=down", "vol3=down"}
	s.run(q{name: "both PDUs", dead: []string{"pduA", "pduB"}, got: got})
}
