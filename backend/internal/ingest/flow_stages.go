package ingest

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The stages of a run as the runner does them (ADR-0129). Each does the work of its stage from where the record says it stands, and moves
// the run to the next stage; the runner reads the record again before the next.

// receive receives the source, unless the receiving is done already (a run that waited at the gate when its server went down), and moves
// the run to computing, waiting while the gate of the KG is taken. The receiving is not begun again for the gate.
func (r *flowRun) receive(st RunState) error {
	if !st.Done.Receive {
		rep, err := r.f.Store.Receive(r.work, r.lease, Intake{Reader: r.f.Reader, Plan: r.plan, Options: r.f.Pages, Clock: r.f.Clock, Pin: r.plan.SourceRevision(), Verify: r.verifyPin, Spool: r.f.Spool, Progress: r.noteRows})
		var over *StageLimitError
		if errors.As(err, &over) {
			// the run would hold more than its source allows in the staging tables: it stops before the page that goes over, with the tables emptied
			return r.endEmptied(RunEnd{Stage: RunCanceled, Code: string(CodeGuardStop), Verdict: VerdictText([]GuardReason{over.Reason()})})
		}
		var broken *ExpectationError
		if errors.As(err, &broken) {
			// a failing expectation of a dataset was violated: the run stops before it computes, with the tables emptied
			return r.endEmptied(RunEnd{Stage: RunCanceled, Code: string(CodeGuardStop), Verdict: VerdictText([]GuardReason{broken.Reason()})})
		}
		gate := kernel.CodeOf(err) == CodeKGGateTaken
		if err == nil || gate {
			for _, t := range []struct {
				step string
				d    time.Duration
			}{{StepRead, rep.Read}, {StepPrepare, rep.Prepare}, {StepStage, rep.Stage}} {
				if kerr := r.keepTime(t.step, t.d); kerr != nil {
					return kerr
				}
			}
		}
		if !gate {
			return err // Receive moved the run on to computing, unless it failed
		}
	}
	return r.waitFor(LeftGate, func() error { return r.f.Store.AdvanceRun(r.work, r.lease, RunReceiving, RunComputing) }, CodeKGGateTaken)
}

// computeFrom is the step of the computing a run goes on from: the branch table of ADR-0129. A run whose tables of the computation are not
// its own begins with the comparison (at the time of the run). Otherwise the job of the record says which step was at work: a step that is
// at work goes on, and one that is done only reports. The comparison is not called once its job is past, for it would begin again.
func computeFrom(st RunState) (int, error) {
	if !st.OwnsCalc {
		return 0, nil
	}
	switch st.CalcJob {
	case 0, RunJobRawDiff:
		return 0, nil
	case RunJobIdentify:
		return 1, nil
	case RunJobExpand:
		return 2, nil
	case RunJobRecompute:
		return 3, nil // the objects (which only report once done) and then the links
	case RunJobIsolate:
		return 5, nil
	case RunJobDiff:
		return 6, nil
	}
	return 0, kernel.Errorf(kernel.CodeInternal, "the run is at the job %d of the computing, which is not one", st.CalcJob)
}

