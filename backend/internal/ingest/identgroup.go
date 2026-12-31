package ingest

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
)

// Which records are one object (ADR-0266 decision 2), computed from the keys the records give and the decisions of people, with nothing read from an index, a merge record
// or a history. identassign.go gives each group its id (decision 3). The function is pure: the same input gives the same answer. It computes the records of one type whose
// keys are complete (a child's keys carry the ids of its parents, so the caller computes the parents first); the range the caller gives is closed (decision 9): every record
// that gives a key of a record in it is in it too.

// GroupKey is one identity key a record gives.
type GroupKey struct {
	Sig KeyHash
	// Ord is the place of the key in the order the model puts the keys of the type in; keys of one place are ordered by their signatures.
	Ord int
	// Method is the identifier scheme, or the properties joined, that the key is made of. Two groups that have strong keys of one method are two things (a group holds
	// every record of a key, so two groups have two values).
	Method string
	Strong bool
	// Natural is the id the key makes (NewObjectID of the type and the key).
	Natural string
}

// GroupRecord is one record and feed with the keys it gives now.
type GroupRecord struct {
	// ID names the record in a KG and in another (the hash of source, dataset and original key, with the feed): a decision keeps it of its representative records.
	ID   string
	Keys []GroupKey
	// Current is the object the record was under, Before the one it was under before a merge moved it, and Kept says that it gives one of the keys it gave then.
	Current, Before string
	Kept            bool
}

// GroupSide is one object of a decision as the row keeps it.
type GroupSide struct {
	ID      string
	Records []string
	Keys    []KeyHash
}

// GroupDecision is one row of the decisions. Survivor is the id of the side that stays when the two are one.
type GroupDecision struct {
	Sides    [2]GroupSide
	Same     bool
	Survivor string
}

// GroupRefusal is a key of a record that is not joined to the first key of the record: the two would be two things that a decision keeps apart, or have two strong values.
type GroupRefusal struct {
	Record string
	Key    KeyHash
}

type groupWork struct {
	keys    map[KeyHash]GroupKey
	records []GroupRecord
	rows    []GroupDecision
	// places are the keys each object of a decision stands at (decision 4), sides the two sides of each decision of different
	places map[string][]KeyHash
	sides  []groupSides
	// all joins the keys, data only those the records joined: two strong values are judged over data (decision 2.4)
	all, data    *groupSets
	contradicted [][2]string
	refused      []GroupRefusal
}

// groupSides are the two sides of one decision of different: the keys of one object that are not keys of the other.
type groupSides struct {
	objects [2]string
	keys    [2][]KeyHash
}

func compareGroupKeys(a, b GroupKey) int {
	if d := cmp.Compare(a.Ord, b.Ord); d != 0 {
		return d
	}
	return bytes.Compare(a.Sig[:], b.Sig[:])
}

func newGroupWork(records []GroupRecord, rows []GroupDecision) *groupWork {
	w := &groupWork{keys: map[KeyHash]GroupKey{}, places: map[string][]KeyHash{}}
	for _, r := range records {
		if len(r.Keys) == 0 {
			continue
		}
		r.Keys = slices.Clone(r.Keys)
		slices.SortFunc(r.Keys, compareGroupKeys)
		r.Keys = slices.CompactFunc(r.Keys, func(a, b GroupKey) bool { return a.Sig == b.Sig })
		w.records = append(w.records, r)
		for _, k := range r.Keys {
			w.keys[k.Sig] = k
		}
	}
	slices.SortFunc(w.records, func(a, b GroupRecord) int { return strings.Compare(a.ID, b.ID) })
	w.rows = slices.Clone(rows)
	slices.SortFunc(w.rows, func(a, b GroupDecision) int { return slices.Compare(pairOf(a)[:], pairOf(b)[:]) })
	w.all, w.data = newGroupSets(w.keys), newGroupSets(w.keys)
	return w
}

// pairOf is the two ids of a row, the smaller first.
func pairOf(d GroupDecision) *[2]string {
	a, b := d.Sides[0].ID, d.Sides[1].ID
	if a > b {
		a, b = b, a
	}
	return &[2]string{a, b}
}

