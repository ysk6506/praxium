package pgschema

import (
	"fmt"
	"slices"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The inclusion of manifests (ADR-0142 decision 9, ADR-0149). A KG is opened by whether its physical shape (the manifest of its
// record) and the plan of the model of a server hold one another, not by whether they are the same. Only what places a value is
// compared: the types, the attributes of the documents and of the tables of volatile values with their value kinds, and the volatile
// attributes that every type has. The search set (an index does not change a value), the grouping of the statistics, the generator
// version, the number of the KG and the hashes are left out; the generator is judged apart.

// Relation is how the physical shape of a KG and the plan of a model stand to each other.
type Relation int

// The relations. Every one but RelConflict has a union that is an addition to both sides (Keeping).
const (
	// RelSame: each holds what the other has.
	RelSame Relation = iota
	// RelWider: the shape holds the model and has more (an attribute the model left, or one of a newer model).
	RelWider
	// RelNarrower: the model holds the shape and has more (an attribute not added yet).
	RelNarrower
	// RelApart: each has something the other lacks and nothing differs.
	RelApart
	// RelConflict: an attribute has another value kind or another place, or the volatile attributes of every type differ.
	RelConflict
)

// String names the relation in the words of the decision.
func (r Relation) String() string {
	switch r {
	case RelSame:
		return "the same"
	case RelWider:
		return "the shape holds the model and more"
	case RelNarrower:
		return "the model holds the shape and more"
	case RelApart:
		return "each has what the other lacks"
	}
	return "in conflict"
}

// place is where an attribute of a type has its value: in the document or in the table of the type's volatile values.
type place struct {
	volatile bool
	kind     model.BaseKind
}

// placesOf indexes a manifest: type number -> attribute number -> place.
func placesOf(m Manifest) map[int]map[int]place {
	out := make(map[int]map[int]place, len(m.Types))
	for _, t := range m.Types {
		attrs := make(map[int]place, len(t.Docs)+len(t.State))
		for _, c := range t.Docs {
			attrs[c.AttrNo] = place{kind: c.Kind}
		}
		for _, c := range t.State {
			attrs[c.AttrNo] = place{volatile: true, kind: c.Kind}
		}
		out[t.TypeNo] = attrs
	}
	return out
}

// lacks says what of from is not in in: the first type or attribute, in the order of the numbers, or "" when in holds it all.
// A conflict is told apart by conflictOf.
func lacks(in, from map[int]map[int]place) string {
	for _, typeNo := range sortedKeys(from) {
		have, ok := in[typeNo]
		if !ok {
			return fmt.Sprintf("the type %d", typeNo)
		}
		for _, attrNo := range sortedKeys(from[typeNo]) {
			if _, ok := have[attrNo]; !ok {
				return fmt.Sprintf("the attribute %d of the type %d", attrNo, typeNo)
			}
		}
	}
	return ""
}

// conflictOf is the first attribute (in the order of the numbers) that both have in another place or with another kind, or the
// difference of the volatile attributes of every type; "" when there is none.
func conflictOf(a, b Manifest, pa, pb map[int]map[int]place) string {
	if !slices.Equal(a.CommonState, b.CommonState) {
		return "the volatile attributes that every type has differ"
	}
	for _, typeNo := range sortedKeys(pa) {
		other, ok := pb[typeNo]
		if !ok {
			continue
		}
		for _, attrNo := range sortedKeys(pa[typeNo]) {
			x, y := pa[typeNo][attrNo], other[attrNo]
			if _, both := other[attrNo]; !both || x == y {
				continue
			}
			if x.volatile != y.volatile {
				return fmt.Sprintf("the attribute %d of the type %d is volatile on one side and in the document on the other", attrNo, typeNo)
			}
			return fmt.Sprintf("the attribute %d of the type %d has the value kind %q on one side and %q on the other", attrNo, typeNo, x.kind, y.kind)
		}
	}
	return ""
}

// Relate says how the physical shape of a KG and the plan of a model stand to each other. For RelConflict the error says what
// differs (CodeNotAdditive); it is nil otherwise.
func Relate(shape, plan Manifest) (Relation, error) {
	ps, pp := placesOf(shape), placesOf(plan)
	if c := conflictOf(shape, plan, ps, pp); c != "" {
		return RelConflict, notAdditive("the shape and the model cannot hold one another: %s", c)
	}
	shapeLacks, planLacks := lacks(ps, pp) != "", lacks(pp, ps) != ""
	switch {
	case !shapeLacks && !planLacks:
		return RelSame, nil
	case !shapeLacks:
		return RelWider, nil
	case !planLacks:
		return RelNarrower, nil
	}
	return RelApart, nil
}

// ManifestOf is the manifest the plan of a model would have for the KG number kgNo (Build's, without its statements): what a server
// compares with the shape of a KG before it reads or writes. The statistics are said as made.
func ManifestOf(reg *model.Registry, search SearchSet, kgNo int64) (Manifest, error) {
	sh, err := collect(reg)
	if err != nil {
		return Manifest{}, err
	}
	return newManifest(reg, sh, kgNo, NewSearchSet(search...))
}

// Covers is nil when have holds want: every type of want, and every attribute of it in the same place with the same value kind, and
// the same volatile attributes of every type. It is what Diff(want, have) being an addition says of the shape, less the generator and
// the search set. Otherwise it is CodeNotAdditive with the first thing that have lacks or that differs.
func Covers(have, want Manifest) error {
	ph, pw := placesOf(have), placesOf(want)
	if c := conflictOf(have, want, ph, pw); c != "" {
		return notAdditive("%s", c)
	}
	if missing := lacks(ph, pw); missing != "" {
		return notAdditive("%s is not in the schema", missing)
	}
	return nil
}

// Keeping is next with what only shape has kept (ADR-0142 decision 8, ADR-0149): the types, the attributes of the documents and of
// the tables of volatile values, and the attributes of the search set. A physical addition plans to it instead of next, so a model
// that left an attribute (a deleted or reverted organisation property) or an index does not make the shape smaller: Diff(shape,
// Keeping(shape, next)) is an addition whenever the two do not conflict. The hashes, the generator and the state are next's; the
// statistics groups of a type the shape has are the shape's (Diff adds the groups of the new attributes). A conflict is
// CodeNotAdditive, as Relate says it.
func Keeping(shape, next Manifest) (Manifest, error) {
	if rel, err := Relate(shape, next); rel == RelConflict {
		return Manifest{}, err
	}
	nextTypes := map[int]TypeSummary{}
	for _, t := range next.Types {
		nextTypes[t.TypeNo] = t
	}
	out := next
	out.Types = nil
	seen := map[int]bool{}
	for _, t := range shape.Types {
		seen[t.TypeNo] = true
		n, ok := nextTypes[t.TypeNo]
		if !ok {
			out.Types = append(out.Types, t)
			continue
		}
		n.Docs = unionColumns(n.Docs, t.Docs)
		n.State = unionColumns(n.State, t.State)
		n.Search = unionInts(n.Search, t.Search)
		n.Stats = t.Stats
		out.Types = append(out.Types, n)
	}
	for _, t := range next.Types {
		if !seen[t.TypeNo] {
			out.Types = append(out.Types, t)
		}
	}
	sort.SliceStable(out.Types, func(i, j int) bool { return out.Types[i].TypeNo < out.Types[j].TypeNo })
	return out, nil
}

// unionColumns is a with the columns of b that a lacks, in the order of the attribute numbers.
func unionColumns(a, b []Column) []Column {
	have := map[int]bool{}
	out := slices.Clone(a)
	for _, c := range a {
		have[c.AttrNo] = true
	}
	for _, c := range b {
		if !have[c.AttrNo] {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].AttrNo < out[j].AttrNo })
	return out
}

// unionInts is the sorted union of two lists of numbers, each number once.
func unionInts(a, b []int) []int {
	if len(a)+len(b) == 0 {
		return nil
	}
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

func sortedKeys[V any](m map[int]V) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
