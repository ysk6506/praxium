package main

import (
	"sort"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// identityExceptionsOf are the decisions of people the identification reads (ADR-0242 decision 3), made of the items of the exceptions among items: for each row, the keys
// of its objects that are identifiers of a scheme. A pair that is one thing gives one edge, between the first key of each of its two objects; a pair that is two things gives
// every pair of one key of each, so that no record may hold both. A row whose objects have no such key gives nothing: it is carried out by the job that applies the
// decisions alone.
func identityExceptionsOf(reg *model.Registry, items []definitions.ResolvedItem) []ingest.IdentityException {
	var out []ingest.IdentityException
	for _, it := range items {
		if it.Kind != definitions.KindIdentityExceptions {
			continue
		}
		doc, problems := duplicates.ParseExceptions(it.Body)
		ot, ok := reg.ObjectTypeByName(doc.Type)
		if len(problems) > 0 || !ok {
			continue
		}
		for _, row := range duplicates.SettleKeys(doc.Rows) {
			out = append(out, edgesOf(ot.TypeNo, ot.ID.String(), row)...)
		}
	}
	return out
}

// edgesOf are the edges one row gives.
func edgesOf(typeNo int, typeID string, row duplicates.ExceptionRow) []ingest.IdentityException {
	if len(row.Pair) != 2 {
		return nil
	}
	keysOf := func(object string) []ingest.KeyHash {
		var hs []ingest.KeyHash
		for _, k := range row.Keys {
			if k.Object != object {
				continue
			}
			if h, ok := ingest.ExceptionKeyHash(k.Scheme, k.Value); ok {
				hs = append(hs, h)
			}
		}
		sort.Slice(hs, func(i, j int) bool { return string(hs[i][:]) < string(hs[j][:]) })
		return hs
	}
	// the object that stays comes first: the one the row names, else the first of the pair (the job that applies the decision chooses the older one, which the definitions do
	// not say)
	first, second := row.Pair[0], row.Pair[1]
	if row.Survivor == second {
		first, second = second, first
	}
	a, b := keysOf(first), keysOf(second)
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	if row.Verdict == duplicates.VerdictSame {
		e := ingest.IdentityException{TypeNo: typeNo, TypeID: typeID, Pair: [2]string{first, second}, A: a[0], B: b[0], Same: true}
		if row.Survivor != "" {
			e.Prefer = a
		}
		return []ingest.IdentityException{e}
	}
	return noLinkEdges(typeNo, a, b)
}

// noLinkEdges are the edges of a pair that is two things: every pair of one key of each. A key both hold gives none (it keeps nothing apart: a record that holds it holds the
// key of each, and would lose its only key, ADR-0255).
func noLinkEdges(typeNo int, a, b []ingest.KeyHash) []ingest.IdentityException {
	var out []ingest.IdentityException
	for _, x := range a {
		for _, y := range b {
			if x != y {
				out = append(out, ingest.IdentityException{TypeNo: typeNo, A: x, B: y})
			}
		}
	}
	return out
}
