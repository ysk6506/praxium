package main

import (
	"encoding/hex"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// identityExceptionsOf are the decisions of people the identification reads (ADR-0242 decision 3), made of the items of the exceptions among items: for each row, the keys
// of its objects that are identifiers of a scheme and the representative records of its objects. A pair that is one thing gives one edge, between the first key of each of
// its two objects; a pair that is two things gives every pair of one key of each. Every edge of a row carries its two objects (ADR-0266 decision 4). A row whose objects
// have neither such keys nor records gives the edge of its two objects alone (rowEdges).
func identityExceptionsOf(reg *model.Registry, items []definitions.ResolvedItem) []ingest.IdentityException {
	var out []ingest.IdentityException
	for _, it := range items {
		if it.Kind != definitions.KindIdentityExceptions {
			continue
		}
		doc, problems := duplicates.ParseExceptions(it.Body)
		ot, ok := reg.ObjectTypeByName(doc.Type)
		if len(duplicates.Usable(problems)) > 0 || !ok {
			continue
		}
		for i, row := range duplicates.SettleKeys(doc.Rows) {
			out = append(out, rowEdges(ot.TypeNo, ot.ID.String(), row, doc.Rows[i].Hash())...)
		}
	}
	return out
}

// rowEdges are the edges of one row, each saying which row it is of (hash). A row with no two keys to join or keep apart and no record gives one edge of its two objects
// alone, so that what came of it is told too (ADR-0266 decision 6).
func rowEdges(typeNo int, typeID string, row duplicates.ExceptionRow, hash string) []ingest.IdentityException {
	out := edgesOf(typeNo, typeID, row)
	if len(out) == 0 && len(row.Pair) == 2 {
		edge, sides := edgeOf(typeNo, typeID, row)
		edge.Sides, edge.Survivor = sides, row.Survivor
		out = []ingest.IdentityException{edge}
	}
	for i := range out {
		out[i].TypeID, out[i].RowHash = typeID, hash
	}
	return out
}

// edgeOf is the pair of a row as an edge with no keys, and its two objects with what finds each: the object that stays comes first, the one the row names, else the first
// of the pair (the identification chooses between the two by the ids the KG has).
func edgeOf(typeNo int, typeID string, row duplicates.ExceptionRow) (ingest.IdentityException, []ingest.ExceptionSide) {
	first, second := row.Pair[0], row.Pair[1]
	if row.Survivor == second {
		first, second = second, first
	}
	edge := ingest.IdentityException{TypeNo: typeNo, TypeID: typeID, Pair: [2]string{first, second}, Same: row.Verdict == duplicates.VerdictSame}
	return edge, []ingest.ExceptionSide{decisionSide(row, first), decisionSide(row, second)}
}

// edgesOf are the edges one row gives.
func edgesOf(typeNo int, typeID string, row duplicates.ExceptionRow) []ingest.IdentityException {
	if len(row.Pair) != 2 {
		return nil
	}
	edge, sides := edgeOf(typeNo, typeID, row)
	a, b := sides[0].Keys, sides[1].Keys
	var out []ingest.IdentityException
	switch {
	case edge.Same && len(a) > 0 && len(b) > 0:
		e := edge
		e.A, e.B = a[0], b[0]
		if row.Survivor != "" {
			e.Prefer = a
		}
		out = []ingest.IdentityException{e}
	case !edge.Same:
		out = noLinkEdges(typeNo, a, b)
	}
	if len(out) == 0 && len(sides[0].Records)+len(sides[1].Records) > 0 {
		// no two keys to join or keep apart: the records alone say where the objects stand
		out = []ingest.IdentityException{edge}
	}
	for i := range out {
		out[i].Sides, out[i].Survivor = sides, row.Survivor
	}
	return out
}

// decisionSide is one object of a row with what finds where it stands: its keys, in the order of their signatures, and its representative records.
func decisionSide(row duplicates.ExceptionRow, object string) ingest.ExceptionSide {
	side := ingest.ExceptionSide{Object: object}
	for _, k := range row.Keys {
		if k.Object != object {
			continue
		}
		if h, ok := ingest.ExceptionKeyHash(k.Scheme, k.Value); ok {
			side.Keys = append(side.Keys, h)
		}
	}
	sort.Slice(side.Keys, func(i, j int) bool { return string(side.Keys[i][:]) < string(side.Keys[j][:]) })
	for _, r := range row.Records {
		hash, err := hex.DecodeString(r.Hash)
		if r.Object == object && err == nil && len(hash) == len(ingest.ExceptionRecord{}.Hash) {
			side.Records = append(side.Records, ingest.ExceptionRecord{Feed: r.Feed, Hash: [16]byte(hash)})
		}
	}
	return side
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
