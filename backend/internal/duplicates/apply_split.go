package duplicates

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// applySplit gives the absorbed object of a merge back: it comes alive again (the identity history says split), the lines of the index and the identifiers the merge moved
// go back to it, and its records are marked as starting records so that the next compute makes its values and links again.
func (r *Reconciler) applySplit(ctx context.Context, kg graph.KGID, w *work, rec MergeRecord, d Decision, sum *Summary) error {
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
	return r.splitUnderLease(ctx, lease, w, rec, d, sum)
}

// splitUnderLease splits the merges of children that the merge made, then the merge itself, with the lease of the writer of the KG.
func (r *Reconciler) splitUnderLease(ctx context.Context, lease graph.Lease, w *work, rec MergeRecord, d Decision, sum *Summary) error {
	if done, err := r.splitCaused(ctx, lease, w, rec, d, sum); err != nil || !done {
		return err
	}
	seq, done, err := r.splitOne(ctx, lease, w, rec, d, sum)
	if err != nil || !done {
		return err
	}
	return r.splitDone(ctx, lease.KG, d, rec, seq, sum)
}

// splitOne plans the split of one merge and writes it; done is false when it is refused, which is told of the pair of the decision.
func (r *Reconciler) splitOne(ctx context.Context, lease graph.Lease, w *work, rec MergeRecord, d Decision, sum *Summary) (seq int64, done bool, err error) {
	kg := lease.KG
	rr, err := kernel.ParseID[graph.ObjectKind](rec.Absorbed)
	if err != nil {
		return 0, false, nil
	}
	planned, refusal, err := r.planSplit(ctx, kg, w, rec, d)
	if err != nil {
		return 0, false, err
	}
	if refusal != nil {
		sum.Refused++
		return 0, false, r.setApply(ctx, kg, d, ApplyBlocked, []ApplyProblem{*refusal})
	}
	res, err := r.Writer.Apply(ctx, kg, lease, planned.Batch)
	if err != nil {
		return 0, false, r.refuse(ctx, kg, d, ProblemMergeRefused, string(kernel.CodeOf(err)), sum)
	}
	if err := r.Ledger.MoveLinkRefs(ctx, kg, planned.Moves); err != nil {
		return 0, false, err
	}
	if err := r.Ledger.Split(ctx, kg, rec.Absorbed, res.ToSeq); err != nil {
		return 0, false, err
	}
	if planned.Ghost {
		if err := r.retireGhost(ctx, kg, lease, rr); err != nil {
			return 0, false, err
		}
	}
	return res.ToSeq, true, nil
}

// planSplit makes the batch of a split, after the key lines that were made while the objects were merged are attributed, with the lines the row of the decision gives to a side.
// The refusal is the problem the split is refused with: key_origin_unclear names each line that is neither told nor given.
func (r *Reconciler) planSplit(ctx context.Context, kg graph.KGID, w *work, rec MergeRecord, d Decision) (planned SplitPlan, refusal *ApplyProblem, err error) {
	job, err := r.splitJob(ctx, kg, rec)
	if err != nil {
		return planned, nil, err
	}
	chain := w.chainOf(rec)
	job.Under = w.under(rec, chain)
	if rec.Born {
		if planned, err = r.bornBatch(ctx, job, rec, chain); err != nil {
			return planned, &ApplyProblem{Kind: ProblemMergeRefused, Location: string(kernel.CodeOf(err))}, nil
		}
		return planned, nil, nil
	}
	var unclear *OriginUnclearError
	if err := r.attribute(ctx, kg, job, rec, chain, AssignmentsOf(d.Row, rec)); errors.As(err, &unclear) {
		return planned, &ApplyProblem{Kind: ProblemMergeRefused, Location: "key_origin_unclear", Lines: unclear.Lines}, nil
	} else if err != nil {
		return planned, nil, err
	}
	if planned, err = r.splitBatch(job, rec, chain); err != nil {
		return planned, &ApplyProblem{Kind: ProblemMergeRefused, Location: string(kernel.CodeOf(err))}, nil
	}
	return planned, nil, nil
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

// splitJob reads the two states a split is planned from: the KG before the merge and now.
func (r *Reconciler) splitJob(ctx context.Context, kg graph.KGID, rec MergeRecord) (SplitJob, error) {
	before, err := r.Reader.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadSeq, Seq: rec.MergeSeq - 1})
	if err != nil {
		return SplitJob{}, err
	}
	now, err := r.snapshot(ctx, kg)
	if err != nil {
		return SplitJob{}, err
	}
	earlier, err := r.earlierStates(ctx, kg, rec, now)
	if err != nil {
		return SplitJob{}, err
	}
	return SplitJob{Reg: r.Reg(), Before: before, Now: now, KG: kg, Values: r.Values, Earlier: earlier}, nil
}

