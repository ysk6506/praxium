package ingest

import (
	"cmp"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
)

// The split of a group of records that share keys, when its keys have two values of a strong key (ADR-0266 decision 2.4, identdisputes.go).

// JoinKey is one key of one pair (a record and a feed) of a group. Key is what names the key (the same text for the same key), Order the place of the key in the order of
// the model, and Added says that a decision gave the key to the pair, not its record. Apart are the sides of the decisions of different the key is on, each as the number
// of the decision times two plus the side, and Trees the numbers of the trees of the decisions of same it is on.
type JoinKey struct {
	Pair   int64
	Key    string
	Order  int
	Strong bool
	Added  bool
	Apart  []int
	Trees  []int
}

// JoinGroup is the keys of the pairs of one group.
type JoinGroup struct{ Keys []JoinKey }

// GroupSplit is what the values that are nobody's and the decisions of different make of a group: the keys taken from the pairs because they are nobody's (Refused) or
// because a decision keeps their object apart from the one of the pair (Parted), the pairs that are told of a value, the part each pair that keeps a key is of (the
// smallest pair of its part) and the pairs left with none. Contradicted are the numbers of the decisions of different a record of the group contradicts.
type GroupSplit struct {
	Refused      []JoinKey
	Parted       []JoinKey
	Told         []int64
	Parts        map[int64]int64
	Bare         []int64
	Contradicted []int
}

// contradictions are the decisions of different the data contradicts (ADR-0266 decision 5): a record gives a strong key of each side, one key of both or two. The
// decision still holds (the sides are not joined), and is told as contradicted. A weak key the two have in common says nothing: a decision of different is what keeps
// two things with one name apart.
func contradictions(g JoinGroup) []int {
	type at struct {
		pair     int64
		decision int
	}
	sides := map[at]int{}
	var out []int
	for _, k := range g.Keys {
		if k.Added || !k.Strong {
			continue
		}
		for _, a := range k.Apart {
			d := at{k.Pair, a / 2}
			sides[d] |= 1 << (a % 2)
			if sides[d] == 3 && !slices.Contains(out, d.decision) {
				out = append(out, d.decision)
			}
		}
	}
	slices.Sort(out)
	return out
}

// SplitGroup judges the values of the keys the records of a group give and gives the parts of what is left. A key a decision gave a pair is not judged, and is taken away
// with the rest when it is disputed. What is left of a group that holds both sides of a different is joined as ComputeGroups joins: the keys the decisions of same gave
// first, then the keys of each record, one that would bring the two sides together left out.
func SplitGroup(g JoinGroup) GroupSplit {
	keys, names := joinKeys(g)
	records, added := joinRecordsOf(g, keys, names)
	byName, byKey := map[string]KeyHash{}, map[KeyHash]GroupKey{}
	for sig, name := range names {
		byName[name], byKey[sig] = sig, keys[joinSig{sig}]
	}
	sides := joinSides(g, byName)
	found := findDisputes(records, sidesOfKeys(sides))
	w := &groupWork{keys: byKey, sides: sides}
	w.records, _, _ = found.strip(records)
	w.all = newGroupSets(byKey)
	out := GroupSplit{Parts: map[int64]int64{}, Contradicted: contradictions(g)}
	first := w.joinPairs(g, byName, found.keys, added)
	smallest := map[KeyHash]int64{}
	for pair, sig := range first {
		root := w.all.find(sig)
		if m, ok := smallest[root]; !ok || pair < m {
			smallest[root] = pair
		}
	}
	pairs := map[int64]bool{}
	for _, k := range g.Keys {
		pairs[k.Pair] = true
		sig := byName[k.Key]
		switch at, ok := first[k.Pair]; {
		case found.keys[sig]:
			out.Refused = append(out.Refused, JoinKey{Pair: k.Pair, Key: k.Key})
		case ok && w.all.find(at) != w.all.find(sig):
			out.Parted = append(out.Parted, JoinKey{Pair: k.Pair, Key: k.Key})
		}
	}
	for pair := range pairs {
		if sig, ok := first[pair]; ok {
			out.Parts[pair] = smallest[w.all.find(sig)]
		} else {
			out.Bare = append(out.Bare, pair)
		}
		if found.told[strconv.FormatInt(pair, 10)] {
			out.Told = append(out.Told, pair)
		}
	}
	slices.Sort(out.Told)
	slices.Sort(out.Bare)
	return out
}

