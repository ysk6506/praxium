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
// have neither such keys nor records gives nothing: it is carried out by the job that applies the decisions alone.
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
	// the object that stays comes first: the one the row names, else the first of the pair (the identification chooses between the two by the ids the KG has)
	first, second := row.Pair[0], row.Pair[1]
	if row.Survivor == second {
		first, second = second, first
	}
	sides := []ingest.ExceptionSide{decisionSide(row, first), decisionSide(row, second)}
	a, b := sides[0].Keys, sides[1].Keys
	edge := ingest.IdentityException{TypeNo: typeNo, TypeID: typeID, Pair: [2]string{first, second}, Same: row.Verdict == duplicates.VerdictSame}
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
