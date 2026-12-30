package duplicates

import (
	"context"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// How a merge, a split and the mending of an earlier release end (ADR-0265): the children that have one key under a merged parent are merged, a split of the parent splits them
// first, and the range the pass touched is computed again from the records.

// maxCollisionDepth is how many levels of children one pass merges; a deeper level is left to the next pass.
const maxCollisionDepth = 8

// collide merges the pairs of children that the merges of parents found with one key, level by level (the merge of two children may find two of theirs). One key under one
// parent is one object whatever is decided of the pair: a decision of different is refused (RefusedParentMerged). It gives the work as the KG is afterwards.
func (r *Reconciler) collide(ctx context.Context, kg graph.KGID, rows []Decision, sum *Summary) (*work, error) {
	for depth := 0; ; depth++ {
		recs, err := r.Ledger.Records(ctx, kg)
		if err != nil {
			return nil, err
		}
		w := newWork(rows, recs)
		before := sum.Collided
		if depth < maxCollisionDepth {
			for _, rec := range recs {
				if rec.State != MergeMerged {
					continue
				}
				for _, c := range rec.Collisions {
					if err := r.mergeChildren(ctx, kg, w, rec, c, sum); err != nil {
						return nil, err
					}
				}
			}
		}
		if sum.Collided == before {
			return w, nil
		}
	}
}

// mergeChildren merges one pair of children, unless it is one object already.
func (r *Reconciler) mergeChildren(ctx context.Context, kg graph.KGID, w *work, parent MergeRecord, c Collision, sum *Summary) error {
	s, a := w.canon(c.Survivor), w.canon(c.Absorbed)
	if _, gone := w.absorbed[c.Absorbed]; gone || s == a {
		return nil
	}
	si, errS := kernel.ParseID[graph.ObjectKind](s)
	ai, errA := kernel.ParseID[graph.ObjectKind](a)
	if errS != nil || errA != nil {
		return nil
	}
	snap, err := r.snapshot(ctx, kg)
	if err != nil {
		return err
	}
	d := Decision{TypeID: c.Type, Row: ExceptionRow{Pair: []string{s, a}, Verdict: VerdictSame}}
	plan, err := r.job(snap).Plan(ctx, si, ai)
	switch {
	case err != nil || plan.TooLarge:
		return nil // the two stay two: the next pass looks again
	case plan.Done:
		return r.recoverMerge(ctx, kg, d, snap, pendingMerge{survivor: si, absorbed: ai, cause: parent.Absorbed}, sum)
	}
	merged := sum.Merged
	if err := r.applyMerge(ctx, kg, d, pendingMerge{survivor: si, absorbed: ai, under: w.under(MergeRecord{Absorbed: a}, []string{s}), cause: parent.Absorbed}, sum); err != nil {
		return err
	}
	sum.Collided += sum.Merged - merged
	return nil
}

// splitCaused splits the merges of children that the merge of rec made, the ones their own merges made first, before rec itself is split: the parents are two again, so are
// their children. A refusal is the refusal of the split of the parents.
func (r *Reconciler) splitCaused(ctx context.Context, lease graph.Lease, w *work, rec MergeRecord, d Decision, sum *Summary) (bool, error) {
	var caused []string
	for absorbed, m := range w.absorbed {
		if m.Cause == rec.Absorbed {
			caused = append(caused, absorbed)
		}
	}
	sort.Strings(caused)
	for _, id := range caused {
		child, ok := w.absorbed[id]
		if !ok {
			continue
		}
		if done, err := r.splitCaused(ctx, lease, w, child, d, sum); err != nil || !done {
			return done, err
		}
		_, done, err := r.splitOne(ctx, lease, w, child, d, sum)
		if err != nil || !done {
			return done, err
		}
		delete(w.absorbed, id)
		r.audit("identity_split_applied", "kg", lease.KG.String(), "survivor", child.Survivor, "absorbed", child.Absorbed, "cause_parent", rec.Absorbed)
	}
	return true, nil
}

// recompute computes again the range of every merge and split that has not had it, with one run, which marks their records itself (Scope).
func (r *Reconciler) recompute(ctx context.Context, kg graph.KGID, rows []Decision, sum *Summary) error {
	if r.Recompute == nil {
		return nil
	}
	pending, err := r.pendingRanges(ctx, kg)
	if err != nil || len(pending) == 0 {
		return err
	}
	set := 0
	for _, d := range rows {
		set = max(set, d.Set)
	}
	if r.Repeats.count(kg, set, pending) {
		return r.giveUp(ctx, kg, rows, pending, sum)
	}
	done, err := r.Recompute(ctx, kg)
	if err != nil || !done {
		r.Repeats.uncount(kg, set, pending) // a range that waits for its turn was not computed
		sum.Waiting++
		return err
	}
	settled, err := r.settle(ctx, kg, pending)
	if err != nil || !settled {
		sum.Waiting++
		return err
	}
	sum.Recomputed += len(pending)
	return nil
}

// pendingRanges are the merges and splits whose ranges are not computed again yet.
func (r *Reconciler) pendingRanges(ctx context.Context, kg graph.KGID) ([]MergeRecord, error) {
	recs, err := r.Ledger.Records(ctx, kg)
	if err != nil {
		return nil, err
	}
	var pending []MergeRecord
	for _, rec := range recs {
		if !rec.Recomputed {
			pending = append(pending, rec)
		}
	}
	return pending, nil
}

// settle does what is left of merges and splits once a run that marked their records applied them: it retires what no record is under and writes that the ranges were
// computed. settled is false when that cannot be done now.
func (r *Reconciler) settle(ctx context.Context, kg graph.KGID, pending []MergeRecord) (settled bool, err error) {
	if retired, err := r.retireUnfed(ctx, kg, pending); err != nil || !retired {
		return false, err
	}
	return true, r.Ledger.Recomputed(ctx, kg, pending)
}

// Scope is what every run of the KG does for the ranges that are not computed again yet, the run of a collection as the run of a decision: the run calls it when it begins
// to compute, holding the gate of the KG, so that no other run writes over the marks; the run computes the marked records, and what Scope gives is called when it has
// applied them (nil: nothing waits). A range does not wait for a turn: the next run that computes takes it, however the runs follow one another (ADR-0265). set is the
// number of the definition set the run works by (0 when it is not told): a run that began before the latest decision does not compute its range.
func (r *Reconciler) Scope(ctx context.Context, kg graph.KGID, set int64) (func(context.Context) error, error) {
	pending, err := r.pendingRanges(ctx, kg)
	if err != nil || len(pending) == 0 {
		return nil, err
	}
	rows, err := r.Decisions.Rows(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range rows {
		if set > 0 && int64(d.Set) > set {
			return nil, nil
		}
	}
	if err := r.Ledger.MarkScope(ctx, kg, pending); err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		_, err := r.settle(ctx, kg, pending)
		return err
	}, nil
}