// joinPairs joins the keys of the group and gives the first key of each pair: the keys a decision gave a pair to its first key, then the keys of the records.
func (w *groupWork) joinPairs(g JoinGroup, byName map[string]KeyHash, disputed map[KeyHash]bool, added []joinAdded) map[int64]KeyHash {
	first := map[int64]KeyHash{}
	for i := range w.records {
		r := &w.records[i]
		if len(r.Keys) == 0 {
			continue
		}
		slices.SortFunc(r.Keys, compareGroupKeys)
		pair, _ := strconv.ParseInt(r.ID, 10, 64)
		first[pair] = r.Keys[0].Sig
	}
	w.records = slices.DeleteFunc(w.records, func(r GroupRecord) bool { return len(r.Keys) == 0 })
	slices.SortFunc(w.records, func(a, b GroupRecord) int { return cmp.Compare(a.ID, b.ID) })
	for _, a := range added {
		if disputed[a.sig] {
			continue
		}
		if at, ok := first[a.pair]; ok {
			w.all.union(at, a.sig)
		} else {
			first[a.pair] = a.sig
		}
	}
	w.joinRecords()
	return first
}

// joinSides are the two sides of every decision of different the keys of the group are on.
func joinSides(g JoinGroup, byName map[string]KeyHash) []groupSides {
	sides := map[int]*groupSides{}
	var order []int
	for _, k := range g.Keys {
		for _, a := range k.Apart {
			s, ok := sides[a/2]
			if !ok {
				s = &groupSides{}
				sides[a/2], order = s, append(order, a/2)
			}
			if sig := byName[k.Key]; !slices.Contains(s.keys[a%2], sig) {
				s.keys[a%2] = append(s.keys[a%2], sig)
			}
		}
	}
	slices.Sort(order)
	out := make([]groupSides, len(order))
	for i, n := range order {
		out[i] = *sides[n]
	}
	return out
}

// sidesOfKeys are the sides each key is on.
func sidesOfKeys(sides []groupSides) keySides {
	out := keySides{}
	for i, s := range sides {
		for side, keys := range s.keys {
			for _, sig := range keys {
				out[sig] = append(out[sig], i*2+side)
			}
		}
	}
	return out
}

type joinSig struct{ Sig KeyHash }

// joinKeys numbers the keys of a group in the order of the model, then of their names (the signature is at the end of a name).
func joinKeys(g JoinGroup) (map[joinSig]GroupKey, map[KeyHash]string) {
	byName := map[string]JoinKey{}
	for _, k := range g.Keys {
		// the key as a record gives it, when one does: a key a decision gave has the place of another key of the pair
		if old, ok := byName[k.Key]; !ok || old.Added {
			byName[k.Key] = k
		}
	}
	sorted := make([]JoinKey, 0, len(byName))
	for _, k := range byName {
		sorted = append(sorted, k)
	}
	signature := func(name string) string { return name[strings.LastIndexByte(name, ':')+1:] }
	slices.SortFunc(sorted, func(a, b JoinKey) int {
		if a.Order != b.Order {
			return a.Order - b.Order
		}
		if c := strings.Compare(signature(a.Key), signature(b.Key)); c != 0 {
			return c
		}
		return strings.Compare(a.Key, b.Key)
	})
	keys, names := map[joinSig]GroupKey{}, map[KeyHash]string{}
	for i, k := range sorted {
		var sig KeyHash
		binary.BigEndian.PutUint64(sig[:8], uint64(i))
		typ := k.Key[:strings.IndexByte(k.Key, ':')]
		keys[joinSig{sig}] = GroupKey{Sig: sig, Ord: i, Stage: k.Order, Method: typ + "/" + strconv.Itoa(k.Order), Strong: k.Strong}
		names[sig] = k.Key
	}
	return keys, names
}

type joinAdded struct {
	pair int64
	sig  KeyHash
}

// joinRecordsOf are the pairs as records with the keys their records give, and the keys a decision gave them.
func joinRecordsOf(g JoinGroup, keys map[joinSig]GroupKey, names map[KeyHash]string) ([]GroupRecord, []joinAdded) {
	byName := map[string]GroupKey{}
	sorted := make([]GroupKey, len(keys))
	for _, k := range keys {
		sorted[k.Ord] = k
	}
	for _, k := range sorted {
		byName[names[k.Sig]] = k
	}
	of, trees := map[int64][]GroupKey{}, map[int64][]int{}
	var added []joinAdded
	var pairs []int64
	for _, k := range g.Keys {
		if k.Added {
			added = append(added, joinAdded{k.Pair, byName[k.Key].Sig})
			continue
		}
		if _, ok := of[k.Pair]; !ok {
			pairs = append(pairs, k.Pair)
		}
		of[k.Pair] = append(of[k.Pair], byName[k.Key])
		trees[k.Pair] = append(trees[k.Pair], k.Trees...)
	}
	var out []GroupRecord
	for _, p := range pairs {
		// the pairs are told apart by the number: the order of two that ask for the same join does not matter
		out = append(out, GroupRecord{ID: strconv.FormatInt(p, 10), Keys: of[p], Trees: trees[p]})
	}
	return out, added
}
