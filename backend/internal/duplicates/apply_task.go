package duplicates

import (
	"context"
	"sort"
	"strings"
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
	rec, merged, err := r.mergeOfDecision(ctx, kg, w, d)
	if err != nil {
		return err
	}
	if !merged {
		// a join an earlier release made without a record, whose decision was changed to different since (born.go)
		var held bool
		if rec, merged, held, err = r.recordJoin(ctx, kg, w, d, [2]string{a.String(), b.String()}, sum); err != nil || held {
			return err
		}
	}
	if merged {
		if _, parent := w.absorbed[rec.Cause]; parent {
			// one key under a merged parent is one object by the definition of the key: the two are taken apart when their parents are
			return r.refuse(ctx, kg, d, ProblemMergeRefused, RefusedParentMerged, sum)
		}
		return r.applySplit(ctx, kg, w, rec, d, sum)
	}
	if w.gone(a) || w.gone(b) {
		return r.setApply(ctx, kg, d, "", nil) // an object that was merged into another has no keys of its own to contradict a decision
	}
	return r.checkContradiction(ctx, kg, w, d, [2]graph.ObjectID{a, b}, sum)
}

// recordJoin writes the record of a join of the two that an earlier release made without one, when there is such a join. made says it was written; held says the join is
// there and its record cannot be written now, so the row is left for another pass.
func (r *Reconciler) recordJoin(ctx context.Context, kg graph.KGID, w *work, d Decision, ids [2]string, sum *Summary) (rec MergeRecord, made, held bool, err error) {
	old, found, err := r.joinedWithoutRecord(ctx, kg, w, d, ids)
	if err != nil || !found {
		return old, false, false, err
	}
	rec, made, err = r.recordBorn(ctx, kg, w, old, sum)
	if made {
		w.asked[rec.Absorbed] = true
	}
	return rec, made, !made, err
}

// mergeOfDecision is the merge that put the two objects of a decision together, by their ids or by their keys, and marks it as one a decision is about.
func (r *Reconciler) mergeOfDecision(ctx context.Context, kg graph.KGID, w *work, d Decision) (MergeRecord, bool, error) {
	rec, merged := w.mergeOf(d.Row)
	if !merged {
		var err error
		if rec, merged, err = r.mergeByKeys(ctx, kg, w, d); err != nil || !merged {
			return rec, false, err
		}
	}
	w.asked[rec.Absorbed] = true
	return rec, true, nil
}

// gone says the object was merged into another and is not live.
func (w *work) gone(id graph.ObjectID) bool {
	_, merged := w.absorbed[id.String()]
	return merged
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
	s, rr, overruled, err := r.sides(ctx, kg, w, snap, d, [2]string{sid, rid})
	if err != nil {
		return err
	}
	if overruled {
		return r.setApply(ctx, kg, d, "", nil)
	}
	if s == rr {
		return r.alreadyOne(ctx, kg, w, d, s, sum)
	}
	si, _ := kernel.ParseID[graph.ObjectKind](s)
	ri, _ := kernel.ParseID[graph.ObjectKind](rr)
	for _, id := range []string{s, rr} {
		if live, err := liveObject(ctx, snap, id); err != nil {
			return err
		} else if !live {
			return r.recoverMerge(ctx, kg, d, snap, pendingMerge{survivor: si, absorbed: ri}, sum)
		}
	}
	plan, err := r.job(snap).Plan(ctx, si, ri)
	switch {
	case err != nil:
		return r.refuse(ctx, kg, d, ProblemMergeRefused, string(kernel.CodeOf(err)), sum)
	case plan.TooLarge:
		sum.Refused++
		return r.setApply(ctx, kg, d, ApplyTooLarge, nil)
	}
	return r.applyMerge(ctx, kg, d, pendingMerge{survivor: si, absorbed: ri, under: w.under(MergeRecord{Absorbed: rr}, []string{s})}, sum)
}