// place finds where every object of a decision stands: the key that made its id, else, row by row, the first keys of its representative records, else its other keys.
func (w *groupWork) place() {
	natural := map[string]KeyHash{}
	for sig, k := range w.keys {
		natural[k.Natural] = sig
	}
	first := map[string]KeyHash{}
	for _, r := range w.records {
		first[r.ID] = r.Keys[0].Sig
	}
	for _, d := range w.rows {
		for _, side := range d.Sides {
			if sig, ok := natural[side.ID]; ok {
				w.places[side.ID] = []KeyHash{sig}
				continue
			}
			w.places[side.ID] = append(w.places[side.ID], w.placeOfSide(side, first)...)
		}
	}
	for _, d := range w.rows {
		if d.Same {
			continue
		}
		a, b := d.Sides[0].ID, d.Sides[1].ID
		w.sides = append(w.sides, groupSides{objects: [2]string{a, b}, keys: [2][]KeyHash{keysWithout(w.places[a], w.places[b]), keysWithout(w.places[b], w.places[a])}})
	}
}

func (w *groupWork) placeOfSide(side GroupSide, first map[string]KeyHash) []KeyHash {
	var out []KeyHash
	for _, id := range side.Records {
		if sig, ok := first[id]; ok {
			out = append(out, sig)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, sig := range side.Keys {
		if _, ok := w.keys[sig]; ok {
			out = append(out, sig)
		}
	}
	return out
}

func keysWithout(a, b []KeyHash) []KeyHash {
	var out []KeyHash
	for _, k := range a {
		if !slices.Contains(b, k) {
			out = append(out, k)
		}
	}
	return out
}

// joinSame joins the keys of each tree of the decisions of same before the records do, but not a row that would bring two sides of a decision of different together
// (decision 2.2): that row is left and told as contradicted.
func (w *groupWork) joinSame() {
	trees := map[string]string{}
	root := func(o string) string {
		for trees[o] != "" {
			o = trees[o]
		}
		return o
	}
	members := map[string][]string{}
	of := func(o string) []string {
		if m, ok := members[o]; ok {
			return m
		}
		return []string{o}
	}
	for _, d := range w.rows {
		if !d.Same {
			continue
		}
		a, b := root(d.Sides[0].ID), root(d.Sides[1].ID)
		joined := append(slices.Clone(of(a)), of(b)...)
		var keys []KeyHash
		for _, o := range joined {
			keys = append(keys, w.places[o]...)
		}
		if w.holdsApart(joined, keys) {
			w.contradicted = append(w.contradicted, *pairOf(d))
			continue
		}
		if a != b {
			trees[b], members[a] = a, joined
		}
		for i := 1; i < len(keys); i++ {
			w.all.union(keys[0], keys[i])
		}
	}
}

// holdsApart says that one tree with these objects and these keys would hold both of a decision of different, or both its sides.
func (w *groupWork) holdsApart(objects []string, keys []KeyHash) bool {
	groups := map[KeyHash]bool{}
	for _, k := range keys {
		groups[w.all.find(k)] = true
	}
	for _, s := range w.sides {
		if slices.Contains(objects, s.objects[0]) && slices.Contains(objects, s.objects[1]) {
			return true
		}
		touches := func(side []KeyHash) bool {
			return slices.ContainsFunc(side, func(k KeyHash) bool { return groups[w.all.find(k)] })
		}
		if touches(s.keys[0]) && touches(s.keys[1]) {
			return true
		}
	}
	return false
}

// RefuseJoins says which keys of the records are not joined to their first key when no decision is made (ADR-0266 decision 2.4). The records are the sets of keys, each
// once: the answer depends on the sets alone.
func RefuseJoins(records []GroupRecord) []GroupRefusal {
	w := newGroupWork(records, nil)
	w.joinRecords()
	return w.refused
}

// groupEdge is a key of a record to be joined to the first key of the record.
type groupEdge struct {
	a, b GroupKey
	rec  string
}

// edges are the joins the records ask for, in the order of the keys.
func (w *groupWork) edges() []groupEdge {
	var edges []groupEdge
	for _, r := range w.records {
		for _, k := range r.Keys[1:] {
			edges = append(edges, groupEdge{r.Keys[0], k, r.ID})
		}
	}
	slices.SortStableFunc(edges, func(x, y groupEdge) int {
		return cmp.Or(compareGroupKeys(x.a, y.a), compareGroupKeys(x.b, y.b))
	})
	return edges
}

// joinRecords joins the keys each record gives, one pair at a time in the order of the keys (decision 2.4).
func (w *groupWork) joinRecords() {
	apart, strong := w.apart(), w.strongMethods()
	for _, e := range w.edges() {
		a, b := w.all.find(e.a.Sig), w.all.find(e.b.Sig)
		da, db := w.data.find(e.a.Sig), w.data.find(e.b.Sig)
		if a == b && da == db {
			continue
		}
		if apart.meet(a, b) || (da != db && shareMethod(strong[da], strong[db])) {
			if a != b {
				w.refused = append(w.refused, GroupRefusal{Record: e.rec, Key: e.b.Sig})
			}
			continue
		}
		apart.join(a, b, w.all.union(e.a.Sig, e.b.Sig))
		if da != db {
			methods := append(slices.Clone(strong[da]), strong[db]...)
			strong[w.data.union(e.a.Sig, e.b.Sig)] = methods
		}
	}
}

// strongMethods are, for every key, the methods of the strong keys of its group (at the start the key alone).
func (w *groupWork) strongMethods() map[KeyHash][]string {
	out := map[KeyHash][]string{}
	for sig, k := range w.keys {
		if k.Strong {
			out[sig] = []string{k.Method}
		}
	}
	return out
}

// shareMethod says that two groups have strong keys of one method: two groups never hold one key, so they have two values.
func shareMethod(a, b []string) bool {
	return slices.ContainsFunc(a, func(m string) bool { return slices.Contains(b, m) })
}

// groupApart is, for every group, the sides of the decisions of different it holds: a bit of side 0 or 1 of a decision.
type groupApart map[KeyHash]map[int]uint8

func (w *groupWork) apart() groupApart {
	out := groupApart{}
	for n, s := range w.sides {
		for side, keys := range s.keys {
			for _, k := range keys {
				root := w.all.find(k)
				if out[root] == nil {
					out[root] = map[int]uint8{}
				}
				out[root][n] |= 1 << side
			}
		}
	}
	return out
}

// meet says that the groups hold the two sides of a decision.
func (g groupApart) meet(a, b KeyHash) bool {
	if a == b {
		return false
	}
	for n, bits := range g[a] {
		other := g[b][n]
		if (bits&1 != 0 && other&2 != 0) || (bits&2 != 0 && other&1 != 0) {
			return true
		}
	}
	return false
}

func (g groupApart) join(a, b, root KeyHash) {
	if a == b {
		return
	}
	merged := map[int]uint8{}
	for _, m := range []map[int]uint8{g[a], g[b]} {
		for n, bits := range m {
			merged[n] |= bits
		}
	}
	g[root] = merged
}

// groupSets is a union-find over the keys.
type groupSets struct{ up map[KeyHash]KeyHash }

func newGroupSets(keys map[KeyHash]GroupKey) *groupSets {
	s := &groupSets{up: make(map[KeyHash]KeyHash, len(keys))}
	for sig := range keys {
		s.up[sig] = sig
	}
	return s
}

func (s *groupSets) find(x KeyHash) KeyHash {
	for s.up[x] != x {
		s.up[x] = s.up[s.up[x]]
		x = s.up[x]
	}
	return x
}

// union joins the sets of two keys and gives the key the set is found by.
func (s *groupSets) union(a, b KeyHash) KeyHash {
	a, b = s.find(a), s.find(b)
	if a != b {
		s.up[a] = b
	}
	return b
}
