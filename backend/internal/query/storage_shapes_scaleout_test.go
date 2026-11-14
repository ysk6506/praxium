package query

import (
	"fmt"
	"testing"
)

// itNodes adds n storage nodes as they are in a scale-out system whose nodes are servers: a server with an operating
// system, a node daemon (a SoftwareInstance, the only thing that can join a group of nodes) and perNode drives that are
// parts of the server. It returns the daemons and the drives.
func itNodes(s *shape, n, perNode int) (daemons, drives []string) {
	return itNodesNamed(s, "", n, perNode)
}

// itNodesNamed is itNodes with a prefix on every name, for a second set of nodes in one graph.
func itNodesNamed(s *shape, prefix string, n, perNode int) (daemons, drives []string) {
	for i := 1; i <= n; i++ {
		srv, os, sd := fmt.Sprintf("%ssrv%d", prefix, i), fmt.Sprintf("%sos%d", prefix, i), fmt.Sprintf("%ssd%d", prefix, i)
		s.add("PhysicalServer", srv, "")
		s.add("OperatingSystem", os, "")
		s.link("RUNS_ON", srv, os)
		s.add("SoftwareInstance", sd, os)
		s.link("RUNS_ON", os, sd)
		daemons = append(daemons, sd)
		for j := 1; j <= perNode; j++ {
			d := fmt.Sprintf("%sd%d_%d", prefix, i, j)
			s.add("Drive", d, "")
			s.link("PART_OF", srv, d)
			drives = append(drives, d)
		}
	}
	return daemons, drives
}

// itScaleOutNas builds configuration C: five nodes, three drives each. The cluster protects against one node or two
// drives, written as two groups: a group of the node daemons (min_alive 4) and a group of all drives (min_alive 13).
// The file system runs on the node group; its pool stands on the drive group.
func itScaleOutNas(t *testing.T) *shape {
	s := newShape(t, "C")
	s.add("StorageArray", "cl", "", itFact("array_kind", "file"))
	daemons, drives := itNodes(s, 5, 3)
	s.group("HaPair", "nodes", "cl", "n_plus_k", 4, daemons...)
	s.group("RaidGroup", "drvs", "cl", "raid_parity", 13, drives...)
	s.link("PART_OF", "cl", "nodes", "drvs")
	s.add("StoragePool", "pool", "cl")
	s.link("RUNS_ON", "cl", "pool")
	s.link("BACKED_BY", "drvs", "pool")
	s.add("FileSystem", "fs", "nodes", itFact("fs_kind", "nas"))
	s.link("RUNS_ON", "nodes", "fs")
	s.link("BACKED_BY", "pool", "fs")
	return s
}

// C: a node takes its drives with it, and the drive group counts them as drives: one node (three drives) is one
// drive over what the group tolerates, so the cluster is reported down although it tolerates a node.
func TestStorageShapeScaleOutNasNodeAndDrives(t *testing.T) {
	s := itScaleOutNas(t)
	s.mustLoad()
	s.run(
		q{name: "one drive", dead: []string{"d1_1"}, got: []string{"pool=degraded", "srv1=degraded"}},
		q{name: "two drives on two nodes", dead: []string{"d1_1", "d2_1"}, got: []string{"fs=exposed_inherited", "pool=exposed_direct", "srv1=degraded", "srv2=degraded"}},
		q{name: "one node", dead: []string{"srv1"},
			got:  []string{"cl=down", "d1_1=down", "d1_2=down", "d1_3=down", "drvs=down", "fs=down", "nodes=down", "os1=down", "pool=down", "sd1=down"},
			real: []string{"d1_1=down", "d1_2=down", "d1_3=down", "fs=exposed_direct", "os1=down", "pool=exposed_inherited", "sd1=down"}, gap: "c"},
		q{name: "two nodes", dead: []string{"srv1", "srv2"},
			got: []string{"cl=down", "d1_1=down", "d1_2=down", "d1_3=down", "d2_1=down", "d2_2=down", "d2_3=down", "drvs=down", "fs=down", "nodes=down", "os1=down", "os2=down", "pool=down", "sd1=down", "sd2=down"}},
	)
}

// C: the blade form. The blades are servers that are parts of a chassis; the chassis, its power supplies and its
// fabric modules are things that take every blade with them. A chassis that dies takes its blades down, and the node
// group counts them; with two of four blades and a group that needs two, the file system is exposed, as it should be.
func TestStorageShapeScaleOutNasBladeChassis(t *testing.T) {
	s := newShape(t, "C-blade")
	s.add("BladeEnclosure", "chassis1", "")
	s.add("StorageArray", "cl", "", itFact("array_kind", "file"))
	daemons, _ := itNodes(s, 4, 0)
	s.link("PART_OF", "chassis1", "srv1", "srv2")
	s.group("HaPair", "nodes", "cl", "n_plus_k", 2, daemons...)
	s.link("PART_OF", "cl", "nodes")
	s.add("FileSystem", "fs", "nodes", itFact("fs_kind", "nas"))
	s.link("RUNS_ON", "nodes", "fs")
	s.mustLoad()
	s.run(
		q{name: "chassis with two of four blades", dead: []string{"chassis1"},
			got: []string{"fs=exposed_direct", "os1=down", "os2=down", "sd1=down", "sd2=down", "srv1=down", "srv2=down"}},
	)
}

// C: what the node group and the drive group need and the model does not allow.
func TestStorageShapeScaleOutNasBindings(t *testing.T) {
	s := itScaleOutNas(t)
	s.checkBindings(
		bound{link: "MEMBER_OF", from: "PhysicalServer", to: "RaidGroup", gap: "b", why: "a server cannot join a group of nodes"},
		bound{link: "MEMBER_OF", from: "ArrayController", to: "RedundancyGroup", gap: "b", why: "a node of the array cannot join a group other than an HA pair"},
		bound{link: "MEMBER_OF", from: "SoftwareInstance", to: "HaPair", allowed: true},
		bound{link: "RUNS_ON", from: "FileSystem", to: "QuorumGroup", gap: "b", why: "a file system runs on an HA pair, not on a quorum group"},
		bound{link: "MEMBER_OF", from: "RaidGroup", to: "RaidGroup", gap: "b", why: "a group cannot be a member of a group"},
		bound{link: "PART_OF", from: "Drive", to: "ArrayController", gap: "b", why: "the drives of a node cannot be tied to the node of the array"},
		bound{link: "RUNS_ON", from: "ArrayController", to: "PhysicalServer", gap: "b", why: "the node of the array cannot be tied to the server it is"},
	)
}
