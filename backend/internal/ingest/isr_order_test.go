package ingest

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The check of the cardinality when a KG has several sources (ADR-0148 decision 6, ADR-0160): the links that compete for an end held to
// one link go once through the order of the place of the source of their record, then the links the KG has, then the ids; a link of the
// KG the run does not touch holds its place; the words of a link that loses say what decided. Every helper here starts with isr; they
// declare no method.

// isrSources are two sources of the ranks given, src_a first in the order (the place 0).
func isrSources(rankA, rankB int) []IsolateSource {
	return []IsolateSource{{SrcNo: 7, Place: 0, Rank: rankA, ID: "src_a"}, {SrcNo: 3, Place: 1, Rank: rankB, ID: "src_b"}}
}

// isrAt is a link of the cases at the place given, the KG having it when kg.
func isrAt(l SeatLink, place int, kg bool) SeatLink {
	l.Place, l.Kept = place, kg
	return l
}

// isrLost is the links that lost with what decided (the words after the reason of the old flow), a line each.
func isrLost(t *testing.T, lost []SeatLoss) string {
	t.Helper()
	var out []string
	for _, l := range lost {
		_, decided, ok := strings.Cut(l.Reason, "(the object already has such a link from another row); ")
		if !ok {
			t.Errorf("the reason of %s does not begin as the old flow's: %s", l.Ref, l.Reason)
		}
		out = append(out, l.Ref+": "+decided)
	}
	return strings.Join(out, "\n")
}

// [REQ-778]
func TestIsrTheLinksAtAnEndGoThroughThePlaceOfTheirSourceThenTheLinkTheKGHadThenTheIDAndTheWordsSayWhatDecided(t *testing.T) {
	reg := isoReg(t)
	ty := isoTypesOf(t, reg)
	m := NewIsolationMaker(reg)
	// a server has one rack: the links from the server 10 compete for its start
	mount := func(n, dst int64) SeatLink { return isoLink(ty, n, 10, dst, ty.server, ty.rack, ty.mounted) }
	b := m.bindOf(ty.mounted, ty.server, ty.rack)
	cases := []struct {
		name    string
		sources []IsolateSource
		page    IsolatePage
		seats   string // the links that took a place
		lost    string
	}{
		{"the source first in the order by its rank, over a link the KG had", isrSources(0, 1),
			IsolatePage{Links: []SeatLink{isrAt(mount(2, 20), 1, true), isrAt(mount(5, 21), 0, false)}}, "l05",
			"l02: the link from o10 to o21 keeps the place, as its source src_a comes first in the order of the sources (its rank 0 is before the rank 1 of src_b)"},
		{"one rank: the source first by its id", isrSources(0, 0),
			IsolatePage{Links: []SeatLink{isrAt(mount(2, 20), 1, true), isrAt(mount(5, 21), 0, false)}}, "l05",
			"l02: the link from o10 to o21 keeps the place, as its source src_a comes first in the order of the sources (both have the rank 0 and src_a is before src_b by its id)"},
		{"one source: the link the KG had, whatever the ids", isrSources(0, 1),
			IsolatePage{Links: []SeatLink{isrAt(mount(2, 20), 1, false), isrAt(mount(5, 21), 1, true)}}, "l05",
			"l02: the link from o10 to o21 keeps the place, as the KG had it before (both are of the source src_b)"},
		{"one source, no link the KG had: the smaller id", isrSources(0, 1),
			IsolatePage{Links: []SeatLink{isrAt(mount(5, 21), 0, false), isrAt(mount(2, 20), 0, false)}}, "l02",
			"l05: the link from o10 to o20 keeps the place, as its id l02 is before l05 (both are of the source src_a)"},
		{"a link the KG has that no ingestion made", isrSources(0, 1),
			IsolatePage{Links: []SeatLink{isrAt(mount(2, 20), 0, false)}, Fixed: []SeatLink{isrAt(mount(9, 29), SeatNoSource, false)}}, "",
			"l02: the link from o10 to o29 keeps the place, as the KG has it and no ingestion made it"},
		{"a link the run does not touch of a source before", isrSources(0, 1),
			IsolatePage{Links: []SeatLink{isrAt(mount(2, 20), 1, false)}, Fixed: []SeatLink{isrAt(mount(9, 29), 0, false)}}, "",
			"l02: the link from o10 to o29 keeps the place, as its source src_a comes first in the order of the sources (its rank 0 is before the rank 1 of src_b)"},
		// the run cannot make the record under it not solved, so it holds its place; the words say so
		{"a link the run does not touch of a source after", isrSources(0, 1),
			IsolatePage{Links: []SeatLink{isrAt(mount(2, 20), 0, false)}, Fixed: []SeatLink{isrAt(mount(9, 29), 1, false)}}, "",
			"l02: the link from o10 to o29 keeps the place, as the KG has it and the run did not read the record of src_b that made it"},
		{"a place an earlier page took, with the link that took it", isrSources(0, 1),
			IsolatePage{Links: []SeatLink{isrAt(mount(2, 20), 1, true)}, Taken: []Seat{{Side: SeatOut, EndNo: 10, BindID: b.id, LinkNo: 4}},
				Holders: []SeatLink{isrAt(mount(4, 24), 0, false)}}, "",
			"l02: the link from o10 to o24 keeps the place, as its source src_a comes first in the order of the sources (its rank 0 is before the rank 1 of src_b)"},
		{"a place an earlier page took, the link not given", isrSources(0, 1),
			IsolatePage{Links: []SeatLink{isrAt(mount(2, 20), 1, true)}, Taken: []Seat{{Side: SeatOut, EndNo: 10, BindID: b.id, LinkNo: 4}}}, "",
			"l02: another link took the place before it"},
		{"a link the run staged again, given as fixed, is in the order itself", isrSources(0, 1),
			IsolatePage{Links: []SeatLink{isrAt(mount(5, 21), 0, false), isrAt(mount(2, 20), 1, true)}, Fixed: []SeatLink{isrAt(mount(2, 20), 1, true)}}, "l05",
			"l02: the link from o10 to o21 keeps the place, as its source src_a comes first in the order of the sources (its rank 0 is before the rank 1 of src_b)"},
	}
	for _, c := range cases {
		for _, reverse := range []bool{false, true} {
			page := c.page
			page.Phase, page.Sources = IsolatePhaseSeats, c.sources
			page.Links = append([]SeatLink(nil), c.page.Links...)
			if reverse {
				// the outcome is the order's, not the page's
				sort.Slice(page.Links, func(i, j int) bool { return page.Links[i].Ref > page.Links[j].Ref })
			}
			out, err := m.MakeIsolated(page)
			if err != nil {
				t.Fatal(err)
			}
			var seats []string
			for _, s := range out.Seats {
				seats = append(seats, fmt.Sprintf("l%02d", s.LinkNo))
			}
			if got := strings.Join(seats, " "); got != c.seats {
				t.Errorf("%s (reversed %v): the places went to %q, want %q", c.name, reverse, got, c.seats)
			}
			if got := isrLost(t, out.Lost); got != c.lost {
				t.Errorf("%s (reversed %v): lost\n%s\nwant\n%s", c.name, reverse, got, c.lost)
			}
		}
	}
}

