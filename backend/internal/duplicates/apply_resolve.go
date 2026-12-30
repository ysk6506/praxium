package duplicates

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The objects of a decision in a KG (ADR-0265). The collection of a source joins no two keys for a decision of same: the apply of the decision is the one way two objects
// become one, so that a decision of different can always take it back. A row names its objects by id; a KG that was collected anew may have given an object another id (the
// id follows the first key the object was made with), so an object the KG does not have is found by the keys the row keeps of it.

// liveObject says the KG holds the object now.
func liveObject(ctx context.Context, snap graph.Snapshot, id string) (bool, error) {
	oid, err := kernel.ParseID[graph.ObjectKind](id)
	if err != nil {
		return false, nil
	}
	row, ok, err := snap.Object(ctx, oid)
	return ok && row.SeqTo == 0, err
}

// find is the object of the KG that the row means by id: id itself when the KG has it or merged it, else the one object that holds the keys the row keeps of it (id again
// when none or more than one does).
func (r *Reconciler) find(ctx context.Context, kg graph.KGID, w *work, snap graph.Snapshot, d Decision, id string) (string, error) {
	if _, merged := w.absorbed[id]; merged {
		return id, nil
	}
	if live, err := liveObject(ctx, snap, id); err != nil || live || r.KeyHash == nil {
		return id, err
	}
	typeNo, sigs := r.keysOfRow(d, id)
	if len(sigs) == 0 {
		return id, nil
	}
	holders, err := r.Ledger.KeyHolders(ctx, kg, typeNo, sigs)
	if err != nil || len(holders) != 1 {
		return id, err
	}
	return holders[0], nil
}

// sides are the objects of the KG that a row of same is about, the survivor first. The keys may find, for an id the KG does not have, the very object a decision of
// different holds that id apart from: the id does not mean that object, and the row is left alone (ADR-0265).
func (r *Reconciler) sides(ctx context.Context, kg graph.KGID, w *work, snap graph.Snapshot, d Decision, ids [2]string) (s, rr string, overruled bool, err error) {
	var found [2]string
	for i, id := range ids {
		if found[i], err = r.find(ctx, kg, w, snap, d, id); err != nil {
			return "", "", false, err
		}
		if apart, ok := w.byPair[PairKey(found[i], id)]; ok && found[i] != id && apart.Row.Verdict == VerdictDifferent {
			overruled = true
		}
	}
	return w.canon(found[0]), w.canon(found[1]), overruled, nil
}

// keysOfRow are the type of a decision and the signatures of the keys its row keeps of the object id.
func (r *Reconciler) keysOfRow(d Decision, id string) (typeNo int, sigs []string) {
	tid, err := kernel.ParseID[model.ObjectTypeKind](d.TypeID)
	if err != nil {
		return 0, nil
	}
	ot, ok := r.Reg().ObjectType(tid)
	if !ok {
		return 0, nil
	}
	for _, k := range d.Row.Keys {
		if h, ok := r.KeyHash(k.Scheme, k.Value); ok && k.Object == id {
			sigs = append(sigs, h)
		}
	}
	return ot.TypeNo, sigs
}

// mergeByKeys finds the merge of the objects of a row whose ids this KG does not have: the merge whose two objects held, before it, a key the row keeps of each side.
func (r *Reconciler) mergeByKeys(ctx context.Context, kg graph.KGID, w *work, d Decision) (MergeRecord, bool, error) {
	tid, err := kernel.ParseID[model.ObjectTypeKind](d.TypeID)
	if err != nil || len(d.Row.Keys) == 0 || len(d.Row.Pair) != 2 {
		return MergeRecord{}, false, nil
	}
	for _, id := range w.absorbedIDs() {
		rec := w.absorbed[id]
		if rec.Type != d.TypeID || rec.Cause != "" {
			continue
		}
		// before a merge the two objects held a key each; a born merge has no state before it, and the object that holds both holds them now
		at, sides := graph.ReadPoint{KG: kg, Kind: graph.ReadSeq, Seq: rec.MergeSeq - 1}, []string{rec.Survivor, rec.Absorbed}
		if rec.Born {
			at, sides = graph.ReadPoint{KG: kg, Kind: graph.ReadLatest}, []string{w.canon(rec.Survivor)}
		}
		snap, err := r.Reader.Snapshot(ctx, at)
		if err != nil {
			return MergeRecord{}, false, err
		}
		ids, err := objectIDs(sides)
		if err != nil {
			return MergeRecord{}, false, err
		}
		held, err := StrongKeysOf(ctx, r.Reg(), snap, tid, ids...)
		if err != nil {
			return MergeRecord{}, false, err
		}
		if acrossBoth(d.Row, held) {
			return rec, true, nil
		}
	}
	return MergeRecord{}, false, nil
}

// acrossBoth says the keys held include one the row keeps of each of its two objects.
func acrossBoth(row ExceptionRow, held []ExceptionKey) bool {
	found := map[string]bool{}
	for _, k := range row.Keys {
		for _, h := range held {
			if k.Scheme == h.Scheme && k.Value == h.Value {
				found[k.Object] = true
			}
		}
	}
	return found[row.Pair[0]] && found[row.Pair[1]]
}

// recoverMerge finishes a merge whose batch was applied and whose record was not written (the server died between): the identity history says the object went into the
// survivor, so the record is written from it.
func (r *Reconciler) recoverMerge(ctx context.Context, kg graph.KGID, d Decision, snap graph.Snapshot, m pendingMerge, sum *Summary) error {
	s, rr := m.survivor, m.absorbed
	// an object that went into another has nothing merged into it: what the history says of it is over
	if live, err := liveObject(ctx, snap, s.String()); err != nil || !live {
		if err != nil {
			return err
		}
		return r.setApply(ctx, kg, d, "", nil)
	}
	events, err := snap.IdentityEvents(ctx)
	if err != nil {
		return err
	}
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Kind != graph.EventMerge || e.Retired != rr || e.Into != s {
			continue
		}
		rec := MergeRecord{Type: d.TypeID, Survivor: s.String(), Absorbed: rr.String(), State: MergeMerged, MergeSeq: e.Seq, Cause: m.cause}
		if err := r.Ledger.Merged(ctx, kg, rec); err != nil {
			return err
		}
		sum.Merged++
		if m.cause != "" {
			sum.Collided++
			return r.recontext(ctx, kg, rec, sum)
		}
		return r.setApply(ctx, kg, d, ApplyApplied, nil)
	}
	return r.setApply(ctx, kg, d, "", nil) // the KG has one of the two or neither: there is nothing to merge, as in a KG collected now
}
