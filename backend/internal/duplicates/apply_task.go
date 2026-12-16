package duplicates

import (
	"context"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// decide applies one row: a pair decided to be the same is merged, a pair decided to be different that was merged is split, and any other pair of the verdict different
// is looked at for a strong key it has gained since.
func (r *Reconciler) decide(ctx context.Context, kg graph.KGID, w *work, d Decision, sum *Summary) error {
	a, b, err := pairIDs(d.Row)
	if err != nil {
		return nil // a row that does not hold two ids is a problem of the check of the document, which does not let it in
	}
	if d.Row.Verdict == VerdictSame {
		return r.applySame(ctx, kg, w, d, sum)
	}
	if rec, merged := w.mergeOf(d.Row); merged {
		return r.applySplit(ctx, kg, rec, d, sum)
	}
	return r.checkContradiction(ctx, kg, d, a, b, sum)
}

// mergeOf finds the merge that put the two objects of a row together, whichever went into the other.
func (w *work) mergeOf(row ExceptionRow) (MergeRecord, bool) {
	for _, id := range row.Pair {
		if rec, ok := w.absorbed[id]; ok && PairKey(rec.Survivor, rec.Absorbed) == row.Key() {
			return rec, true
		}
	}
	return MergeRecord{}, false
}

func (r *Reconciler) snapshot(ctx context.Context, kg graph.KGID) (graph.Snapshot, error) {
	return r.Reader.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadLatest})
}

func (r *Reconciler) job(snap graph.Snapshot) MergeJob {
	j := MergeJob{Reg: r.Reg(), Snap: snap, MaxLinks: r.MaxLinks}
	if r.Placer != nil {
		j.Placer = r.Placer()
	}
	return j
}

// applySame merges a pair that was decided to be one thing and is two objects still.
func (r *Reconciler) applySame(ctx context.Context, kg graph.KGID, w *work, d Decision, sum *Summary) error {
	snap, err := r.snapshot(ctx, kg)
	if err != nil {
		return err
	}
	made := func(id string) int64 {
		oid, err := kernel.ParseID[graph.ObjectKind](id)
		if err != nil {
			return 0
		}
		row, ok, _ := snap.Object(ctx, oid)
		if !ok {
			return 0
		}
		return row.SeqFrom
	}
	sid, rid := d.Row.SurvivorOf(made)
	s, rr := w.canon(sid), w.canon(rid)
	if s == rr {
		return nil // the two are one object already
	}
	si, _ := kernel.ParseID[graph.ObjectKind](s)
	ri, _ := kernel.ParseID[graph.ObjectKind](rr)
	plan, err := r.job(snap).Plan(ctx, si, ri)
	switch {
	case err != nil:
		return r.refuse(ctx, kg, d, ProblemMergeRefused, string(kernel.CodeOf(err)), sum)
	case plan.Done:
		return r.recoverMerge(ctx, kg, d, snap, [2]graph.ObjectID{si, ri}, sum)
	case plan.TooLarge:
		sum.Refused++
		return r.setApply(ctx, kg, d, ApplyTooLarge, nil)
	}
	return r.applyMerge(ctx, kg, d, si, ri, sum)
}

func (r *Reconciler) setApply(ctx context.Context, kg graph.KGID, d Decision, state string, problems []ApplyProblem) error {
	a, b, err := pairIDs(d.Row)
	if err != nil {
		return nil
	}
	return r.Ledger.SetApply(ctx, kg, ApplyKey{TypeID: d.TypeID, A: a, B: b}, state, problems)
}

// refuse says the apply of a pair is blocked and why, as a code (never a value), and goes on with the next pair.
func (r *Reconciler) refuse(ctx context.Context, kg graph.KGID, d Decision, kind, why string, sum *Summary) error {
	sum.Refused++
	return r.setApply(ctx, kg, d, ApplyBlocked, []ApplyProblem{{Kind: kind, Location: why}})
}