// compute does the computing from where the run is, counts its problems, lets the guard judge it and moves it on to applying.
func (r *flowRun) compute(st RunState) error {
	from, err := r.beginCompute(st)
	if err != nil {
		return err
	}
	z := r.f.Sizes
	b := r.f.Plans
	rec := b.recomputeStart(r.at, z)
	ident := b.identifyStart(z, st.Marks.Full())
	if !st.Marks.Full() {
		// the references that wait for a source that is not collected, and that this run cannot resolve, are not read again (ADR-0218)
		ident.Dormant = b.DormantRefs(r.src)
	}
	if st.Marks.Recheck() {
		// the definitions changed: the problems they give the records of the run's source are made again (ADR-0146)
		rec.Recheck, ident.Recheck = r.src, true
	}
	m := b.makers(b.hasher(r.f.Keys, r.kg), rec)
	s, ctx, l := r.f.Store, r.work, r.lease
	full := st.Marks.Full()
	steps := []struct {
		name string
		work func() error
	}{
		{StepRawDiff, func() error { _, err := RunRawDiff(ctx, s, l, b.rawDiffStart(r.src, r.at, z)); return err }},
		{StepIdentify, func() error { _, err := RunIdentify(ctx, s, l, ident, m.keys); return err }},
		{StepExpand, func() error { _, err := RunExpand(ctx, s, l, b.expandStart(z, full)); return err }},
		{StepRecompute, func() error { _, err := RunRecompute(ctx, s, l, rec, m.objects); return err }},
		{StepLinks, func() error { _, err := RunRecomputeLinks(ctx, s, l, b.linksStart(z), m.links); return err }},
		{StepIsolate, func() error { _, err := RunIsolate(ctx, s, l, b.isolateStart(z), m.iso); return err }},
		{StepDiff, func() error { _, err := RunDiff(ctx, s, l, b.diffStart(z)); return err }},
	}
	for _, step := range steps[from:] {
		if err := r.timed(step.name, step.work); err != nil {
			return err
		}
	}
	if err := r.setAsideWaiting(); err != nil {
		return err
	}
	if _, err := s.TallyProblems(ctx, l); err != nil {
		return err
	}
	if st.ApplyMode == ApplyAfterConfirmation || st.Review.Round > 0 {
		return r.review(st)
	}
	if stop, err := r.judge(st); err != nil || stop {
		return err
	}
	return s.AdvanceRun(ctx, l, RunComputing, RunApplying)
}

// beginCompute gives the step the computing goes on from and, when it begins, marks the records of the ranges of the decisions that are not computed again yet
// (Flow.Scope). A run that goes on from a later step marks nothing: what it marked before stays marked, and the ranges wait for another run.
func (r *flowRun) beginCompute(st RunState) (int, error) {
	from, err := computeFrom(st)
	if err == nil && from == 0 && r.f.Scope != nil {
		r.decided, err = r.f.Scope(r.work, r.kg, r.f.Set)
	}
	return from, err
}

// setAsideWaiting takes the problems of what waits for a source that is not collected out of the problems of the run (REQ-478, ADR-0205); a
// store that cannot do it keeps them.
func (r *flowRun) setAsideWaiting() error {
	k, ok := r.f.Store.(WaitingKeeper)
	if !ok {
		return nil
	}
	if refs := r.f.Plans.WaitingRefs(); len(refs) > 0 {
		if _, err := k.SetAsideWaiting(r.work, r.lease, refs, r.f.Plans.WaitedRefs()); err != nil {
			return err
		}
	}
	return nil
}

// judge lets the guard judge the run before its apply: a RunGuard by the marks the run began with, the datasets of its source and the objects
// its difference closes, any other by the report. A run it stops ends as canceled with its code and the reasons it gave (stop is true then).
func (r *flowRun) judge(st RunState) (bool, error) {
	if r.f.Guard == nil {
		return false, nil
	}
	v, err := r.verdict(st.Marks)
	if err != nil {
		return false, err
	}
	if !v.Stop {
		return false, r.keepGuard(v.Reasons)
	}
	if r.f.ReviewOnStop {
		// a run nobody watches (a schedule starts it) waits for a person to confirm what the safeguards stopped, and ends as nothing
		if err := r.keepGuard(v.Reasons); err != nil {
			return true, err
		}
		return true, r.hold(st)
	}
	return true, r.endEmptied(RunEnd{Stage: RunCanceled, Code: v.Code, Verdict: VerdictText(v.Reasons)})
}

