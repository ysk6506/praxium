package main

import (
	"sort"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// identityExceptionsOf are the decisions of people the identification reads (ADR-0242 decision 3), made of the items of the exceptions among items: for each row of a pair
// that is two things, every pair of one key of each of its objects, of the keys that are identifiers of a scheme, so that no record may hold both. A pair that is one thing
// gives nothing: the apply of the decision alone merges, so that there is one way two objects become one and a decision of different can take it back (ADR-0265).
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
			out = append(out, edgesOf(ot.TypeNo, row)...)
		}
	}
	return out
}

// edgesOf are the edges one row gives.
func edgesOf(typeNo int, row duplicates.ExceptionRow) []ingest.IdentityException {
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
	if row.Verdict == duplicates.VerdictSame {
		return nil
	}
	a, b := keysOf(row.Pair[0]), keysOf(row.Pair[1])
	if len(a) == 0 || len(b) == 0 {
		return nil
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
