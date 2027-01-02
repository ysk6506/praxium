package ingest

import "slices"

// What the decisions of same say to the judging of the disputed values (ADR-0266 decision 2.4). A tree of the decisions is one thing: the objects it joins are the groups
// the records make on their own, so every record of such a group is of the tree, and the strong values those records give are values of one thing.

// recordTrees is the tree each record is of, as a number that trees held by one group share; a record of no tree is not in it.
type recordTrees map[int]int

// treesOfRecords finds the tree of each record from the trees that hold a key of it (GroupRecord.Trees) and the groups the records make without the keys that are gone.
// It is nil when no record is of a tree.
func treesOfRecords(records []GroupRecord, gone map[KeyHash]bool) recordTrees {
	if !slices.ContainsFunc(records, func(r GroupRecord) bool { return len(r.Trees) > 0 }) {
		return nil
	}
	group := groupsWithout(records, gone)
	one := numberSets{}
	of := map[int]int{}
	for i, r := range records {
		for _, t := range r.Trees {
			if have, ok := of[group[i]]; ok {
				one.union(have, t)
			} else {
				of[group[i]] = t
			}
		}
	}
	out := recordTrees{}
	for i := range records {
		if t, ok := of[group[i]]; ok {
			out[i] = one.find(t)
		}
	}
	return out
}

// groupsWithout is the group of each record, by the number of one of its records, when the records are joined by the keys that are not gone.
func groupsWithout(records []GroupRecord, gone map[KeyHash]bool) []int {
	one, first := numberSets{}, map[KeyHash]int{}
	for i, r := range records {
		for _, k := range r.Keys {
			if gone[k.Sig] {
				continue
			}
			if have, ok := first[k.Sig]; ok {
				one.union(have, i)
			} else {
				first[k.Sig] = i
			}
		}
	}
	out := make([]int, len(records))
	for i := range out {
		out[i] = one.find(i)
	}
	return out
}

// numberSets is a union-find over numbers; a number that was not joined stands for itself.
type numberSets map[int]int

func (s numberSets) find(x int) int {
	for {
		p, ok := s[x]
		if !ok {
			return x
		}
		if q, ok := s[p]; ok {
			s[x] = q
		}
		x = p
	}
}

func (s numberSets) union(a, b int) {
	if a, b = s.find(a), s.find(b); a != b {
		s[a] = b
	}
}

// oneValues are the strong values the decisions of same make one value, a union-find in which a value that was not joined stands for itself.
type oneValues map[KeyHash]KeyHash

func (s oneValues) find(x KeyHash) KeyHash {
	for {
		p, ok := s[x]
		if !ok {
			return x
		}
		if q, ok := s[p]; ok {
			s[x] = q
		}
		x = p
	}
}

// of reads the values through s.
func (s oneValues) of(set map[KeyHash]bool) map[KeyHash]bool {
	if len(s) == 0 {
		return set
	}
	out := map[KeyHash]bool{}
	for sig := range set {
		out[s.find(sig)] = true
	}
	return out
}

// values makes one value of the values of each strong method the records of one tree give.
func (t recordTrees) values(records []GroupRecord) oneValues {
	type at struct {
		tree   int
		method string
	}
	out, first := oneValues{}, map[at]KeyHash{}
	for i, tree := range t {
		for _, k := range records[i].Keys {
			if !k.Strong {
				continue
			}
			have, ok := first[at{tree, k.Method}]
			if !ok {
				first[at{tree, k.Method}] = k.Sig
				continue
			}
			if a, b := out.find(have), out.find(k.Sig); a != b {
				out[b] = a
			}
		}
	}
	return out
}

// holdsAlone says that every record that gives the value is of one tree.
func (t recordTrees) holdsAlone(records []GroupRecord, v KeyHash) bool {
	trees := map[int]bool{}
	for i, r := range records {
		if !slices.ContainsFunc(r.Keys, func(k GroupKey) bool { return k.Sig == v }) {
			continue
		}
		tree, ok := t[i]
		if !ok {
			return false
		}
		trees[tree] = true
	}
	return len(trees) == 1
}