// maxEarlierMerges is how many of the earlier merges of a pair are looked at for the names of the keys of old lines.
const maxEarlierMerges = 4

// earlierStates are the states before the latest earlier merges of the absorbed object (not the one of rec): the lines it had then are in the index still, and the values that made
// them may be gone from the objects now (the names of the key lines come from them).
func (r *Reconciler) earlierStates(ctx context.Context, kg graph.KGID, rec MergeRecord, now graph.Snapshot) ([]graph.Snapshot, error) {
	events, err := now.IdentityEvents(ctx)
	if err != nil {
		return nil, err
	}
	var out []graph.Snapshot
	for i := len(events) - 1; i >= 0 && len(out) < maxEarlierMerges; i-- {
		e := events[i]
		if e.Kind != graph.EventMerge || e.Retired.String() != rec.Absorbed || e.Seq >= rec.MergeSeq {
			continue
		}
		snap, err := r.Reader.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadSeq, Seq: e.Seq - 1})
		if err != nil {
			return nil, err
		}
		out = append(out, snap)
	}
	return out, nil
}

// splitBatch is the batch of a split: the absorbed object comes back as it was before the merge, and what the merge moved out of it (values, references of records, links and
// identifiers) is taken off the survivor (SplitJob). chain are the survivor and the objects it went into after that.
func (r *Reconciler) splitBatch(job SplitJob, rec MergeRecord, chain []string) (SplitPlan, error) {
	ids, err := objectIDs(chain)
	if err != nil {
		return SplitPlan{}, err
	}
	return job.PlanSplit(context.Background(), rec, ids)
}

// retireGhost retires an object a split gave back that has no record under it and that a run retires for that (SplitPlan.Ghost), with the links it has: the object a merged
// record left when its key changed is not one a person decided to keep, and an object that was not merged would have been retired by the run that read the change.
func (r *Reconciler) retireGhost(ctx context.Context, kg graph.KGID, lease graph.Lease, id graph.ObjectID) error {
	snap, err := r.snapshot(ctx, kg)
	if err != nil {
		return err
	}
	b := graph.Batch{Kind: graph.BatchMerge, EventRef: "duplicates/split/retire/" + id.String(), RetireObjects: []graph.ObjectID{id}}
	seen := map[graph.LinkID]bool{}
	for _, dir := range []graph.Direction{graph.Out, graph.In} {
		rows, err := snap.LinksOf(ctx, id, dir)
		if err != nil {
			return err
		}
		for _, l := range rows {
			if !seen[l.ID] {
				seen[l.ID] = true
				b.RetireLinks = append(b.RetireLinks, l.ID)
			}
		}
	}
	// a closed object has no identifier (ADR-0265)
	if lister, ok := snap.(graph.IdentifierLister); ok {
		recs, err := lister.IdentifiersOf(ctx, id)
		if err != nil {
			return err
		}
		for _, rec := range recs {
			scheme, err := kernel.ParseID[model.IdentifierSchemeKind](rec.Scheme)
			if err != nil {
				return err
			}
			b.Identifiers = append(b.Identifiers, graph.IdentifierWrite{Object: id, Scheme: scheme, Value: rec.Value, Scope: rec.Scope, Close: true})
		}
	}
	_, err = r.Writer.Apply(ctx, kg, lease, b)
	return err
}
