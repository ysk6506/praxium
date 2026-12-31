package ingest

import (
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
)

// The split of a group of records that share keys, when its keys have two values of a strong key (ADR-0266 decision 2.4): the joins are made one at a time in the order of
// the keys, and one that would make a group with two values is refused.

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

// SplitGroup says which keys of the pairs are refused, and which part each pair is of (the smallest pair of its part).
func SplitGroup(g JoinGroup) (refused []JoinKey, parts map[int64]int64) {
	keys, names := joinKeys(g)
	records, added := joinRecordsOf(g, keys)
	w := newGroupWork(records, nil)
	for sig, k := range keys {
		if _, ok := w.keys[sig.Sig]; !ok {
			w.keys[sig.Sig] = k
			w.all.up[sig.Sig], w.data.up[sig.Sig] = sig.Sig, sig.Sig
		}
	}
	w.joinRecords()
	for _, x := range w.refused {
		pair, _ := strconv.ParseInt(x.Record, 10, 64)
		refused = append(refused, JoinKey{Pair: pair, Key: names[x.Key]})
	}
	// the decisions of same join after the records, and are not judged by the values
	first := map[int64]KeyHash{}
	for _, r := range w.records {
		pair, _ := strconv.ParseInt(r.ID, 10, 64)
		first[pair] = r.Keys[0].Sig
	}
	for _, a := range added {
		if at, ok := first[a.pair]; ok {
			w.all.union(at, a.sig)
		}
	}
	smallest := map[KeyHash]int64{}
	for pair, sig := range first {
		root := w.all.find(sig)
		if m, ok := smallest[root]; !ok || pair < m {
			smallest[root] = pair
		}
	}
	parts = map[int64]int64{}
	for pair, sig := range first {
		parts[pair] = smallest[w.all.find(sig)]
	}
	return refused, parts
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
		keys[joinSig{sig}] = GroupKey{Sig: sig, Ord: i, Method: typ + "/" + strconv.Itoa(k.Order), Strong: k.Strong}
		names[sig] = k.Key
	}
	return keys, names
}

type joinAdded struct {
	pair int64
	sig  KeyHash
}

// joinRecordsOf are the pairs as records with the keys their records give, and the keys a decision gave them.
func joinRecordsOf(g JoinGroup, keys map[joinSig]GroupKey) ([]GroupRecord, []joinAdded) {
	byName := map[string]GroupKey{}
	sorted := make([]GroupKey, len(keys))
	for _, k := range keys {
		sorted[k.Ord] = k
	}
	_, names := joinKeys(g)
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
