package pgingest

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// ctlFirstLinks is the links of the first capture: each object keyed through a context links to its nearest parent only (a rack to its
// room, not to the floor, the building or the site its key also names), of the context's link type, with the feed's basis and the
// record the link was made of (of the records that make the same link, the one that comes last). A rack keyed by its tag alone, a rack
// whose room no row has, and a control plane whose two keys name two clusters have none.
var ctlFirstLinks = []string{
	"LOCATED_IN Building:B1>Site:HQ declared [src_ctl/ds_places/3]",
	"LOCATED_IN Floor:F1>Building:B1 declared [src_ctl/ds_places/2]",
	"LOCATED_IN Floor:F2>Building:B1 declared [src_ctl/ds_places/3]",
	"LOCATED_IN Rack:rack a>Room:R1 declared [src_ctl/ds_racks/K1]",
	"LOCATED_IN Rack:rack b>Room:R1 declared [src_ctl/ds_racks/K2]",
	"LOCATED_IN Rack:rack c>Room:R2 declared [src_ctl/ds_racks/K3]",
	"LOCATED_IN Room:R1>Floor:F1 declared [src_ctl/ds_places/1]",
	"LOCATED_IN Room:R1b>Floor:F1 declared [src_ctl/ds_places/2]",
	"LOCATED_IN Room:R2>Floor:F2 declared [src_ctl/ds_places/3]",
	"PART_OF ControlPlane:cp one>ContainerCluster:c-one declared [src_ctl/ds_planes/P1]",
	"PART_OF Fan:fan1>Chassis:C1 declared [src_ctl/ds_cfans/FB]",
	"PART_OF Fan:fan1>PhysicalServer:S1 declared [src_ctl/ds_sfans/FA]",
	"PART_OF Fan:fan2>PhysicalServer:S1 declared [src_ctl/ds_sfans/FC]",
	"PART_OF Tenant:child>Tenant:root declared [src_ctl/ds_tenants/t2]",
	"PART_OF Tenant:grandchild>Tenant:child declared [src_ctl/ds_tenants/t3]",
}

