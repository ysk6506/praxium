package ingest

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The review of a run that is applied after a person confirms it (ADR-0183, REQ-416): the run receives and computes, shows its difference
// and waits in awaiting_confirmation. Nothing it holds there is written outside its staged tables. When it is confirmed it computes
// again, from the comparison with the raw records, and applies only if the difference is the one that was shown (its digest); else it
// waits again with the new one. A run that is discarded, that is not confirmed in time or that a server that starts again finds waiting
// ends, and its source keeps what it had.

// ReviewState is where the review of a run stands, as the record of the run keeps it. Digest is the digest of the difference as it was
// last shown (empty before the run first waited), Round how many times it was shown, Confirmed that the person confirmed what Digest
// stands for, and Changed that the last confirm found the difference other than the one shown and so showed it again.
type ReviewState struct {
	Digest    string
	Round     int
	Confirmed bool
	Changed   bool
}

// ReviewKeeper is what the runner needs of the store to hold a run for its review. ReviewDigest gives the digest of the difference of the
// run: it holds the rows by their kind, type, id, change and hashes and not the numbers the run took from sequences, so a run that computes
// the same difference again has the same digest. PauseForReview moves the run from computing to awaiting_confirmation, lets its lease and
// the gate of the KG go, and keeps the state of the review. A store of the runner that is not one (the fakes of the tests of the runner)
// cannot hold a run for review; the store of the service is one (ingestsvc.Store).
type ReviewKeeper interface {
	ReviewDigest(ctx context.Context, no int64) (string, error)
	PauseForReview(ctx context.Context, lease RunLease, state ReviewState) error
}

// The codes a run waiting for its review ends with when nobody confirms or discards it. A code is never renamed or reused.
const (
	// CodeReviewExpired: the run waited longer than the time a review may take.
	CodeReviewExpired kernel.Code = "ingest_review_expired"
	// CodeReviewLost: the server that started again found the run waiting, and a run waits for its review in no one's hands.
	CodeReviewLost kernel.Code = "ingest_review_lost"
)

// review is what a run applied after confirmation does once its difference is computed: it applies when the person confirmed this very
// difference, and otherwise waits for the person. The safeguards judge it for their reasons, which the review shows and the confirm
// accepts; they stop nothing here.
func (r *flowRun) review(st RunState) error {
	k, ok := r.f.Store.(ReviewKeeper)
	if !ok {
		return kernel.Errorf(kernel.CodeInvalidValue, "the store of the runs cannot hold a run for its review")
	}
	digest, err := k.ReviewDigest(r.work, r.lease.No)
	if err != nil {
		return err
	}
	if st.Review.Confirmed && st.Review.Digest == digest {
		return r.f.Store.AdvanceRun(r.work, r.lease, RunComputing, RunApplying)
	}
	if err := r.reasons(st.Marks); err != nil {
		return err
	}
	return r.hold(st)
}

// hold keeps the digest of the difference and the state of the review, and leaves the run waiting for a person.
func (r *flowRun) hold(st RunState) error {
	k, ok := r.f.Store.(ReviewKeeper)
	if !ok {
		return kernel.Errorf(kernel.CodeInvalidValue, "the store of the runs cannot hold a run for its review")
	}
	digest, err := k.ReviewDigest(r.work, r.lease.No)
	if err != nil {
		return err
	}
	next := ReviewState{Digest: digest, Round: st.Review.Round + 1, Changed: st.Review.Confirmed}
	if err := k.PauseForReview(r.work, r.lease, next); err != nil {
		return err
	}
	return flowLeft{why: LeftAwaiting}
}

// reasons has the guard find its reasons for the run and keeps them, whether they would stop it or not.
func (r *flowRun) reasons(marks SourceMarks) error {
	if r.f.Guard == nil {
		return nil
	}
	v, err := r.verdict(marks)
	if err != nil {
		return err
	}
	return r.keepGuard(v.Reasons)
}