// [REQ-778]
func TestIsrTheOrderOfTheCheckIsThePlaceOfTheSourceThenTheLinkTheKGHasThenTheIDByItsBytes(t *testing.T) {
	links := []struct {
		l  SeatLink
		kg bool
	}{
		{SeatLink{Ref: "b", Place: SeatNoSource}, true}, {SeatLink{Ref: "Z", Place: 0}, true}, {SeatLink{Ref: "a", Place: 0}, true},
		{SeatLink{Ref: "A", Place: 0}, false}, {SeatLink{Ref: "é", Place: 0}, false}, {SeatLink{Ref: "a", Place: 1}, true}, {SeatLink{Ref: "0", Place: 1}, false},
	}
	// the order given is the order wanted: every pair in it is before, and no link is before itself
	for i, a := range links {
		if SeatBefore(a.l, a.kg, a.l, a.kg) {
			t.Errorf("%v is before itself", a)
		}
		for _, b := range links[i+1:] {
			if !SeatBefore(a.l, a.kg, b.l, b.kg) || SeatBefore(b.l, b.kg, a.l, a.kg) {
				t.Errorf("%+v is not before %+v", a, b)
			}
		}
	}
	if ComputationRules != 5 {
		t.Errorf("the rules of the computation are %d: the links at an end held to one follow the order of the sources from the rules 4, a row a rule filters out feeds nothing from the rules 5", ComputationRules)
	}
}

// isrChain is a chain of one to one links (each shares a place with the next) whose sources and whether the KG has them come from the
// seeded numbers: the hosts 100.. run on the servers 200...
func isrChain(ty isoTypes, rng kernel.Rng, n int) []SeatLink {
	var links []SeatLink
	for i := int64(1); i <= int64(n); i++ {
		l := isoLink(ty, i, 100+(i+1)/2, 200+i/2, ty.host, ty.server, ty.runsOn)
		l.Place, l.Kept = int(rng.Uint64()%3), rng.Uint64()%4 == 0
		links = append(links, l)
	}
	return links
}

