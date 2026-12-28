package duplicates

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// A born merge (ADR-0265): the identification of a run made one object of the two keys a decision of same joins (ADR-0242 decision 3), so no object was moved into another.
// The apply of the run records it in the transaction that binds the key (graph.KeyJoin). This file is what the job of the decisions does with such a record: the record of a KG
// that an earlier release joined without one is written here, a split gives both objects their records back by computing them again, and an object that no record is under
// afterwards is retired.

// joinedWithoutRecord says the objects of the row are one object one that holds the keys of both and no merge says so: an earlier release joined them by the identification.
// absorbed is the id of the row that is not live. The row is of same, or of different when the decision was changed after the join.
func (r *Reconciler) joinedWithoutRecord(ctx context.Context, kg graph.KGID, w *work, d Decision, ids [2]string) (rec MergeRecord, found bool, err error) {
	if r.KeyHash == nil {
		return rec, false, nil
	}
	holder, err := r.holderOfBoth(ctx, kg, d, ids)
	if err != nil || holder == "" {
		return rec, false, err
	}
	gone := ids[1]
	if gone == holder {
		gone = ids[0]
	}
	if _, has := w.records[gone]; has || gone == holder {
		return rec, false, nil
	}
	snap, err := r.snapshot(ctx, kg)
	if err != nil {
		return rec, false, err
	}
	if live, err := liveObject(ctx, snap, gone); err != nil || live {
		return rec, false, err
	}
	return MergeRecord{Type: d.TypeID, Survivor: holder, Absorbed: gone, State: MergeMerged, Born: true, Recomputed: true, Recontexted: true}, true, nil
}

// holderOfBoth is the one object that holds the keys the row has for each of its two ids; "" when no one object does, or the row does not tell the keys.
func (r *Reconciler) holderOfBoth(ctx context.Context, kg graph.KGID, d Decision, ids [2]string) (string, error) {
	var holder string
	for _, id := range ids {
		typeNo, sigs := r.keysOfRow(d, id)
		if len(sigs) == 0 {
			return "", nil
		}
		holders, err := r.Ledger.KeyHolders(ctx, kg, typeNo, sigs)
		if err != nil || len(holders) != 1 || (holder != "" && holders[0] != holder) {
			return "", err
		}
		holder = holders[0]
	}
	return holder, nil
}

// recordBorn writes the record of a join an earlier release made, with the lease of the KG. made is false when it cannot be done now.
func (r *Reconciler) recordBorn(ctx context.Context, kg graph.KGID, w *work, rec MergeRecord, sum *Summary) (out MergeRecord, made bool, err error) {
	lease, err := r.Writer.Acquire(ctx, kg)
	if kernel.CodeOf(err) == graph.CodeLeaseHeld {
		sum.Waiting++
		return rec, false, nil
	}
	if err != nil {
		return rec, false, err
	}
	made, err = r.Ledger.Born(ctx, kg, rec)
	if rerr := r.Writer.Release(ctx, lease); err == nil {
		err = rerr
	}
	if err != nil || !made {
		return rec, false, err
	}
	recs, err := r.Ledger.Records(ctx, kg)
	if err != nil {
		return rec, false, err
	}
	for _, x := range recs {
		if x.Absorbed == rec.Absorbed {
			rec = x
		}
	}
	w.records[rec.Absorbed], w.absorbed[rec.Absorbed] = rec, rec
	r.audit("identity_merge_applied", "kg", kg.String(), "survivor", rec.Survivor, "absorbed", rec.Absorbed, "change_seq", rec.MergeSeq, "born", true)
	return rec, true, nil
}

// bornBatch is the batch of the split of a born merge: the other object comes back, empty. The records are computed again into the two objects afterwards, as a KG made from
// nothing computes them under the decision of different.
func (r *Reconciler) bornBatch(ctx context.Context, job SplitJob, rec MergeRecord, chain []string) (SplitPlan, error) {
	ids, err := objectIDs(chain)
	if err != nil {
		return SplitPlan{}, err
	}
	rr, err := kernel.ParseID[graph.ObjectKind](rec.Absorbed)
	if err != nil {
		return SplitPlan{}, err
	}
	top, ok, err := job.Now.Object(ctx, ids[len(ids)-1])
	if err != nil || !ok {
		return SplitPlan{}, kernel.Errorf(graph.CodeBatchInvalid, "the object that holds %s is not in the KG", rec.Absorbed)
	}
	ot, ok := job.Reg.ObjectTypeByNo(top.TypeNo)
	if !ok {
		return SplitPlan{}, kernel.Errorf(graph.CodeBatchInvalid, "the object that holds %s has an unknown type number %d", rec.Absorbed, top.TypeNo)
	}
	s, err := kernel.ParseID[graph.ObjectKind](rec.Survivor)
	if err != nil {
		return SplitPlan{}, err
	}
	return SplitPlan{Batch: graph.Batch{Kind: graph.BatchMerge, EventRef: "duplicates/split/" + rec.Absorbed,
		Objects: []graph.ObjectUpsert{{Type: ot.ID, Existing: rr, Revive: true, Name: top.Name, MinGrade: top.MinGrade}},
		Events:  []graph.IdentityEvent{{Kind: graph.EventSplit, Retired: rr, Into: s}}}}, nil
}

// retireUnfed retires, after the range of the splits of born merges was computed again, the object of each side that no record is under now: a KG made from nothing under
// the decision of different has no such object.
func (r *Reconciler) retireUnfed(ctx context.Context, kg graph.KGID, recs []MergeRecord) (done bool, err error) {
	var ids []string
	for _, rec := range recs {
		if rec.Born && rec.State == MergeSplit {
			ids = append(ids, rec.Survivor, rec.Absorbed)
		}
	}
	if len(ids) == 0 {
		return true, nil
	}
	unfed, err := r.Ledger.Unfed(ctx, kg, ids)
	if err != nil || len(unfed) == 0 {
		return err == nil, err
	}
	lease, err := r.Writer.Acquire(ctx, kg)
	if kernel.CodeOf(err) == graph.CodeLeaseHeld {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = r.Writer.Release(ctx, lease) }()
	for _, id := range unfed {
		if err := r.retireIfLive(ctx, kg, lease, id); err != nil {
			return false, err
		}
	}
	return true, nil
}

// retireIfLive retires the object as a split retires the one it gives back, unless it is closed already.
func (r *Reconciler) retireIfLive(ctx context.Context, kg graph.KGID, lease graph.Lease, id string) error {
	oid, err := kernel.ParseID[graph.ObjectKind](id)
	if err != nil {
		return err
	}
	snap, err := r.snapshot(ctx, kg)
	if err != nil {
		return err
	}
	if live, err := liveObject(ctx, snap, id); err != nil || !live {
		return err
	}
	return r.retireGhost(ctx, kg, lease, oid)
}
