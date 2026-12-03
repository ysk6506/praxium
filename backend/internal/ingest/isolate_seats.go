package ingest

import (
	"sort"
	"strconv"
)

// The check of the cardinality, the phase seats of the fifth step (ADR-0123 decision 4, ADR-0148 decision 6, ADR-0160): the links that
// compete for a place a binding holds to one link go once through one order, and a link whose places are all free takes them. The order is
// the order of the sources first, so that the same definitions and the same records give the same links whatever the order the sources were
// received in.

// SeatBefore says whether the link a comes before the link b in the order the check of the cardinality goes through the links: the place of
// the source of its record first (a link of the KG no ingestion made, SeatNoSource, is before every source), then, of one place, a link the
// KG has and keeps before one it does not have, then the id by its bytes. kgA and kgB say that the KG has the link and keeps it (a link the
// run staged again, Kept, or one the run does not touch).
func SeatBefore(a SeatLink, kgA bool, b SeatLink, kgB bool) bool {
	switch {
	case a.Place != b.Place:
		return a.Place < b.Place
	case kgA != kgB:
		return kgA
	}
	return a.Ref < b.Ref
}

// isoHolder is the link that holds a place: the link, whether the KG has it and keeps it, and whether it is known (a place an earlier page
// took is known by the link the page was given for it, Holders).
type isoHolder struct {
	link  SeatLink
	kg    bool
	known bool
}

// seats goes through the links of a page in the order of the whole step (SeatBefore; the page is a range of that order): a link whose places
// are all free takes them, and a link loses when one of its places is held. Going through the links once in one order is what makes the
// outcome hang on the order alone: a link that loses takes no place, so it does not keep a place from a link after it, and a chain of one
// to one links is decided in one pass.
func (m *IsolationMaker) seats(page IsolatePage) ([]Seat, []SeatLoss) {
	taken, fixed := m.held(page)
	links := append([]SeatLink(nil), page.Links...)
	sort.SliceStable(links, func(i, j int) bool { return SeatBefore(links[i], links[i].Kept, links[j], links[j].Kept) })
	sources := map[int]IsolateSource{}
	for _, s := range page.Sources {
		sources[s.Place] = s
	}
	var seats []Seat
	var lost []SeatLoss
	for _, l := range links {
		b, places := m.placesOf(l)
		var by isoHolder
		held := false
		for _, p := range places {
			if h, ok := isoTaken(isoPlace{p.Side, p.EndNo, p.BindID}, l, taken, fixed); ok && !held {
				by, held = h, true
			}
		}
		if held {
			lost = append(lost, SeatLoss{LinkNo: l.LinkNo, Ref: l.Ref, Reason: m.cardinalityReason(l, b) + "; " + isoDecided(l, by, sources)})
			continue
		}
		for _, p := range places {
			taken[isoPlace{p.Side, p.EndNo, p.BindID}] = isoHolder{link: l, kg: l.Kept, known: true}
			seats = append(seats, p)
		}
	}
	return seats, lost
}

// held is what holds the places at the ends of the links of a page before the page: the places earlier pages took, with the links that took
// them, and the links of the KG the run does not touch, each place's in the order of the check.
func (m *IsolationMaker) held(page IsolatePage) (map[isoPlace]isoHolder, map[isoPlace][]SeatLink) {
	holders := map[int64]SeatLink{}
	for _, h := range page.Holders {
		holders[h.LinkNo] = h
	}
	taken := map[isoPlace]isoHolder{}
	for _, s := range page.Taken {
		h, ok := holders[s.LinkNo]
		taken[isoPlace{s.Side, s.EndNo, s.BindID}] = isoHolder{link: h, kg: h.Kept, known: ok}
	}
	fixed := map[isoPlace][]SeatLink{}
	for _, f := range page.Fixed {
		_, places := m.placesOf(f)
		for _, p := range places {
			at := isoPlace{p.Side, p.EndNo, p.BindID}
			fixed[at] = append(fixed[at], f)
		}
	}
	for _, list := range fixed {
		sort.SliceStable(list, func(i, j int) bool { return SeatBefore(list[i], true, list[j], true) })
	}
	return taken, fixed
}