// The declaration of a context makes the link from the object to its parent (ADR-0138): the nearest parent only, whatever the depth the
// key nests (a rack is four levels down), a parent of the type the mapping writes when the link type allows more than one (a fan of a
// server and a fan of a chassis), and a parent of the object's own type (a tenant under a tenant). A row keyed by another key, or whose
// parent is not found, makes none and keeps the problem the identification gives; keys of one row that name two parents in one context
// make none and say so.
//
// [REQ-735] [REQ-638]
func TestCtlTheContextOfAKeyMakesTheLinkToTheNearestParentOfItsTypeWithTheBasisAndTheRecordOfTheFeed(t *testing.T) {
	s, v := ctlNew(t)
	rep := ctlRun(v, t, ctlFirst(), 0)
	if got := ctlLinks(s, t, true); strings.Join(got, "\n") != strings.Join(ctlFirstLinks, "\n") {
		t.Errorf("the links of the KG are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(ctlFirstLinks, "\n"))
	}
	if rep.Links.Links != len(ctlFirstLinks) || rep.Links.Ambiguous != 1 || rep.Links.Missing != 0 {
		t.Errorf("the computation of the links says %+v", rep.Links)
	}
	if got, want := ctlProblems(s, t), "ds_planes/P2/link_target_ambiguous ds_racks/K6/context_parent_missing"; got != want {
		t.Errorf("the problems of the records are %q, want %q", got, want)
	}
	// the building is on three rows and the floor F1 on two: the records that make a link another record makes are not used for it, as
	// for a link definition (ADR-0122), and their references are not solved; nor is the one of the plane whose keys name two clusters
	if rep.Links.Lost != 3 || ctlUnsolved(s, t) != 4 {
		t.Errorf("%d records lost a link and %d references of the links of the contexts are not solved, want 3 and 4", rep.Links.Lost, ctlUnsolved(s, t))
	}
}

// ctlLinesWith is the lines with one replaced and the ones given taken out.
func ctlLinesWith(lines []string, old, repl string, out ...string) []string {
	var res []string
	for _, l := range lines {
		switch {
		case l == old && repl != "":
			res = append(res, repl)
		case l == old || slices.Contains(out, l):
		default:
			res = append(res, l)
		}
	}
	sort.Strings(res)
	return res
}

// The links of the contexts change as the objects do (ADR-0138): the same capture again changes nothing; a rack that another row puts in
// another room (the same object by its tag) has its link to the old room closed and one to the new room; a rack that no capture shows any
// more retires with its link; a room and a floor that retire take the links to them along, and the rack keyed in that room keeps its object
// and no link (its row names a parent that is gone, which the computation says each time), and a capture again changes nothing.
//
// [REQ-735] [REQ-638]
func TestCtlTheLinkOfAContextFollowsItsObjectAndItsParentAndTheSameCaptureAgainChangesNothing(t *testing.T) {
	s, v := ctlNew(t)
	first := ctlFirst()
	n := 0
	run := func(c ctlCapture) ingest.RunReport { r := ctlRun(v, t, c, n); n++; return r }
	same := func(what string, c ctlCapture, want []string) {
		t.Helper()
		if got := ctlLinks(s, t, true); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s: the links of the KG are\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if r := run(c); r.Diff.Rows != 0 {
			t.Errorf("%s: the same capture again makes %d rows of difference: %+v", what, r.Diff.Rows, r.Diff.Tally)
		}
	}
	run(first)
	same("the first capture", first, ctlFirstLinks)
	moved := ctlWith(first, "ds_racks", "K1,HQ,B1,F2,R2,rack a,T1", "K2,HQ,B1,F1,R1,rack b,T2", "K3,HQ,B1,F2,R2,rack c,T3", "K4,,,,,rack d,T4",
		"K5,HQ,B1,F9,R9,rack e,T5", "K6,HQ,B1,F9,R9,rack f,")
	if r := run(moved); r.Diff.Rows == 0 {
		t.Fatal("a rack that moved changed nothing")
	}
	wantMoved := ctlLinesWith(ctlFirstLinks, "LOCATED_IN Rack:rack a>Room:R1 declared [src_ctl/ds_racks/K1]", "LOCATED_IN Rack:rack a>Room:R2 declared [src_ctl/ds_racks/K1]")
	same("a rack in another room", moved, wantMoved)
	gone := ctlWith(moved, "ds_racks", "K1,HQ,B1,F2,R2,rack a,T1", "K3,HQ,B1,F2,R2,rack c,T3", "K4,,,,,rack d,T4", "K5,HQ,B1,F9,R9,rack e,T5", "K6,HQ,B1,F9,R9,rack f,")
	for range ingest.UnseenRuns {
		run(gone)
	}
	same("a rack that retired", gone, ctlLinesWith(wantMoved, "LOCATED_IN Rack:rack b>Room:R1 declared [src_ctl/ds_racks/K2]", ""))
	noRoom := ctlWith(gone, "ds_places", "1,HQ,B1,F1,R1", "2,HQ,B1,F1,R1b")
	for range ingest.UnseenRuns {
		run(noRoom)
	}
	// the row that gave the building its site last is gone with the room of the second floor: the link names a row that is there (ADR-0265)
	wantNoRoom := ctlLinesWith(wantMoved, "LOCATED_IN Building:B1>Site:HQ declared [src_ctl/ds_places/3]", "LOCATED_IN Building:B1>Site:HQ declared [src_ctl/ds_places/2]")
	same("a room that retired", noRoom, ctlLinesWith(wantNoRoom, "LOCATED_IN Rack:rack b>Room:R1 declared [src_ctl/ds_racks/K2]", "",
		"LOCATED_IN Rack:rack a>Room:R2 declared [src_ctl/ds_racks/K1]", "LOCATED_IN Rack:rack c>Room:R2 declared [src_ctl/ds_racks/K3]",
		"LOCATED_IN Room:R2>Floor:F2 declared [src_ctl/ds_places/3]", "LOCATED_IN Floor:F2>Building:B1 declared [src_ctl/ds_places/3]"))
	if got := ctlProblems(s, t); !strings.Contains(got, "ds_racks/K1/link_target_missing") || !strings.Contains(got, "ds_racks/K3/link_target_missing") {
		t.Errorf("the racks whose room is gone are not told: %s", got)
	}
}
