package ingest

import (
	"slices"
)

// What the decisions of people say of the ids of the groups (ADR-0266 decisions 3 and 4), apart from the choosing of the ids: the database chooses them
// (pgingest/identify_assign.go) from these and from the memory of the records and the objects.

// GroupMark is what the decisions say of one group.
type GroupMark struct {
	// Roots are the survivors of the trees of same that have a key in the group and are objects of the KG.
	Roots []string
	// Banned are the objects of the other side of a decision of different: the group does not take their ids.
	Banned []string
	// First is the key of a survivor that stands in the group, which a new id is made of before the other keys (HasFirst says that there is one).
	First    KeyHash
	HasFirst bool
}

// DecisionMarks are the marks of the groups ComputeGroups makes of the same input, in the order of its groups.
func DecisionMarks(records []GroupRecord, rows []GroupDecision, objects map[string]GroupObject) []GroupMark {
	_, w, _, _ := joinGroups(records, rows)
	a := newGroupAssign(w, objects)
	out := make([]GroupMark, len(a.groups))
	for i := range out {
		out[i].Roots = a.roots(i)
		for id := range a.banned[i] {
			out[i].Banned = append(out[i].Banned, id)
		}
		if k, ok := a.survivorKey(i); ok {
			out[i].First, out[i].HasFirst = k.Sig, true
		}
	}
	return out
}

// DecisionApart is one side of a decision of different as the keys say it: a group that holds one of the keys does not take the id of Banned, and no group holds keys of
// both sides of one decision (Row and Side name them).
type DecisionApart struct {
	Banned    string
	Keys      []KeyHash
	Row, Side int
}

// DecisionTree is the place of one object of a decision of same in force: the tree it is of (named by one of its objects) and the survivor it is under (the object
// itself when the decisions name none for it).
type DecisionTree struct {
	Tree, Root string
}

// DecisionTreesOf is what the decisions make of the keys their objects stand at (ADR-0266 decisions 2 and 4), for a caller that finds the places itself (the database,
// pgingest/identify_places.go): the tree of every object of a decision of same in force, and the sides of the decisions of different. A decision of same
// that would bring two sides of a different together is not in force, as in ComputeGroups.
func DecisionTreesOf(rows []GroupDecision, places map[string][]KeyHash) (trees map[string]DecisionTree, apart []DecisionApart, against [][2]string) {
	w := &groupWork{keys: map[KeyHash]GroupKey{}, places: places, rows: slices.Clone(rows)}
	for _, keys := range places {
		for _, k := range keys {
			w.keys[k] = GroupKey{Sig: k}
		}
	}
	slices.SortFunc(w.rows, func(a, b GroupDecision) int { return slices.Compare(pairOf(a)[:], pairOf(b)[:]) })
	w.all = newGroupSets(w.keys)
	w.parts()
	w.joinSame()
	trees = w.trees()
	for n, s := range w.sides {
		for side, keys := range s.keys {
			apart = append(apart, DecisionApart{Banned: s.objects[1-side], Keys: keys, Row: n, Side: side})
		}
	}
	return trees, apart, w.contradicted
}

// trees are the objects the decisions of same in force join, each with the tree it is of and the survivor over it.
func (w *groupWork) trees() map[string]DecisionTree {
	_, root := w.survivors()
	joined := map[string]string{}
	var tree func(string) string
	tree = func(o string) string {
		if up, ok := joined[o]; ok && up != o {
			joined[o] = tree(up)
			return joined[o]
		}
		joined[o] = o
		return o
	}
	for _, d := range w.rows {
		if d.Same && !slices.Contains(w.contradicted, *pairOf(d)) {
			a, b := tree(d.Sides[0].ID), tree(d.Sides[1].ID)
			joined[max(a, b)] = min(a, b)
		}
	}
	out := map[string]DecisionTree{}
	for o := range joined {
		out[o] = DecisionTree{Tree: tree(o), Root: root(o)}
	}
	return out
}