// alreadyOne is a decision of same whose objects are one object. A merge put them together and its state is kept (a born one, which the run that made it left nothing to do
// for, is applied). Else an earlier release joined them without a record, which is written now (born.go), or one record says the keys of both, and the decision is applied with
// nothing to do.
func (r *Reconciler) alreadyOne(ctx context.Context, kg graph.KGID, w *work, d Decision, one string, sum *Summary) error {
	a, b, err := pairIDs(d.Row)
	if err != nil {
		return nil
	}
	if rec, merged, err := r.mergeOfDecision(ctx, kg, w, d); err != nil || merged {
		if err == nil && rec.Born && rec.Recomputed {
			return r.Ledger.SetApply(ctx, kg, ApplyKey{TypeID: d.TypeID, A: a, B: b}, ApplyApplied, nil)
		}
		return err
	}
	if _, _, held, err := r.recordJoin(ctx, kg, w, d, [2]string{a.String(), b.String()}, sum); err != nil || held {
		return err
	}
	for _, rec := range w.absorbed {
		if rec.Survivor == one && !rec.Recomputed {
			return nil // the range of a merge into it is not computed again yet
		}
	}
	return r.Ledger.SetApply(ctx, kg, ApplyKey{TypeID: d.TypeID, A: a, B: b}, ApplyApplied, nil)
}

func (r *Reconciler) setApply(ctx context.Context, kg graph.KGID, d Decision, state string, problems []ApplyProblem) error {
	a, b, err := pairIDs(d.Row)
	if err != nil {
		return nil
	}
	if state == ApplyApplied && r.Recompute != nil {
		state = ApplyRunning
	}
	return r.Ledger.SetApply(ctx, kg, ApplyKey{TypeID: d.TypeID, A: a, B: b}, state, problems)
}

// refuse says the apply of a pair is blocked and why, as a code (never a value), and goes on with the next pair.
func (r *Reconciler) refuse(ctx context.Context, kg graph.KGID, d Decision, kind, why string, sum *Summary) error {
	sum.Refused++
	return r.setApply(ctx, kg, d, ApplyBlocked, []ApplyProblem{{Kind: kind, Location: why}})
}

// pendingMerge is a merge that is about to be applied: the two objects and the objects whose records make the values of the merged one.
type pendingMerge struct {
	survivor, absorbed graph.ObjectID
	under              []string
	// cause is the absorbed parent whose merge made this merge of two children; empty for a decision's.
	cause string
}

