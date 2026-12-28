package ingestsvc

import (
	"context"
	"log/slog"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The run that computes again what a merge or a split touched (ADR-0265): it reads no source. The records it computes are the ones marked as not solved, which every run reads,
// so it is the run of any source but for its reader, which has no event: no dataset is read whole and nothing is closed as unseen. It is not a collection of the source it is
// opened for: it has no safeguard, no review, no breaker, and the marks and the definition set of the source are left as they are.

// recomputePoll is how often the service looks whether the run that computes again is over.
const recomputePoll = 100 * time.Millisecond

// SetDecisionScope is given by the one who applies the decisions about duplicates: every run of the service takes the ranges that are not computed again yet (ADR-0265).
func (s *Service) SetDecisionScope(f ingest.DecisionScope) { s.scope.Store(&f) }

func (s *Service) decisionScope() ingest.DecisionScope {
	if f := s.scope.Load(); f != nil {
		return *f
	}
	return nil
}

// Recompute runs a run that computes again the records of the KG that are not solved, and waits for it to end. done is true when it was applied, or when no source of the KG
// has been applied (there is nothing to compute from); false when it cannot run now (every source has a run that is not over, or it did not succeed): the caller tries again.
func (s *Service) Recompute(ctx context.Context, kg graph.KGID) (bool, error) {
	sources, err := s.recomputeSources(ctx, kg)
	if err != nil || len(sources) == 0 {
		return err == nil, err
	}
	for _, source := range sources {
		reader := ingest.NewEventReader(nil)
		no, err := s.startRun(ctx, runStart{kg: kg.String(), source: source, mode: ingest.ApplyAutomatic, trigger: ingest.TriggerDecision, events: reader, via: &readVia{reader: reader}})
		if _, open := ExistingRun(err); open || kernel.CodeOf(err) == ingest.CodeRunOpen {
			continue
		}
		if err != nil {
			return false, err
		}
		return s.awaitRun(ctx, no)
	}
	s.cfg.Log.Info("praxium computes the range of a decision later: every source of the KG has a run that is not over", slog.String("kg", kg.String()))
	return false, nil
}

// waitsOutDecision waits for the run that computes a decision again when that run is what refused a start (the error of openRefused), and says whether to start once more: the
// run is the server's own work on the KG, so a start of the source comes after it and is not refused for it (ADR-0265).
func (s *Service) waitsOutDecision(ctx context.Context, refused error, rs runStart) bool {
	no, open := ExistingRun(refused)
	if !open || rs.waited || rs.trigger == ingest.TriggerDecision {
		return false
	}
	rec, err := s.cfg.Store.ReadRun(ctx, no)
	if err != nil || rec.Trigger != ingest.TriggerDecision {
		return false
	}
	_, err = s.awaitRun(ctx, no)
	return err == nil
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

// refusedStart answers a start whose run was not opened: it starts once more after the run of a decision that refused it.
func (s *Service) refusedStart(ctx context.Context, refused error, rs runStart) (RunID, error) {
	if !s.waitsOutDecision(ctx, refused, rs) {
		return 0, refused
	}
	rs.waited = true
	return s.startRun(ctx, rs)
}
