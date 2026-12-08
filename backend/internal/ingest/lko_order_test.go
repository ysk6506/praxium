package ingest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The order of the records that make one link when the sources are several (ADR-0148 decision 5, ADR-0153): between the sources the
// source that is first in the order of the sources wins, within a source the later record does. Every helper here starts with lko, so
// that none meets a name of another test file of this folder; they declare no method.

// lkoOrders is every order of the records of three sources (places 0, 1, 2) with two definitions, held or not, two datasets and two keys
// (the bytes "B" before "a"). The sources have the numbers given by place, so the number of a source is not the order of its place.
func lkoOrders(nos [3]int64) []LinkOrder {
	var out []LinkOrder
	for place, no := range nos {
		for def := 0; def < 2; def++ {
			for _, held := range []bool{false, true} {
				for ds := int64(1); ds <= 2; ds++ {
					for _, key := range []string{"B", "a"} {
						out = append(out, LinkOrder{Place: place, SrcNo: no, Def: def, Held: held, DatasetNo: ds, Key: key})
					}
				}
			}
		}
	}
	return out
}

// lkoWithin is the order within a source as it was before the order of the sources (ADR-0122): the definition, held after the others,
// the dataset, the bytes of the key.
func lkoWithin(o, p LinkOrder) bool {
	switch {
	case o.Def != p.Def:
		return o.Def < p.Def
	case o.Held != p.Held:
		return !o.Held
	case o.DatasetNo != p.DatasetNo:
		return o.DatasetNo < p.DatasetNo
	}
	return o.Key < p.Key
}

// [REQ-769]
func TestLkoBetweenSourcesTheRecordOfTheSourceFirstInTheOrderComesLastAndWithinASourceTheLaterOneDoesAsAStrictTotalOrder(t *testing.T) {
	for _, nos := range [][3]int64{{1, 2, 3}, {9, 4, 2}, {5, 1, 7}} {
		all := lkoOrders(nos)
		for i, o := range all {
			if o.Before(o) {
				t.Fatalf("%+v is before itself", o)
			}
			for j, p := range all {
				if i == j {
					continue
				}
				if o.Before(p) == p.Before(o) {
					t.Fatalf("%+v and %+v: one of them is not before the other, or both are", o, p)
				}
				want := o.Place > p.Place // the source that is first in the order (place 0) wins: its records come last
				if o.Place == p.Place {
					want = lkoWithin(o, p)
				}
				if o.Before(p) != want {
					t.Fatalf("numbers %v: %+v before %+v is %v, want %v", nos, o, p, o.Before(p), want)
				}
				for _, q := range all {
					if o.Before(p) && p.Before(q) && !o.Before(q) {
						t.Fatalf("not transitive: %+v, %+v, %+v", o, p, q)
					}
				}
			}
		}
	}
	// a held record of the source first in the order still comes after every record of a source after it in the order
	if !(LinkOrder{Place: 1, SrcNo: 1, Def: 9, DatasetNo: 9, Key: "z"}).Before(LinkOrder{Place: 0, SrcNo: 2, Held: true}) {
		t.Error("a held record of the first source loses to a record of the second")
	}
}

// lkoPlan is the plan of the mounts of the link-attribute world as the source of the id given, with its rank (a negative rank leaves the
// field out).
func lkoPlan(t *testing.T, id string, rank int) *Plan {
	t.Helper()
	head := `"id":"` + id + `"`
	if rank >= 0 {
		head += fmt.Sprintf(`,"rank":%d`, rank)
	}
	return sxScalePlan(t, strings.Replace(laSource, `"id":"src_ledger"`, head, 1), laMapping(laLink(laRackLink, laPos)))
}

// lkoEnd is the end of a server record of the source given that makes the mount of the server 11 in the rack 12 at the position given.
func lkoEnd(t *testing.T, src, rid int64, key, pos string) RecomputeEnd {
	t.Helper()
	cells := append([]string{}, rclCells...)
	cells[0], cells[5] = key, pos
	e := rclEnd(t, 1, cells...)
	e.SrcNo, e.Rid, e.Key = src, rid, key
	return e
}

