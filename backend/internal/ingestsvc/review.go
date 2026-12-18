package ingestsvc

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The review of a run that is applied after confirmation (ADR-0183, REQ-416, REQ-492). The run computes, shows its difference in its
// report and waits in the record with no server driving it. Confirm takes it back to computing: it computes again from the comparison
// with the raw records, as the KG and the definitions are now, and applies only if its difference is the one that was shown; else it waits
// again, with the new difference and Review.Changed. Discard ends it with nothing written. A review that nobody settles ends as canceled
// after ReviewLimit.

// Review is where the review of a run stands, for a reader: how many times its difference was shown and whether the last confirm found it
// changed (and so showed it again). Zero for a run that was never held for its review.
type Review struct {
	Round   int
	Changed bool
}

// Confirm confirms a run that waits for its review: it is computed again and applied when its difference is the one that was shown. A run
// that does not wait is ingest.CodeRunStage, and a KG that has another run at work is ingest.CodeKGGateTaken (the run goes on waiting).
// The definitions are read as they are now.
func (s *Service) Confirm(ctx context.Context, no RunID) error {
	if err := s.open(); err != nil {
		return err
	}
	rec, err := s.cfg.Store.ReadRun(ctx, no)
	if err != nil {
		return err
	}
	if rec.Stage != ingest.RunAwaitingConfirmation {
		return kernel.Errorf(ingest.CodeRunStage, "the run %s is %s, not waiting for its review", kernel.RunRef(no), rec.Stage)
	}
	j, err := s.resumeJob(ctx, rec)
	if err != nil {
		return err
	}
	var kept ingest.RunSet
	if j.held != nil {
		kept = ingest.RunSet{No: j.set.No, Hash: j.set.Hash} // the run takes the set the server holds, in the same write that puts it to work (ADR-0260)
	}
	lease, err := s.cfg.Store.ConfirmReview(ctx, no, s.cfg.Owner, RunTerm, j.plans.DefinitionSet(), kept)
	if err != nil {
		_ = j.setup.Close()
		return err
	}
	j.lease, j.accept, j.unwatched = lease, rec.Accept, unwatchedTrigger(rec.Trigger)
	if s.cfg.FirstApply != nil {
		// the run that a person confirmed applies the newest set: the wait of the source is over
		if err := s.cfg.FirstApply.ConfirmFirstApply(ctx, rec.Source, fmt.Sprintf("run %d", no), s.cfg.Clock.Now()); err != nil {
			s.cfg.Log.Warn("praxium could not end the wait of a first apply", slog.String("source", rec.Source), slog.String("error", err.Error()))
		}
	}
	s.cfg.Log.Info("praxium confirmed a run", slog.Int64("run", no), slog.String("source", rec.Source))
	return s.launch(j)
}

// Discard discards a run that waits for its review: it ends as discarded, its staged tables emptied and its source as it was. A run that
// does not wait is ingest.CodeRunStage.
func (s *Service) Discard(ctx context.Context, no RunID) error {
	if err := s.open(); err != nil {
		return err
	}
	return s.endReview(ctx, no, ingest.RunEnd{Stage: ingest.RunDiscarded, Code: string(ingest.CodeRunDiscarded)})
}

// endReview ends a run that waits for its review. Nothing was written outside its staged tables, so it is the lease of the run and the
// emptying of them.
func (s *Service) endReview(ctx context.Context, no RunID, end ingest.RunEnd) error {
	rec, err := s.cfg.Store.ReadRun(ctx, no)
	if err != nil {
		return err
	}
	if rec.Stage != ingest.RunAwaitingConfirmation {
		return kernel.Errorf(ingest.CodeRunStage, "the run %s is %s, not waiting for its review", kernel.RunRef(no), rec.Stage)
	}
	lease, err := s.cfg.Store.AcquireRun(ctx, no, s.cfg.Owner, RunTerm)
	if err != nil {
		return err
	}
	if err := s.cfg.Store.EndRunEmptied(ctx, lease, end); err != nil {
		return err
	}
	s.report(no, ingest.FlowResult{End: end}, nil)
	return nil
}

// ExpireReviews ends the runs that waited for their review longer than ReviewLimit, as canceled, and gives how many it ended.
func (s *Service) ExpireReviews(ctx context.Context) (int, error) {
	nos, err := s.cfg.Store.ReviewsOlderThan(ctx, s.cfg.ReviewLimit)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, no := range nos {
		err := s.endReview(ctx, no, ingest.RunEnd{Stage: ingest.RunCanceled, Code: string(ingest.CodeReviewExpired)})
		if err = passOver(err); err != nil {
			return n, err
		}
		if err == nil {
			n++
		}
	}
	return n, nil
}

// sweepReviews ends the reviews that waited too long, every ReviewSweep, until the service is closed.
func (s *Service) sweepReviews() {
	defer s.wg.Done()
	t := time.NewTicker(s.cfg.ReviewSweep)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		if _, err := s.ExpireReviews(s.ctx); err != nil && s.ctx.Err() == nil {
			s.cfg.Log.Warn("praxium could not end the reviews that waited too long", slog.String("error", err.Error()))
		}
	}
}
