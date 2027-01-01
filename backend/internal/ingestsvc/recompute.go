package ingestsvc

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The turn that computes again what a changed decision is about (ADR-0266 decision 6): it reads no source. The identification of every run finds the decisions that
// changed and computes their range, so it is the run of any source but for its reader, which has no event: no dataset is read whole and nothing is closed as unseen.
// It is a turn of its own kind (ingest.DecisionSourceID, ADR-0266 decision 7): it takes the run of no source, has no safeguard, review or breaker, and waits only
// for the gate of the KG, where the runs that write the KG take turns.

// recomputePoll is how often the service looks whether the run that computes again is over.
const recomputePoll = 100 * time.Millisecond

// Collected says whether a source the definitions have has been applied to the KG: a KG without one has nothing to compute from.
func (s *Service) Collected(ctx context.Context, kg graph.KGID) (bool, error) {
	sources, err := s.recomputeSources(ctx, kg)
	return len(sources) > 0, err
}

// Recompute runs the turn that computes again what the changed decisions of the KG are about, and waits for it to end. done is true when it was applied, or when no
// source of the KG has been applied (there is nothing to compute from); false when such a turn is at work already or this one did not succeed: the caller tries again.
func (s *Service) Recompute(ctx context.Context, kg graph.KGID) (bool, error) {
	sources, err := s.recomputeSources(ctx, kg)
	if err != nil || len(sources) == 0 {
		return err == nil, err
	}
	reader := ingest.NewEventReader(nil)
	no, err := s.startRun(ctx, runStart{kg: kg.String(), source: ingest.DecisionSourceID, mode: ingest.ApplyAutomatic, trigger: ingest.TriggerDecision, events: reader,
		via: &readVia{reader: reader}})
	if _, open := ExistingRun(err); open || kernel.CodeOf(err) == ingest.CodeRunOpen {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return s.awaitRun(ctx, no)
}

// recomputeSources are the sources the KG has collected that the definitions still have and do not disable.
func (s *Service) recomputeSources(ctx context.Context, kg graph.KGID) ([]string, error) {
	applied, err := s.cfg.Store.AppliedSources(ctx, kg)
	if err != nil {
		return nil, err
	}
	setup, err := s.cfg.Sources.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = setup.Close() }()
	var out []string
	for id := range applied {
		if p := planOf(setup.Plans(), id); p != nil && !p.Source.Disabled {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out, nil
}

// awaitRun waits for the run to be over and says whether it succeeded.
func (s *Service) awaitRun(ctx context.Context, no RunID) (bool, error) {
	t := time.NewTicker(recomputePoll)
	defer t.Stop()
	for {
		rec, err := s.cfg.Store.ReadRun(ctx, no)
		if err != nil {
			return false, err
		}
		if rec.Stage.Over() {
			return rec.Stage == ingest.RunSucceeded, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-s.ctx.Done():
			return false, nil
		case <-t.C:
		}
	}
}

// modeOf is the way a start applies and why: the first run of a source with a set of a high grade is held for its review, which the run of a decision is not.
func (s *Service) modeOf(ctx context.Context, rs runStart) (mode, reason string, err error) {
	if rs.trigger == ingest.TriggerDecision {
		return rs.mode, rs.reason, nil
	}
	return s.heldFirst(ctx, rs.source, rs.mode, rs.reason)
}

// plansFor are the plans a run of the source is made of: those of the setup, and for the turn of the decisions the plan of its own source with them.
func plansFor(setup Setup, source string) []*ingest.Plan {
	plans := setup.Plans()
	if source != ingest.DecisionSourceID || len(plans) == 0 {
		return plans
	}
	return append(slices.Clip(plans), ingest.DecisionPlan(plans[0]))
}

// UpgradePending says whether the KG has still to be computed whole because it was upgraded (ADR-0266 decision 6): the turn of the decisions does it.
func (s *Service) UpgradePending(ctx context.Context, kg graph.KGID) (bool, error) {
	return s.cfg.Store.UpgradePending(ctx, kg)
}
