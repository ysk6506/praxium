package ingest

import (
	"cmp"
	"maps"
	"slices"
	"strings"
)

// The id of every group (ADR-0266 decision 3). The candidates of a group, the first that stands winning: the root of a tree of the decisions of same, an open object of a
// key of the group, the object its records are under, the object they were under before a merge, a closed object of a key, and else a new id of a key. The ids are given
// rank by rank over every group.

// GroupObject is an object that was ever made: the change it was first opened by and whether it is open.
type GroupObject struct {
	From int64
	Open bool
}

// Group is one object the records are: its keys in their order, its records and its id.
type Group struct {
	ID      string
	Keys    []GroupKey
	Records []string
}

// GroupMemory is what the next computing keeps of a record.
type GroupMemory struct{ Current, Before string }

// GroupResult is the outcome of one computing.
type GroupResult struct {
	Groups  []Group
	Memory  map[string]GroupMemory
	Refused []GroupRefusal
	// Told are the records that are told of a disputed value.
	Told []string
	// Contradicted are the pairs of the decisions of same that the data does not let stand.
	Contradicted [][2]string
}

// ComputeGroups says which records are one object and which id each object has.
func ComputeGroups(records []GroupRecord, rows []GroupDecision, objects map[string]GroupObject) GroupResult {
	found, w, bare, refused := joinGroups(records, rows)
	a := newGroupAssign(w, objects)
	for _, candidates := range []func(int) []string{a.roots, a.open, a.current, a.before, a.closed} {
		for i := range a.groups {
			if a.groups[i].ID == "" {
				a.take(i, candidates(i))
			}
		}
	}
	for i := range a.groups {
		if a.groups[i].ID == "" {
			a.fresh(i)
		}
	}
	memory := a.memory()
	for _, r := range bare {
		memory[r.ID] = bareMemory(r)
	}
	return GroupResult{Groups: a.groups, Memory: memory, Refused: append(refused, w.refused...), Told: slices.Sorted(maps.Keys(found.told)), Contradicted: w.contradicted}
}

// joinGroups is the part of the computing before the ids: the disputed keys taken out, then the keys of the decisions and of the records joined.
func joinGroups(records []GroupRecord, rows []GroupDecision) (disputes, *groupWork, []GroupRecord, []GroupRefusal) {
	records = inTrees(records, rows)
	found := findDisputes(records, sidesOfRows(records, rows))
	kept, bare, refused := found.strip(records)
	w := newGroupWork(kept, rows)
	w.place()
	w.joinSame()
	w.joinRecords()
	return found, w, bare, refused
}

// inTrees gives each record the trees of the decisions of same that hold one of its keys, as the database finds them (DecisionTreesOf, identify_places.go).
func inTrees(records []GroupRecord, rows []GroupDecision) []GroupRecord {
	if !slices.ContainsFunc(rows, func(d GroupDecision) bool { return d.Same }) {
		return records
	}
	w := newGroupWork(records, rows)
	w.place()
	w.joinSame()
	number, on := map[string]int{}, map[KeyHash][]int{}
	for object, at := range w.trees() {
		if _, ok := number[at.Tree]; !ok {
			number[at.Tree] = len(number)
		}
		for _, sig := range w.places[object] {
			on[sig] = append(on[sig], number[at.Tree])
		}
	}
	out := slices.Clone(records)
	for i := range out {
		for _, k := range out[i].Keys {
			out[i].Trees = append(out[i].Trees, on[k.Sig]...)
		}
	}
	return out
}

type groupAssign struct {
	w       *groupWork
	objects map[string]GroupObject
	groups  []Group
	// of is the group of each key, records the records of each group, rootsOf the roots of the trees that stand in it, banned the objects of the other side of a decision of
	// different, claimed the group that has the key that makes an id
	of      map[KeyHash]int
	records [][]GroupRecord
	rootsOf []map[string]bool
	banned  []map[string]bool
	claimed map[string]int
	taken   map[string]bool
}

func newGroupAssign(w *groupWork, objects map[string]GroupObject) *groupAssign {
	a := &groupAssign{w: w, objects: objects, of: map[KeyHash]int{}, claimed: map[string]int{}, taken: map[string]bool{}}
	a.gather()
	for i := range a.groups {
		for _, k := range a.groups[i].Keys {
			a.of[k.Sig], a.claimed[k.Natural] = i, i
		}
	}
	a.rootsOf, a.banned = make([]map[string]bool, len(a.groups)), make([]map[string]bool, len(a.groups))
	for i := range a.groups {
		a.rootsOf[i], a.banned[i] = map[string]bool{}, map[string]bool{}
	}
	a.markRoots()
	a.markBanned()
	return a
}

// gather makes the groups that have records, in the order of their first keys. A record is of the group of its first key.
func (a *groupAssign) gather() {
	byRoot := map[KeyHash][]GroupRecord{}
	for _, r := range a.w.records {
		root := a.w.all.find(r.Keys[0].Sig)
		byRoot[root] = append(byRoot[root], r)
	}
	keys := map[KeyHash][]GroupKey{}
	for sig, k := range a.w.keys {
		root := a.w.all.find(sig)
		if _, ok := byRoot[root]; ok {
			keys[root] = append(keys[root], k)
		}
	}
	roots := make([]KeyHash, 0, len(keys))
	for root := range keys {
		slices.SortFunc(keys[root], compareGroupKeys)
		roots = append(roots, root)
	}
	slices.SortFunc(roots, func(x, y KeyHash) int { return compareGroupKeys(keys[x][0], keys[y][0]) })
	for _, root := range roots {
		g := Group{Keys: keys[root]}
		for _, r := range byRoot[root] {
			g.Records = append(g.Records, r.ID)
		}
		a.groups, a.records = append(a.groups, g), append(a.records, byRoot[root])
	}
}