// isrOnePass is the outcome the rule says, written apart from the maker: the links in the order of the check, each taking its two places
// when both are free.
func isrOnePass(links []SeatLink) string {
	sorted := append([]SeatLink(nil), links...)
	sort.Slice(sorted, func(i, j int) bool { return SeatBefore(sorted[i], sorted[i].Kept, sorted[j], sorted[j].Kept) })
	held := map[int64]bool{}
	var lost []string
	for _, l := range sorted {
		if held[l.Src] || held[l.Dst] {
			lost = append(lost, l.Ref)
			continue
		}
		held[l.Src], held[l.Dst] = true, true
	}
	sort.Strings(lost)
	return strings.Join(lost, " ")
}

// [REQ-778]
func TestIsrAChainOfOneToOneLinksOfSeveralSourcesIsDecidedInOnePassOfTheOrderWhateverThePages(t *testing.T) {
	reg := isoReg(t)
	ty := isoTypesOf(t, reg)
	m := NewIsolationMaker(reg)
	sources := []IsolateSource{{SrcNo: 1, Place: 0, ID: "s0"}, {SrcNo: 2, Place: 1, Rank: 1, ID: "s1"}, {SrcNo: 3, Place: 2, Rank: 2, ID: "s2"}}
	rng := kernel.NewSeededRng(29)
	for round := 0; round < 12; round++ {
		links := isrChain(ty, rng, 11)
		want := isrOnePass(links)
		whole, err := m.MakeIsolated(IsolatePage{Phase: IsolatePhaseSeats, Links: links, Sources: sources})
		if err != nil {
			t.Fatal(err)
		}
		lostWhole := isrLostRefs(whole.Lost)
		if lostWhole != want {
			t.Fatalf("round %d: the chain lost %q, the one pass of the order %q", round, lostWhole, want)
		}
		// the pages are ranges of the order, the places and the links that took them carried from page to page
		ordered := append([]SeatLink(nil), links...)
		sort.Slice(ordered, func(i, j int) bool { return SeatBefore(ordered[i], ordered[i].Kept, ordered[j], ordered[j].Kept) })
		for size := 1; size <= 4; size++ {
			var taken []Seat
			var holders []SeatLink
			var lost []SeatLoss
			for at := 0; at < len(ordered); at += size {
				page := ordered[at:min(at+size, len(ordered))]
				out, err := m.MakeIsolated(IsolatePage{Phase: IsolatePhaseSeats, Links: page, Taken: taken, Holders: holders, Sources: sources})
				if err != nil {
					t.Fatal(err)
				}
				for _, s := range out.Seats {
					for _, l := range page {
						if l.LinkNo == s.LinkNo {
							holders = append(holders, l)
						}
					}
				}
				taken, lost = append(taken, out.Seats...), append(lost, out.Lost...)
			}
			if got := isrLostRefs(lost); got != lostWhole || isrReasons(lost) != isrReasons(whole.Lost) {
				t.Errorf("round %d, pages of %d: lost %q, as a whole %q\n%s\n---\n%s", round, size, got, lostWhole, isrReasons(lost), isrReasons(whole.Lost))
			}
		}
	}
	// the first source's link in the middle of a chain of the second source's: it takes both its places and the two links beside it lose,
	// where the ids alone (the rules 3, the place of one source for all) kept those two and took the one in the middle out
	chain := []SeatLink{isrAt(isoLink(ty, 1, 101, 201, ty.host, ty.server, ty.runsOn), 1, false), isrAt(isoLink(ty, 2, 101, 202, ty.host, ty.server, ty.runsOn), 0, false),
		isrAt(isoLink(ty, 3, 102, 202, ty.host, ty.server, ty.runsOn), 1, false)}
	out, _ := m.MakeIsolated(IsolatePage{Phase: IsolatePhaseSeats, Links: chain, Sources: sources})
	var one []SeatLink
	for _, l := range chain {
		one = append(one, isrAt(l, 0, false))
	}
	before, _ := m.MakeIsolated(IsolatePage{Phase: IsolatePhaseSeats, Links: one, Sources: sources})
	if isrLostRefs(out.Lost) != "l01 l03" || isrLostRefs(before.Lost) != "l02" {
		t.Errorf("the chain lost %q, and %q with one source", isrLostRefs(out.Lost), isrLostRefs(before.Lost))
	}
}

// isrLostRefs is the ids of the links that lost, sorted.
func isrLostRefs(lost []SeatLoss) string {
	var out []string
	for _, l := range lost {
		out = append(out, l.Ref)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// isrReasons is the reasons of the links that lost, sorted.
func isrReasons(lost []SeatLoss) string {
	var out []string
	for _, l := range lost {
		out = append(out, l.Ref+": "+l.Reason)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}
