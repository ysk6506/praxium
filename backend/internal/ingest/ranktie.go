package ingest

import (
	"cmp"
	"math"
	"slices"
)

// The ties of the ranks in a definition set (ADR-0148 decision 10, ADR-0154): two feeds of two sources that give the same attribute of the
// same type with the same rank of the attribute and the same rank of the source. The order of the sources then falls to their ids, which is
// the order of no one's choosing; the command that puts the definitions in says so. It is a warning, not a mistake: a set with ties merges.

// RankTie is a tie: the two sources (First is the one whose value wins, the smaller id), the rank of the sources, the object type and the
// attribute by their names in the model, and the rank of the attribute in the feeds of both.
type RankTie struct {
	First, Second string
	SourceRank    int
	Type          string
	Attribute     string
	AttrRank      int
}

// rankGiver is a feed of a source that gives an attribute: the source and the two ranks.
type rankGiver struct {
	source       string
	srank, arank int
}

// rankAttr is an attribute of an object type, by their names.
type rankAttr struct{ typ, attr string }

// rankGivers is the feeds of the plans that give each attribute of an object type (a feed whose type is not found gives none).
func rankGivers(plans []*Plan) map[rankAttr][]rankGiver {
	out := map[rankAttr][]rankGiver{}
	for _, p := range plans {
		if p == nil {
			continue
		}
		for _, fp := range p.feeds {
			if !fp.typeOK {
				continue
			}
			for _, a := range fp.attrs {
				k := rankAttr{fp.typ.Name, a.prop.Name}
				out[k] = append(out[k], rankGiver{p.Source.ID, p.Source.Rank, a.rank})
			}
		}
	}
	return out
}

// RankTies finds the ties of the plans of a set: for each attribute of an object type, every pair of sources that give it with the same rank
// of the attribute and the same rank of the source. Two feeds of one source are no tie (the same source decides by its records). A pair is
// told once for an attribute, in the order of the first source, the second, the type, the attribute and the rank of the attribute, so the
// same plans give the same list whatever their order. A plan with no feeds of a type gives nothing.
func RankTies(plans []*Plan) []RankTie {
	seen := map[RankTie]bool{}
	var out []RankTie
	for k, gs := range rankGivers(plans) {
		for i, a := range gs {
			for _, b := range gs[i+1:] {
				if a.source == b.source || a.srank != b.srank || a.arank != b.arank {
					continue
				}
				t := RankTie{First: min(a.source, b.source), Second: max(a.source, b.source), SourceRank: a.srank, Type: k.typ, Attribute: k.attr, AttrRank: a.arank}
				if !seen[t] {
					seen[t] = true
					out = append(out, t)
				}
			}
		}
	}
	slices.SortFunc(out, func(x, y RankTie) int {
		return cmp.Or(cmp.Compare(x.First, y.First), cmp.Compare(x.Second, y.Second), cmp.Compare(x.Type, y.Type), cmp.Compare(x.Attribute, y.Attribute),
			cmp.Compare(x.AttrRank, y.AttrRank))
	})
	return out
}

// SourceRankOf gives, for the plans of a set, the place a source has for an attribute of an object type: the rank of the source and the lowest rank of the attribute among
// its feeds that give it. A source that gives the attribute in no feed gets the rank of the source and the highest of the attribute, so it comes after the ones that do.
// A merge of two objects (ADR-0242 decision 4) orders the values of the two by it.
func SourceRankOf(plans []*Plan) func(typeName, attr, source string) (sourceRank, attrRank int) {
	givers := rankGivers(plans)
	ranks := map[string]int{}
	for _, p := range plans {
		if p != nil {
			ranks[p.Source.ID] = p.Source.Rank
		}
	}
	return func(typeName, attr, source string) (int, int) {
		attrRank := math.MaxInt
		for _, g := range givers[rankAttr{typeName, attr}] {
			if g.source == source && g.arank < attrRank {
				attrRank = g.arank
			}
		}
		return ranks[source], attrRank
	}
}