// verdict is what the guard says of the run before its apply.
func (r *flowRun) verdict(marks SourceMarks) (GuardVerdict, error) {
	totals, err := r.f.Store.RunTotals(r.work, r.lease.No)
	if err != nil {
		return GuardVerdict{}, err
	}
	report := r.f.Plans.Report(totals)
	if g, ok := r.f.Guard.(RunGuard); ok {
		in := GuardInput{KG: r.kg, Received: report.Datasets, Closed: r.f.Plans.closedOf(totals.Diff), Marks: marks}
		for _, d := range r.plan.Source.Datasets {
			if d.Helper() {
				continue // a dataset read only for the values of its children has no rows and no line in the report: it is not one that was left out (ADR-0237)
			}
			in.Datasets = append(in.Datasets, d.ID)
		}
		return g.JudgeRun(r.work, in)
	}
	return r.f.Guard.Judge(r.work, report)
}

// keepGuard keeps the reasons of a run the guard let go on, when there are any and the store keeps them (GuardKeeper).
func (r *flowRun) keepGuard(reasons []GuardReason) error {
	k, ok := r.f.Store.(GuardKeeper)
	if !ok || len(reasons) == 0 {
		return nil
	}
	return k.KeepGuard(r.work, r.lease, VerdictText(reasons))
}

// applyOf is the staged apply of the run, under the lease of the KG the runner holds. A run whose source has no plan any more (it is being
// ended) names no source: only its progress is read and its apply abandoned.
func (r *flowRun) applyOf() graph.StagedApply {
	ap := graph.StagedApply{KG: r.kg, Generation: r.gen, Lease: r.kgLease, Now: r.f.Clock.Now(), ApplyID: ApplyIDOf(r.lease.No), Kind: graph.BatchSync, Joins: r.f.Plans.keyJoins()}
	if r.plan != nil {
		ap.SourceID = r.plan.Source.ID
	}
	return ap
}

// ApplyIDOf is the name of the apply of a run: what the head of the KG says it is applying, and what tells a run that is taken over that
// its chunks are applied.
func ApplyIDOf(run int64) string { return "run-" + strconv.FormatInt(run, 10) }

// maxHeadMoves is how many times in a row the runner reads the progress again when a chunk finds the head not where it was.
const maxHeadMoves = 3

// apply applies the chunks of the difference from where the head of the KG says the apply stands, and moves the run on to the volatile
// values. A difference with no row applies nothing. The context of the work is looked at between chunks.
func (r *flowRun) apply() error {
	if err := r.holdKG(r.work); err != nil {
		return err
	}
	p, err := r.f.Graph.StagedProgress(r.work, r.applyOf())
	if err == nil {
		r.applied.FromSeq, r.applied.ToSeq = p.AppliedSeq, p.AppliedSeq
	}
	for moved := 0; err == nil && (p.State == graph.StagedPending || p.State == graph.StagedOpen); {
		if err = r.work.Err(); err != nil {
			break
		}
		next, cerr := r.f.Graph.ApplyStagedChunk(r.work, r.applyOf(), p)
		switch {
		case kernel.CodeOf(cerr) == graph.CodeHeadMoved && moved < maxHeadMoves:
			moved++
			p, err = r.f.Graph.StagedProgress(r.work, r.applyOf())
		case cerr != nil:
			err = cerr
		default:
			p, moved = next, 0
			r.applied.ToSeq = p.AppliedSeq
			err = r.renew(r.work)
		}
	}
	if err != nil {
		return err
	}
	return r.f.Store.AdvanceRun(r.base, r.lease, RunApplying, RunVolatile)
}

// volatile writes the staged volatile values, an interval at a time from the first (an interval that is written again writes nothing, so a
// run taken over begins again), and moves the run on to the cleaning. It is not canceled.
func (r *flowRun) volatile() error {
	if err := r.holdKG(r.base); err != nil {
		return err
	}
	limit := r.f.Sizes.VolatileLimit
	if limit <= 0 {
		limit = DefaultVolatileLimit
	}
	var after graph.StagedVolatileCursor
	for {
		ap := r.applyOf()
		step, err := r.f.Graph.ApplyStagedVolatile(r.base, graph.StagedVolatile{KG: ap.KG, Generation: ap.Generation, Lease: ap.Lease, Now: ap.Now, ApplyID: ap.ApplyID,
			Kind: ap.Kind, SourceID: ap.SourceID, After: after, Limit: limit})
		if err != nil {
			return err
		}
		r.applied.VolatileWritten += step.Written
		if step.Written > 0 && step.Seq > 0 {
			if r.applied.VolatileFromSeq == 0 || step.Seq < r.applied.VolatileFromSeq {
				r.applied.VolatileFromSeq = step.Seq
			}
			r.applied.VolatileToSeq = max(r.applied.VolatileToSeq, step.Seq)
		}
		if step.Done {
			return r.f.Store.AdvanceRun(r.base, r.lease, RunVolatile, RunSettling)
		}
		after = step.Next
		if err := r.renew(r.base); err != nil {
			return err
		}
	}
}