// isoTaken says what holds the place at for the link l: a link that took it before l (in an earlier page or in this one), or a link of the
// KG at that place that the run does not touch. Such a link holds its place whatever the place of its source: the run does not read the
// record under it, so it cannot make that record's reference not solved, and taking the link out would leave the record standing under a
// link that is gone. The expansion reads again the records of the links of the KG that compete for the places of the links of the run
// (ADR-0114, rule (마)), so such a link is one no ingestion made, or one whose record the expansion does not reach (ADR-0160). A link of the
// KG that the run staged again goes through the order itself; given as fixed, it holds the place for l when it comes before l.
func isoTaken(at isoPlace, l SeatLink, taken map[isoPlace]isoHolder, fixed map[isoPlace][]SeatLink) (isoHolder, bool) {
	if h, ok := taken[at]; ok {
		return h, true
	}
	for _, f := range fixed[at] {
		if f.LinkNo != l.LinkNo && (!f.Kept || SeatBefore(f, true, l, l.Kept)) {
			return isoHolder{link: f, kg: true, known: true}, true
		}
	}
	return isoHolder{}, false
}

// cardinalityReason is the reason of the old flow (cardinalityReason of linkbuild.go): the link by the names of its type and of its objects.
// What decided is said after it (isoDecided).
func (m *IsolationMaker) cardinalityReason(l SeatLink, b isoBind) string {
	name := ""
	if lt, ok := m.reg.LinkTypeByNo(l.TypeNo); ok {
		name = lt.Name
	}
	return "the link " + name + " from " + l.SrcName + " to " + l.DstName + " would break the cardinality " + b.card +
		", so it was not made (the object already has such a link from another row)"
}

// isoDecided says what decided that the link h holds the place and the link l does not (ADR-0148 decision 6): the order of the sources (by
// their ranks, or by their ids when the ranks are the same), within one source the link the KG had before, or the id; a link no ingestion
// made, and a link of the KG whose record the run did not read, hold their place.
func isoDecided(l SeatLink, h isoHolder, sources map[int]IsolateSource) string {
	if !h.known {
		return "another link took the place before it"
	}
	keeps := "the link from " + h.link.SrcName + " to " + h.link.DstName + " keeps the place, as "
	one := ""
	if s, ok := sources[l.Place]; ok {
		one = " (both are of the source " + s.ID + ")"
	}
	switch {
	case h.link.Place == SeatNoSource:
		return keeps + "the KG has it and no ingestion made it"
	case !SeatBefore(h.link, h.kg, l, l.Kept):
		return keeps + "the KG has it and the run did not read the record of " + isoSourceName(h.link.Place, sources) + " that made it"
	case h.link.Place < l.Place:
		hs, ls := sources[h.link.Place], sources[l.Place]
		first := keeps + "its source " + isoSourceName(h.link.Place, sources) + " comes first in the order of the sources ("
		if hs.Rank != ls.Rank {
			return first + "its rank " + strconv.Itoa(hs.Rank) + " is before the rank " + strconv.Itoa(ls.Rank) + " of " + isoSourceName(l.Place, sources) + ")"
		}
		return first + "both have the rank " + strconv.Itoa(hs.Rank) + " and " + isoSourceName(h.link.Place, sources) + " is before " +
			isoSourceName(l.Place, sources) + " by its id)"
	case h.kg && !l.Kept:
		return keeps + "the KG had it before" + one
	}
	return keeps + "its id " + h.link.Ref + " is before " + l.Ref + one
}

// isoSourceName is the id of the source at a place, or the place when the page does not name it.
func isoSourceName(place int, sources map[int]IsolateSource) string {
	if s, ok := sources[place]; ok {
		return s.ID
	}
	return "the source at the place " + strconv.Itoa(place)
}