// applyMerge takes the lease of the KG, plans the merge again on what the KG is then, applies it and writes the record of it. A lease an ingest run holds is waited for: the
// pair is told as waiting_for_lease and the next pass tries again.
func (r *Reconciler) applyMerge(ctx context.Context, kg graph.KGID, d Decision, m pendingMerge, sum *Summary) error {
	s, rr := m.survivor, m.absorbed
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
	job := r.job(snap)
	job.Values, job.KG, job.Under = r.Values, kg, m.under
	plan, err := job.Plan(ctx, s, rr)
	if err != nil || plan.Done || plan.TooLarge {
		return err // the KG moved on between the look and the lease: the next pass decides again
	}
	res, err := r.Writer.Apply(ctx, kg, lease, plan.Batch)
	if err != nil {
		return r.refuse(ctx, kg, d, ProblemMergeRefused, string(kernel.CodeOf(err)), sum)
	}
	rec := MergeRecord{Type: d.TypeID, Survivor: s.String(), Absorbed: rr.String(), State: MergeMerged, MergeSeq: res.FromSeq, Identifiers: plan.Identifiers, Cause: m.cause}
	if err := r.Ledger.Merged(ctx, kg, rec); err != nil {
		return err
	}
	sum.Merged++
	if err := r.recontext(ctx, kg, rec, sum); err != nil {
		return err
	}
	r.audit("identity_merge_applied", "kg", kg.String(), "survivor", rec.Survivor, "absorbed", rec.Absorbed, "links_moved", plan.Links, "change_seq", res.ToSeq, "cause_parent", rec.Cause)
	if rec.Cause != "" {
		return nil // no decision is about the two children
	}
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
func (r *Reconciler) recoverMerge(ctx context.Context, kg graph.KGID, d Decision, snap graph.Snapshot, m pendingMerge, sum *Summary) error {
	s, rr := m.survivor, m.absorbed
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

// attribute gives the key lines of the chain to the two sides of the split and puts the ones of the absorbed side in the record of the merge. assigned are the lines a person gave to
// a side: they are the last word for any line of the chain. It gives an OriginUnclearError, and changes nothing, when a line is neither told nor given.
func (r *Reconciler) attribute(ctx context.Context, kg graph.KGID, job SplitJob, rec MergeRecord, chain []string, assigned map[string]bool) error {
	if r.KeyHash == nil {
		return nil
	}
	got, err := r.attribution(ctx, kg, job, rec, chain, assigned)
	if err != nil {
		return err
	}
	if len(got.Unclear) > 0 {
		return &OriginUnclearError{Lines: r.keyLines(rec, got, true)}
	}
	return r.Ledger.SetKeys(ctx, kg, rec, got.Mine)
}

// attribution sorts the lines of the chain into the absorbed side's and the unclear ones. It sorts nothing when the identification's keys cannot be signed here.
func (r *Reconciler) attribution(ctx context.Context, kg graph.KGID, job SplitJob, rec MergeRecord, chain []string, assigned map[string]bool) (Attribution, error) {
	if r.KeyHash == nil {
		return Attribution{}, nil
	}
	ids, err := objectIDs(chain)
	if err != nil {
		return Attribution{}, err
	}
	origin, err := job.Origin(ctx, rec, ids, r.KeyHash)
	if err != nil {
		return Attribution{}, err
	}
	lines, err := r.Ledger.HeldLines(ctx, kg, rec, chain)
	if err != nil {
		return Attribution{}, err
	}
	return AttributeHeld(lines, origin, assigned), nil
}

// MergeKeyLines are the key lines of the merge in which the object retired went into the object into, for a person to read and to give in the decision of different: every line the
// objects of the merge hold, with the object the split gives it to when nobody assigns it (none for a line nothing tells). It is empty for a merge that is not there or was split.
func (r *Reconciler) MergeKeyLines(ctx context.Context, kg graph.KGID, retired, into string) ([]KeyLine, error) {
	recs, err := r.Ledger.Records(ctx, kg)
	if err != nil {
		return nil, err
	}
	w := newWork(nil, recs)
	rec, ok := w.absorbed[retired]
	if !ok || rec.Survivor != into || rec.Born {
		return nil, nil // a born merge moved no key line: its split computes both objects again
	}
	job, err := r.splitJob(ctx, kg, rec)
	if err != nil {
		return nil, err
	}
	got, err := r.attribution(ctx, kg, job, rec, w.chainOf(rec), nil)
	if err != nil {
		return nil, err
	}
	return r.keyLines(rec, got, false), nil
}

// keyLines tell lines to people: the reference, the name of the key (as far as the values of the object say it), the two objects it may belong to, the source that made it and
// the object that gets it. only are the lines nothing tells (the ones a split is refused for); otherwise it is every line of the chain.
func (r *Reconciler) keyLines(rec MergeRecord, got Attribution, only bool) []KeyLine {
	reg := r.Reg()
	out := make([]KeyLine, 0, len(got.All))
	for _, l := range got.All {
		if only && l.Clear {
			continue
		}
		name := got.Names[l.SigHash]
		if name == "" {
			name = l.Shape
		}
		k := KeyLine{Line: l.Ref(), Key: keyNameOf(reg, name), Sides: []string{rec.Absorbed, rec.Survivor}, Sources: []string{}}
		if k.Key == "" {
			k.KeyReason = KeyValueGone
		}
		if l.Source != "" {
			k.Sources = append(k.Sources, l.Source)
		}
		if l.Clear {
			owner := rec.Survivor
			if l.Mine {
				owner = rec.Absorbed
			}
			k.Owner = &owner
		}
		out = append(out, k)
	}
	return out
}

// keyNameOf is the name a person knows a key by: the identifier scheme (is.<id>) or the properties joined by + (pr.<id>) the key is made of, by their names in the model;
// empty when nothing says the key.
func keyNameOf(reg *model.Registry, key string) string {
	if key == "" {
		return ""
	}
	parts := strings.Split(key, "+")
	for i, p := range parts {
		switch {
		case strings.HasPrefix(p, "is."):
			if id, err := kernel.ParseID[model.IdentifierSchemeKind](p); err == nil {
				if sc, ok := reg.IdentifierScheme(id); ok {
					p = sc.Name
				}
			}
		case strings.HasPrefix(p, "pr."):
			if id, err := kernel.ParseID[model.PropertyKind](p); err == nil {
				if pr, ok := reg.Property(id); ok {
					p = pr.Property.Name
				}
			}
		}
		parts[i] = p
	}
	return strings.Join(parts, "+")
}

func objectIDs(chain []string) ([]graph.ObjectID, error) {
	ids := make([]graph.ObjectID, 0, len(chain))
	for _, c := range chain {
		id, err := kernel.ParseID[graph.ObjectKind](c)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// chainOf is the survivor of a merge and the objects it went into after that, in the order of the merges.
func (w *work) chainOf(rec MergeRecord) []string {
	out := []string{rec.Survivor}
	for i := 0; i < 64; i++ {
		next, ok := w.absorbed[out[len(out)-1]]
		if !ok {
			break
		}
		out = append(out, next.Survivor)
	}
	return out
}

// under are the objects whose records make what the objects of a split hold: the absorbed object, the survivor and the objects it went into, and every object merged into any
// of them.
func (w *work) under(rec MergeRecord, chain []string) []string {
	in := map[string]bool{rec.Absorbed: true}
	out := []string{rec.Absorbed}
	for _, id := range chain {
		if !in[id] {
			in[id] = true
			out = append(out, id)
		}
	}
	for grew := true; grew; {
		grew = false
		for absorbed, m := range w.absorbed {
			if !in[absorbed] && in[m.Survivor] {
				in[absorbed] = true
				out = append(out, absorbed)
				grew = true
			}
		}
	}
	sort.Strings(out[1:])
	return out
}

// checkContradiction reports a pair that was decided to be different and has a strong key in common now (one of the two gained it): it is not raised as a candidate, it is a
// problem a person looks at again (decision_contradicted). A pair that has none is as the decision says: it is told as applied, so that the state does not go away after a split.
func (r *Reconciler) checkContradiction(ctx context.Context, kg graph.KGID, w *work, d Decision, pair [2]graph.ObjectID, sum *Summary) error {
	a, b := pair[0], pair[1]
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
		return r.heldApart(ctx, kg, w, d, snap, pair)
	}
	sum.Contradicted++
	problems := make([]ApplyProblem, 0, len(shared))
	for _, k := range shared {
		problems = append(problems, ApplyProblem{Kind: ProblemDecisionContradicts, Location: k})
	}
	return r.setApply(ctx, kg, d, ApplyContradicted, problems)
}

// heldApart says how far a decision of different is whose two objects have nothing in common: applied when the KG has both, nothing when it does not. While the range of a
// split of one of them is not computed again, the state stays as the split left it (applying).
func (r *Reconciler) heldApart(ctx context.Context, kg graph.KGID, w *work, d Decision, snap graph.Snapshot, pair [2]graph.ObjectID) error {
	for _, id := range []string{pair[0].String(), pair[1].String()} {
		if live, err := liveObject(ctx, snap, id); err != nil {
			return err
		} else if !live {
			return r.setApply(ctx, kg, d, "", nil)
		}
		for _, rec := range w.records {
			if !rec.Recomputed && (rec.Survivor == id || rec.Absorbed == id) {
				return nil
			}
		}
	}
	x, y, err := pairIDs(d.Row)
	if err != nil {
		return nil
	}
	return r.Ledger.SetApply(ctx, kg, ApplyKey{TypeID: d.TypeID, A: x, B: y}, ApplyApplied, nil)
}