// settle does the cleaning, which ends the run. The confirmation of the graph (①) is made under the lease of the KG, which is taken when
// the confirmation needs it and let go once it is written as done. It is not canceled.
func (r *flowRun) settle() error {
	d := &flowSettler{Settler: r.f.Store, r: r}
	if _, err := RunSettle(r.base, d, r.lease, r.f.Plans.settleStart(r.src, r.f.Sizes), flowConfirm{r}); err != nil {
		return err
	}
	r.ended = RunEnd{Stage: RunSucceeded}
	return nil
}

// flowConfirm confirms the graph with a SealConfirmer under the lease of the KG, taking it first.
type flowConfirm struct{ r *flowRun }

func (c flowConfirm) Confirm(ctx context.Context) error {
	if err := c.r.holdKG(ctx); err != nil {
		return err
	}
	return SealConfirmer{Applier: c.r.f.KG, KG: c.r.kg, Lease: c.r.kgLease}.Confirm(ctx)
}

// flowSettler is the port of the cleaning that lets the lease of the KG go once the confirmation is written as done.
type flowSettler struct {
	Settler
	r *flowRun
}

func (s *flowSettler) SettleBucket(ctx context.Context, lease RunLease, job SettleJob, part int) (SettleStep, error) {
	// the records the run computed are written as bound and the gate is held still, so no other run is computing: the merges it computed are done with (Flow.Scope)
	if job == SettleJobEnd && s.r.decided != nil {
		if err := s.r.decided(ctx); err != nil {
			return SettleStep{}, err
		}
		s.r.decided = nil
	}
	step, err := s.Settler.SettleBucket(ctx, lease, job, part)
	if err == nil && job == SettleJobConfirm {
		s.r.letKGGo()
	}
	return step, err
}

// holdKG takes the lease of the KG, waiting while another writer holds it, and reads the generation of the KG.
func (r *flowRun) holdKG(ctx context.Context) error {
	if r.held {
		return nil
	}
	err := r.waitFor(LeftKGLease, func() error {
		l, err := r.f.KG.Acquire(ctx, r.kg)
		r.kgLease = l
		return err
	}, graph.CodeLeaseHeld)
	if err != nil {
		return err
	}
	r.held = true
	kg, err := r.f.Graph.GetKG(ctx, r.kg.String())
	r.gen = kg.Generation
	return err
}

// letKGGo lets the lease of the KG go, if it is held. A lease that is lost is no error, and nothing else is to be done about one that cannot
// be let go: it runs out.
func (r *flowRun) letKGGo() {
	if r.held {
		r.held = false
		_ = r.f.KG.Release(context.WithoutCancel(r.base), r.kgLease) // it runs out by itself (ADR-0129)
	}
}

// renew renews the lease of the run and the lease of the KG, which the apply and the volatile values hold.
func (r *flowRun) renew(ctx context.Context) error {
	if err := r.f.Store.RenewRun(ctx, r.lease); err != nil {
		return err
	}
	term := r.f.KGTerm
	if term <= 0 {
		term = graph.DefaultLeaseTTL
	}
	l, err := r.f.Graph.RenewLease(ctx, r.kgLease, term, r.f.Clock.Now())
	if err == nil {
		r.kgLease = l
	}
	return err
}