// applyMerge takes the lease of the KG, plans the merge again on what the KG is then, applies it and writes the record of it. A lease an ingest run holds is waited for: the
// pair is told as waiting_for_lease and the next pass tries again.
func (r *Reconciler) applyMerge(ctx context.Context, kg graph.KGID, d Decision, s, rr graph.ObjectID, sum *Summary) error {
	lease, err := r.Writer.Acquire(ctx, kg)
	if kernel.CodeOf(err) == graph.CodeLeaseHeld {
		sum.Waiting++
		return r.setApply(ctx, kg, d, ApplyWaiting, nil)
	}
	if err != nil {
		return err
	}
	defer func() { _ = r.Writer.Release(ctx, lease) }()
	snap, err := r.snapshot(ctx, kg)
	if err != nil {
		return err
	}
	plan, err := r.job(snap).Plan(ctx, s, rr)
	if err != nil || plan.Done || plan.TooLarge {
		return err // the KG moved on between the look and the lease: the next pass decides again
	}
	res, err := r.Writer.Apply(ctx, kg, lease, plan.Batch)
	if err != nil {
		return r.refuse(ctx, kg, d, ProblemMergeRefused, string(kernel.CodeOf(err)), sum)
	}
	rec := MergeRecord{Type: d.TypeID, Survivor: s.String(), Absorbed: rr.String(), State: MergeMerged, MergeSeq: res.FromSeq, Identifiers: plan.Identifiers}
	if err := r.Ledger.Merged(ctx, kg, rec); err != nil {
		return err
	}
	sum.Merged++
	r.audit("identity_merge_applied", "kg", kg.String(), "survivor", rec.Survivor, "absorbed", rec.Absorbed, "links_moved", plan.Links, "change_seq", res.ToSeq)
	r.audit("duplicate_decision_applied", "kg", kg.String(), "definition_set", d.Set, "pair", d.Row.Pair, "verdict", d.Row.Verdict, "reason_length", utf8.RuneCountInString(d.Row.Reason))
	return r.setApply(ctx, kg, d, ApplyApplied, differingProblems(plan.Differing))
}

// differingProblems are the merge_value_differs problems of a merge: the place and the grade of the value that lost, never the value.
func differingProblems(list []Differing) []ApplyProblem {
	out := make([]ApplyProblem, 0, len(list))
	for _, x := range list {
		out = append(out, ApplyProblem{Kind: ProblemMergeValueDiffers, Location: x.Property, Grade: string(x.LostGrade)})
	}
	return out
}

// recoverMerge finishes a merge whose batch was applied and whose record was not written (the server died between): the identity history says the object went into the
// survivor, so the record is written from it.
func (r *Reconciler) recoverMerge(ctx context.Context, kg graph.KGID, d Decision, snap graph.Snapshot, pair [2]graph.ObjectID, sum *Summary) error {
	s, rr := pair[0], pair[1]
	events, err := snap.IdentityEvents(ctx)
	if err != nil {
		return err
	}
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Kind != graph.EventMerge || e.Retired != rr || e.Into != s {
			continue
		}
		rec := MergeRecord{Type: d.TypeID, Survivor: s.String(), Absorbed: rr.String(), State: MergeMerged, MergeSeq: e.Seq}
		if err := r.Ledger.Merged(ctx, kg, rec); err != nil {
			return err
		}
		sum.Merged++
		return r.setApply(ctx, kg, d, ApplyApplied, nil)
	}
	return r.refuse(ctx, kg, d, ProblemMergeRefused, "object_gone", sum)
}

// applySplit gives the absorbed object of a merge back: it comes alive again (the identity history says split), the lines of the index and the identifiers the merge moved
// go back to it, and its records are marked as starting records so that the next compute makes its values and links again.
func (r *Reconciler) applySplit(ctx context.Context, kg graph.KGID, rec MergeRecord, d Decision, sum *Summary) error {
	rr, err := kernel.ParseID[graph.ObjectKind](rec.Absorbed)
	if err != nil {
		return nil
	}
	snap, err := r.snapshot(ctx, kg)
	if err != nil {
		return err
	}
	if row, ok, err := snap.Object(ctx, rr); err != nil {
		return err
	} else if ok && row.SeqTo == 0 {
		return r.finishSplit(ctx, kg, d, rec, snap, sum) // the object lives: the batch was applied and the record was not written
	}
	lease, err := r.Writer.Acquire(ctx, kg)
	if kernel.CodeOf(err) == graph.CodeLeaseHeld {
		sum.Waiting++
		return r.setApply(ctx, kg, d, ApplyWaiting, nil)
	}
	if err != nil {
		return err
	}
	defer func() { _ = r.Writer.Release(ctx, lease) }()
	batch, err := r.splitBatch(ctx, kg, rec)
	if err != nil {
		return r.refuse(ctx, kg, d, ProblemMergeRefused, string(kernel.CodeOf(err)), sum)
	}
	res, err := r.Writer.Apply(ctx, kg, lease, batch)
	if err != nil {
		return r.refuse(ctx, kg, d, ProblemMergeRefused, string(kernel.CodeOf(err)), sum)
	}
	if err := r.Ledger.Split(ctx, kg, rec.Absorbed, res.ToSeq); err != nil {
		return err
	}
	return r.splitDone(ctx, kg, d, rec, res.ToSeq, sum)
}

