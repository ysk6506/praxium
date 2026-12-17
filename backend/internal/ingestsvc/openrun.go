package ingestsvc

import (
	"context"
	"errors"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// ReasonAwaitingReview is the Reason of an OpenRunError whose run waits for a person to confirm or discard it (a first apply held for its review, or a start
// that asked for the review): a source with such a run starts no other until it is settled or expires (ADR-0218).
const ReasonAwaitingReview = "awaiting_review"

// OpenRunError is a start of a source that has a run that is not over (ingest.CodeRunOpen): Existing is that run. Reason says why the run is not over when it
// waits for a person (ReasonAwaitingReview), and RetryAfter when the start may be made again at the latest: the run expires after the review limit; zero
// when it is not known. The sender of a push or a refresh that is refused with it was not taken in: it sends the rows again then.
type OpenRunError struct {
	Existing   RunID
	Reason     string
	RetryAfter time.Duration
	err        error
}

func (e *OpenRunError) Error() string { return e.err.Error() }
func (e *OpenRunError) Unwrap() error { return e.err }

// ExistingRun is the run a refused start met, when the start was refused because the source has a run that is not over.
func ExistingRun(err error) (RunID, bool) {
	var o *OpenRunError
	if errors.As(err, &o) {
		return o.Existing, true
	}
	return 0, false
}

// openRefused is the error of a start whose run was not opened: a source with a run that is not over names that run.
func (s *Service) openRefused(ctx context.Context, err error, kg graph.KGID, source string) error {
	if kernel.CodeOf(err) != ingest.CodeRunOpen {
		return err
	}
	runs, lerr := s.cfg.Store.ListRuns(ctx, ingest.RunFilter{KG: kg, Source: source, Stages: openStages(), Limit: 1})
	if lerr != nil || len(runs) == 0 {
		// the run ended in the meantime: the start is refused all the same, and may be made again
		return err
	}
	open := &OpenRunError{Existing: runs[0].No, err: kernel.Errorf(ingest.CodeRunOpen, "the source %q has the run %s, which is not over", source, kernel.RunRef(runs[0].No))}
	if runs[0].Stage == ingest.RunAwaitingConfirmation {
		// the run waits for a person and goes on only when it is confirmed or discarded, or expires: the sender is told so, and when to come back at the latest
		open.Reason, open.RetryAfter = ReasonAwaitingReview, s.reviewEndsIn()
	}
	return open
}

// reviewEndsIn is when a run that waits for its review is over at the latest: its limit. The run expires by the clock of the database from the time it was
// last written, which the service does not read, so the time left is at most this and the sender may ask again sooner.
func (s *Service) reviewEndsIn() time.Duration {
	if s.cfg.ReviewLimit <= 0 {
		return DefaultReviewLimit
	}
	return s.cfg.ReviewLimit
}
