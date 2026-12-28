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

// recompute computes again the range of every merge and split that has not had it, with one run.
func (r *Reconciler) recompute(ctx context.Context, kg graph.KGID, sum *Summary) error {
	if r.Recompute == nil {
		return nil
	}
	recs, err := r.Ledger.Records(ctx, kg)
	if err != nil {
		return err
	}
	var pending []MergeRecord
	for _, rec := range recs {
		if !rec.Recomputed {
			pending = append(pending, rec)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	marked, err := r.mark(ctx, kg, pending)
	if err != nil {
		return err
	}
	if !marked {
		sum.Waiting++
		return nil
	}
	done, err := r.Recompute(ctx, kg)
	if err != nil || !done {
		sum.Waiting++
		return err
	}
	sum.Recomputed += len(pending)
	return r.Ledger.Recomputed(ctx, kg, pending)
}

// mark marks the records of the ranges of the pending merges; marked is false when it cannot be done now: the marks are written with the lease of the writer, since a run
// that is applying would write over them, and only while no run is computing (Ledger.Computing).
func (r *Reconciler) mark(ctx context.Context, kg graph.KGID, pending []MergeRecord) (marked bool, err error) {
	lease, err := r.Writer.Acquire(ctx, kg)
	if kernel.CodeOf(err) == graph.CodeLeaseHeld {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	busy, err := r.Ledger.Computing(ctx, kg)
	if err == nil && !busy {
		err = r.Ledger.MarkScope(ctx, kg, pending)
	}
	if rerr := r.Writer.Release(ctx, lease); err == nil {
		err = rerr
	}
	return err == nil && !busy, err
}