// markRoots gives each group the survivors of the trees of same (without the contradicted rows) that have a key in it.
func (a *groupAssign) markRoots() {
	up, root := a.w.survivors()
	for child, parent := range up {
		for _, o := range []string{child, parent} {
			for _, sig := range a.w.places[o] {
				if i, ok := a.of[sig]; ok {
					a.rootsOf[i][root(o)] = true
				}
			}
		}
	}
}

func (a *groupAssign) markBanned() {
	for _, s := range a.w.sides {
		for side, keys := range s.keys {
			for _, sig := range keys {
				if i, ok := a.of[sig]; ok {
					a.banned[i][s.objects[1-side]] = true
				}
			}
		}
	}
}

// take gives the group the candidate that was opened first, then the smallest id, of those no group has and no decision of different keeps from it.
func (a *groupAssign) take(i int, candidates []string) {
	free := slices.DeleteFunc(candidates, func(id string) bool { return a.taken[id] || a.banned[i][id] })
	if len(free) == 0 {
		return
	}
	best := slices.MinFunc(free, func(x, y string) int {
		return cmp.Or(cmp.Compare(a.objects[x].From, a.objects[y].From), strings.Compare(x, y))
	})
	a.groups[i].ID, a.taken[best] = best, true
}

func (a *groupAssign) roots(i int) []string {
	var out []string
	for id := range a.rootsOf[i] {
		if _, ok := a.objects[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

func (a *groupAssign) open(i int) []string   { return a.natural(i, true) }
func (a *groupAssign) closed(i int) []string { return a.natural(i, false) }

func (a *groupAssign) natural(i int, open bool) []string {
	var out []string
	for _, k := range a.groups[i].Keys {
		if o, ok := a.objects[k.Natural]; ok && o.Open == open {
			out = append(out, k.Natural)
		}
	}
	return out
}

// current are the open objects that hold a record of the group that kept a key and a record of the group that was there before any merge.
func (a *groupAssign) current(i int) []string {
	kept, own := map[string]bool{}, map[string]bool{}
	for _, r := range a.records[i] {
		if r.Kept && r.Current != "" {
			kept[r.Current] = true
		}
		if !r.Kept || r.Before == "" {
			own[r.Current] = true
		}
	}
	var out []string
	for id := range kept {
		if own[id] && a.objects[id].Open {
			out = append(out, id)
		}
	}
	return out
}

// before are the objects the records were under before a merge, without one made from a key another group has.
func (a *groupAssign) before(i int) []string {
	var out []string
	for _, r := range a.records[i] {
		if !r.Kept || r.Before == "" {
			continue
		}
		if j, ok := a.claimed[r.Before]; ok && j != i {
			continue
		}
		if _, ok := a.objects[r.Before]; ok {
			out = append(out, r.Before)
		}
	}
	return out
}

// fresh gives a group that has no candidate the id of a key: the first of the keys of a survivor that stands in it, else its first key.
func (a *groupAssign) fresh(i int) {
	keys := a.groups[i].Keys
	if k, ok := a.survivorKey(i); ok {
		keys = append([]GroupKey{k}, keys...)
	}
	for _, k := range keys {
		if !a.taken[k.Natural] {
			a.groups[i].ID, a.taken[k.Natural] = k.Natural, true
			return
		}
	}
}

// survivorKey is the first key of the group that a survivor stands at, of the first of the survivors (by their ids) that has one in it.
func (a *groupAssign) survivorKey(i int) (GroupKey, bool) {
	for _, id := range slices.Sorted(maps.Keys(a.rootsOf[i])) {
		var base []GroupKey
		for _, k := range a.groups[i].Keys {
			if slices.Contains(a.w.places[id], k.Sig) {
				base = append(base, k)
			}
		}
		if len(base) > 0 {
			return slices.MinFunc(base, compareGroupKeys), true
		}
	}
	return GroupKey{}, false
}

// memory is what the records keep: the object, and the one they were under before a merge moved them (the first of several), which a record that kept none of its keys, or
// that is back under it, does not have.
func (a *groupAssign) memory() map[string]GroupMemory {
	out := map[string]GroupMemory{}
	for i, g := range a.groups {
		for _, r := range a.records[i] {
			m := GroupMemory{Current: g.ID}
			if r.Kept {
				m.Before = r.Before
				if m.Before == "" && r.Current != "" && r.Current != g.ID && !a.taken[r.Current] {
					m.Before = r.Current
				}
			}
			if m.Before == g.ID {
				m.Before = ""
			}
			out[r.ID] = m
		}
	}
	return out
}

// survivors are the parent of every object of a decision of same in force that does not stay, and the survivor of the tree of an object.
func (w *groupWork) survivors() (map[string]string, func(string) string) {
	up := map[string]string{}
	for _, d := range w.rows {
		if !d.Same || d.Survivor == "" || slices.Contains(w.contradicted, *pairOf(d)) {
			continue
		}
		for _, side := range d.Sides {
			if side.ID != d.Survivor {
				up[side.ID] = d.Survivor
			}
		}
	}
	return up, func(o string) string {
		// the rows that are stored make a tree (decision 5); rows kept from before it may not, and a walk longer than the rows is a circle
		for i := 0; i < len(up) && up[o] != ""; i++ {
			o = up[o]
		}
		return o
	}
}