// lkoElect makes the candidates of the ends by the computer and chooses the record of each link, the ends given in pages of the size given
// (0 is one page), and gives the record that is used for the link and the records that lost.
func lkoElect(t *testing.T, c *LinkComputer, ends []RecomputeEnd, size int) (int64, map[int64]bool) {
	t.Helper()
	if size == 0 {
		size = len(ends)
	}
	holders := map[string]LinkHolder{}
	lost := map[int64]bool{}
	for from := 0; from < len(ends); from += size {
		made, err := c.MakeLinks(RecomputeLinksPage{Phase: LinksPhaseFrom, Last: true, Ends: ends[from:min(from+size, len(ends))]})
		if err != nil {
			t.Fatal(err)
		}
		got := ElectLinks(holders, made.Candidates)
		for _, l := range got.Lost {
			lost[l.Who.Rid] = true
		}
		for _, w := range got.Wins {
			holders[w.Row.Ref] = LinkHolder{No: 1, Who: w.Who}
		}
	}
	if len(holders) != 1 {
		t.Fatalf("the ends make %d links", len(holders))
	}
	for _, h := range holders {
		return h.Who.Rid, lost
	}
	return 0, nil
}

// [REQ-769] [REQ-766]
func TestLkoTheLinkOfTwoSourcesIsTheRecordOfTheSourceFirstInTheOrderWhateverTheNumbersOfTheSourcesThePagesAndTheOrderOfTheEnds(t *testing.T) {
	hasher := graph.NewContentHasher(sxRegistry(t), graph.NewTestKeyProvider("lko"), graph.KGID{})
	for _, c := range []struct {
		name         string
		rankA, rankB int
		aWins        bool
	}{
		{"rank 1 before rank 2", 1, 2, true},
		{"rank 2 after rank 1", 2, 1, false},
		{"one rank: the id src_lko_a before src_lko_b", -1, -1, true},
	} {
		for _, nos := range [][2]int64{{3, 8}, {8, 3}} {
			a, b := lkoPlan(t, "src_lko_a", c.rankA), lkoPlan(t, "src_lko_b", c.rankB)
			comp := NewLinkComputer(map[int64]*Plan{nos[0]: a, nos[1]: b}, hasher)
			// the first source has one record (rid 10); the second has two, and of them the later key (S9, rid 21) is the one of its own
			ends := []RecomputeEnd{lkoEnd(t, nos[0], 10, "SV1", "5"), lkoEnd(t, nos[1], 20, "S1", "6"), lkoEnd(t, nos[1], 21, "S9", "7")}
			want := int64(21)
			if c.aWins {
				want = 10
			}
			for round := 0; round < 6; round++ {
				// every order of the three ends, in pages of one, two and three
				perm := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}[round]
				in := []RecomputeEnd{ends[perm[0]], ends[perm[1]], ends[perm[2]]}
				for _, size := range []int{0, 1, 2} {
					got, lost := lkoElect(t, comp, in, size)
					if got != want || len(lost) != 2 || lost[want] {
						t.Errorf("%s, numbers %v, order %v, pages of %d: the link is the record %d (lost %v), want %d", c.name, nos, perm, size, got, lost, want)
					}
				}
			}
			// the place the computer gives a record is the one of its source in the order of the plans
			made, err := comp.MakeLinks(rclPage(ends...))
			if err != nil {
				t.Fatal(err)
			}
			places := sourcePlaces(map[int64]*Plan{nos[0]: a, nos[1]: b})
			for _, cand := range made.Candidates {
				if cand.Who.Order.Place != places[cand.Who.Order.SrcNo] {
					t.Errorf("%s: the record %d has the place %d, its source %d", c.name, cand.Who.Rid, cand.Who.Order.Place, places[cand.Who.Order.SrcNo])
				}
			}
		}
	}
}

