package main

import (
	"crypto/sha256"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The rules of the server (ingest.ComputeGroups) against the reference model over random orders of records and decisions (ADR-0266 "모델과 구현이 같다"): after every
// operation the two give the same groups, the same ids and the same memory. The model is held against the program of the design by identity_model_check_test.go.

func idmKeyHash(k idmKey) ingest.KeyHash {
	sum := sha256.Sum256([]byte(k.String()))
	return ingest.KeyHash(sum[:16])
}

// idmServer gives the server what the model computes from: the records and decisions of after, the memory and the objects of before.
func idmServer(m, before, after *idmModel) ingest.GroupResult {
	// the model orders keys of one scheme by their text, the server by the signature: the place in the order is made of both
	var texts []string
	for _, r := range after.recs {
		for _, k := range r.keys {
			texts = append(texts, k.String())
		}
	}
	sort.Strings(texts)
	texts = slices.Compact(texts)
	key := func(k idmKey) ingest.GroupKey {
		ord, _ := slices.BinarySearch(texts, k.String())
		return ingest.GroupKey{Sig: idmKeyHash(k), Ord: idmPriority[k.scheme]*len(texts) + ord, Stage: idmPriority[k.scheme], Method: k.scheme, Strong: k.scheme == "S" || k.scheme == "U", Natural: m.nat(k)}
	}
	gone := after.disputed()
	var records []ingest.GroupRecord
	for name, r := range after.recs {
		x := ingest.GroupRecord{ID: name}
		for _, k := range r.keys {
			x.Keys = append(x.Keys, key(k))
		}
		if mem := before.mem[name]; mem != nil {
			x.Current, x.Before = mem.cur, mem.pre
			x.Kept = slices.ContainsFunc(r.declared, func(d string) bool { return !gone[d] && slices.Contains(mem.prev, d) })
		}
		records = append(records, x)
	}
	var rows []ingest.GroupDecision
	for _, d := range after.dec {
		row := ingest.GroupDecision{Same: d.verdict == "same", Survivor: d.survivor}
		for i, o := range d.pair {
			side := ingest.GroupSide{ID: o, Records: d.reps[o]}
			for _, k := range d.keys[o] {
				side.Keys = append(side.Keys, idmKeyHash(k))
			}
			row.Sides[i] = side
		}
		rows = append(rows, row)
	}
	objects := map[string]ingest.GroupObject{}
	for id, o := range before.objs {
		objects[id] = ingest.GroupObject{From: int64(o.from), Open: o.open}
	}
	return ingest.ComputeGroups(records, rows, objects)
}

func idmGroupLines(ids []string, records [][]string) string {
	var out []string
	for i, id := range ids {
		names := slices.Clone(records[i])
		sort.Strings(names)
		out = append(out, id+"="+strings.Join(names, ","))
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// [REQ-2028] [REQ-2040] [REQ-2043]
func TestIdentityGroupsOfTheServerAreThoseOfTheModel(t *testing.T) {
	idmEvery(t, func(before, after *idmModel, _ *idmDecision) string {
		got := idmServer(after, before, after)
		var ids, wantIDs []string
		var records, wantRecords [][]string
		for _, g := range got.Groups {
			ids, records = append(ids, g.ID), append(records, g.Records)
		}
		for _, b := range after.out {
			wantIDs, wantRecords = append(wantIDs, b.id), append(wantRecords, b.recs)
		}
		if g, w := idmGroupLines(ids, records), idmGroupLines(wantIDs, wantRecords); g != w {
			return "the server gives " + g + " and the model " + w
		}
		if !slices.Equal(got.Contradicted, after.contradicted) {
			return "the server and the model contradict other rows"
		}
		for name, mem := range got.Memory {
			if x := after.mem[name]; x == nil || x.cur != mem.Current || x.pre != mem.Before {
				return "the server remembers another object of record " + name
			}
		}
		return ""
	})
}
