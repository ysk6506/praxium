package ingest

import (
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
)

// The split of a group of records that share keys, when its keys have two values of a strong key (ADR-0266 decision 2.4, identdisputes.go).

// JoinKey is one key of one pair (a record and a feed) of a group. Key is what names the key (the same text for the same key), Order the place of the key in the order of
// the model, and Added says that a decision gave the key to the pair, not its record.
type JoinKey struct {
	Pair   int64
	Key    string
	Order  int
	Strong bool
	Added  bool
}

// JoinGroup is the keys of the pairs of one group.
type JoinGroup struct{ Keys []JoinKey }

// GroupSplit is what the values that are nobody's make of a group: the keys taken from the pairs, the pairs that are told, the part each pair that keeps a key is of (the
// smallest pair of its part) and the pairs left with none.
type GroupSplit struct {
	Refused []JoinKey
	Told    []int64
	Parts   map[int64]int64
	Bare    []int64
}

// SplitGroup judges the values of the keys the records of a group give and gives the parts of what is left. A key a decision gave a pair is not judged, and is taken away
// with the rest when it is disputed.
func SplitGroup(g JoinGroup) GroupSplit {
	keys, names := joinKeys(g)
	records, _ := joinRecordsOf(g, keys, names)
	found := findDisputes(records)
	up, first := newGroupSets(map[KeyHash]GroupKey{}), map[int64]KeyHash{}
	for sig := range names {
		up.up[sig] = sig
	}
	byName := map[string]KeyHash{}
	for sig, name := range names {
		byName[name] = sig
	}
	out := GroupSplit{Parts: map[int64]int64{}}
	pairs := map[int64]bool{}
	for _, k := range g.Keys {
		pairs[k.Pair] = true
		sig := byName[k.Key]
		if found.keys[sig] {
			out.Refused = append(out.Refused, JoinKey{Pair: k.Pair, Key: k.Key})
			continue
		}
		if at, ok := first[k.Pair]; ok {
			up.union(at, sig)
			continue
		}
		first[k.Pair] = sig
	}
	smallest := map[KeyHash]int64{}
	for pair, sig := range first {
		root := up.find(sig)
		if m, ok := smallest[root]; !ok || pair < m {
			smallest[root] = pair
		}
	}
	for pair := range pairs {
		if sig, ok := first[pair]; ok {
			out.Parts[pair] = smallest[up.find(sig)]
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

type joinSig struct{ Sig KeyHash }

// joinKeys numbers the keys of a group in the order of the model, then of their names (the signature is at the end of a name).
func joinKeys(g JoinGroup) (map[joinSig]GroupKey, map[KeyHash]string) {
	byName := map[string]JoinKey{}
	for _, k := range g.Keys {
		byName[k.Key] = k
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
	of := map[int64][]GroupKey{}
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
	}
	var out []GroupRecord
	for _, p := range pairs {
		// the pairs are told apart by the number: the order of two that ask for the same join does not matter
		out = append(out, GroupRecord{ID: strconv.FormatInt(p, 10), Keys: of[p]})
	}
	return out, added
}