// [REQ-769] [REQ-735]
func TestLkoTheLinkAContextDeclaresInTwoSourcesIsTheRecordOfTheSourceFirstInTheOrderToo(t *testing.T) {
	hasher := graph.NewContentHasher(sxRegistry(t), graph.NewTestKeyProvider("lkx"), graph.KGID{})
	plan := func(id string, rank int) *Plan {
		t.Helper()
		src := strings.Replace(sxPlacesSource, `"id":"src_places"`, fmt.Sprintf(`"id":%q,"rank":%d`, id, rank), 1)
		return sxScalePlan(t, src, rcxMapping())
	}
	for _, nos := range [][2]int64{{3, 4}, {4, 3}} {
		// the second source is first in the order by its rank
		first, second := plan("src_lko_late", 0), plan("src_lko_early", 1)
		c := NewLinkComputer(map[int64]*Plan{nos[0]: first, nos[1]: second}, hasher)
		// the building of the record declares the same link (the same two objects) in both sources
		ea, eb := rcxEnd(t, 1, 1, false), rcxEnd(t, 1, 1, false)
		ea.SrcNo, ea.Rid = nos[0], 30
		eb.SrcNo, eb.Rid = nos[1], 40
		for _, ends := range [][]RecomputeEnd{{ea, eb}, {eb, ea}} {
			for _, size := range []int{0, 1} {
				got, lost := lkoElect(t, c, ends, size)
				if got != 30 || !lost[40] {
					t.Errorf("numbers %v, pages of %d: the link a context declares is the record %d (lost %v), want the record of the source of rank 0", nos, size, got, lost)
				}
			}
		}
	}
}

// [REQ-769]
func TestLkoTheStartOfTheLinksCarriesTheOrderOfTheSourcesOfTheBundleAndRefusesTwoOrdersOfOneSource(t *testing.T) {
	a, b := lkoPlan(t, "src_lko_a", 2), lkoPlan(t, "src_lko_b", 1)
	plans := map[int64]*Plan{5: a, 2: b}
	bundle, err := NewPlanBundle(plans)
	if err != nil {
		t.Fatal(err)
	}
	start := bundle.linksStart(FlowSizes{})
	places := bundle.SourcePlaces()
	if places[2] != 0 || places[5] != 1 || len(start.Defs) != 2 {
		t.Fatalf("the places are %v and the definitions %+v", places, start.Defs)
	}
	for _, d := range start.Defs {
		if d.Place != places[d.SrcNo] || d.Rank != plans[d.SrcNo].Source.Rank {
			t.Errorf("the definition %+v does not carry the place %d and the rank of its source", d, places[d.SrcNo])
		}
	}
	if err := start.Validate(); err != nil {
		t.Error(err)
	}
	// the text a server that takes a run over is held to says the order: the same as the plans make, and another one for another order
	if got, want := start.DefsText(), "2/0=1>0@0,1;5/0=1>0@1,2;"; got != want || (RecomputeLinksStart{Defs: RecomputeLinkDefsOf(plans)}).DefsText() != want {
		t.Errorf("the text of the definitions is %q, want %q", got, want)
	}
	swapped, err := NewPlanBundle(map[int64]*Plan{5: lkoPlan(t, "src_lko_a", 0), 2: b})
	if err != nil {
		t.Fatal(err)
	}
	if swapped.linksStart(FlowSizes{}).DefsText() == start.DefsText() {
		t.Error("another order of the sources has the same text of the definitions")
	}
	// the computer of the links of the bundle has the bundle's order
	links := bundle.makers(bundle.hasher(graph.NewTestKeyProvider("lko"), graph.KGID{}), bundle.recomputeStart(time.Date(2031, 1, 2, 3, 4, 5, 0, time.UTC), FlowSizes{})).links
	if fmt.Sprint(links.places) != fmt.Sprint(places) {
		t.Errorf("the computer of the links has the places %v, the bundle %v", links.places, places)
	}
	// a source given two places or two ranks, and a negative place, are refused
	two := append([]RecomputeLinkDef{}, start.Defs...)
	two = append(two, RecomputeLinkDef{SrcNo: 2, Def: 7, FromFeed: 1, ToFeed: 0, Place: 1, Rank: 1})
	rank := append([]RecomputeLinkDef{}, start.Defs...)
	rank = append(rank, RecomputeLinkDef{SrcNo: 2, Def: 7, FromFeed: 1, ToFeed: 0, Place: 0, Rank: 4})
	negative := []RecomputeLinkDef{{SrcNo: 2, Def: 0, FromFeed: 1, ToFeed: 0, Place: -1}}
	for _, defs := range [][]RecomputeLinkDef{two, rank, negative} {
		if err := (RecomputeLinksStart{Defs: defs}).Validate(); kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("a start of %+v: %v", defs, err)
		}
	}
	if ComputationRules != 5 {
		t.Errorf("the rules of the computation are %d: the links follow the order of the sources from the rules 3, the links at an end held to one from the rules 4, and a row a rule filters out feeds nothing from the rules 5", ComputationRules)
	}
}