func (r *Reconciler) splitDone(ctx context.Context, kg graph.KGID, d Decision, rec MergeRecord, seq int64, sum *Summary) error {
	sum.Split++
	r.audit("identity_split_applied", "kg", kg.String(), "survivor", rec.Survivor, "absorbed", rec.Absorbed, "change_seq", seq)
	r.audit("duplicate_decision_applied", "kg", kg.String(), "definition_set", d.Set, "pair", d.Row.Pair, "verdict", d.Row.Verdict, "reason_length", utf8.RuneCountInString(d.Row.Reason))
	return r.setApply(ctx, kg, d, ApplyApplied, nil)
}

// finishSplit writes the record of a split whose batch was applied, from the identity history.
func (r *Reconciler) finishSplit(ctx context.Context, kg graph.KGID, d Decision, rec MergeRecord, snap graph.Snapshot, sum *Summary) error {
	events, err := snap.IdentityEvents(ctx)
	if err != nil {
		return err
	}
	var seq int64
	for _, e := range events {
		if e.Kind == graph.EventSplit && e.Retired.String() == rec.Absorbed {
			seq = e.Seq
		}
	}
	if err := r.Ledger.Split(ctx, kg, rec.Absorbed, seq); err != nil {
		return err
	}
	return r.splitDone(ctx, kg, d, rec, seq, sum)
}

// splitBatch is the batch of a split: the absorbed object comes back as it was before the merge (its values and links are made again by the next compute), the survivor
// gives up the identifiers that came from it, and the identity history says split.
func (r *Reconciler) splitBatch(ctx context.Context, kg graph.KGID, rec MergeRecord) (graph.Batch, error) {
	rr, _ := kernel.ParseID[graph.ObjectKind](rec.Absorbed)
	s, _ := kernel.ParseID[graph.ObjectKind](rec.Survivor)
	before, err := r.Reader.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadSeq, Seq: rec.MergeSeq - 1})
	if err != nil {
		return graph.Batch{}, err
	}
	row, ok, err := before.Object(ctx, rr)
	if err != nil || !ok {
		return graph.Batch{}, kernel.Errorf(graph.CodeBatchInvalid, "the absorbed object %s is not in the state before the merge", rec.Absorbed)
	}
	ot, ok := r.Reg().ObjectTypeByNo(row.TypeNo)
	if !ok {
		return graph.Batch{}, kernel.Errorf(graph.CodeBatchInvalid, "the absorbed object has an unknown type number %d", row.TypeNo)
	}
	b := graph.Batch{Kind: graph.BatchMerge, EventRef: "duplicates/split/" + rec.Absorbed,
		Objects: []graph.ObjectUpsert{{Type: ot.ID, Existing: rr, Revive: true, Name: row.Name, Attrs: row.Attrs, SourceRefs: row.SourceRefs, MinGrade: row.MinGrade}},
		Events:  []graph.IdentityEvent{{Kind: graph.EventSplit, Retired: rr, Into: s}}}
	for _, id := range rec.Identifiers {
		scheme, err := kernel.ParseID[model.IdentifierSchemeKind](id.Scheme)
		if err != nil {
			return b, err
		}
		b.Identifiers = append(b.Identifiers, graph.IdentifierWrite{Object: s, Scheme: scheme, Value: id.Value, Scope: id.Scope, Close: true},
			graph.IdentifierWrite{Object: rr, Scheme: scheme, Value: id.Value, Scope: id.Scope})
	}
	return b, nil
}

// checkContradiction reports a pair that was decided to be different and has a strong key in common now (one of the two gained it): it is not raised as a candidate, it is a
// problem a person looks at again (decision_contradicted). A pair that has none has nothing reported.
func (r *Reconciler) checkContradiction(ctx context.Context, kg graph.KGID, d Decision, a, b graph.ObjectID, sum *Summary) error {
	snap, err := r.snapshot(ctx, kg)
	if err != nil {
		return err
	}
	tid, err := kernel.ParseID[model.ObjectTypeKind](d.TypeID)
	if err != nil {
		return nil
	}
	shared, err := SharedStrongKeys(ctx, r.Reg(), snap, tid, a, b)
	if err != nil {
		return err
	}
	if len(shared) == 0 {
		return r.setApply(ctx, kg, d, "", nil)
	}
	sum.Contradicted++
	problems := make([]ApplyProblem, 0, len(shared))
	for _, k := range shared {
		problems = append(problems, ApplyProblem{Kind: ProblemDecisionContradicts, Location: k})
	}
	return r.setApply(ctx, kg, d, ApplyContradicted, problems)
}
