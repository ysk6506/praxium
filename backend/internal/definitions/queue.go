package definitions

import (
	"context"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The limits of one principal (REQ-221) and the merge queue. A principal is the ID of the actor: an agent has its own, so an
// agent that opens many branches fills its own room and not the one of the person it acts for.

// checkActorBranchLimits refuses a new branch when its author has too many open ones, or opened too many proposals in 24 hours.
func (s *Service) checkActorBranchLimits(ctx context.Context, actor Actor, open []Branch) error {
	mine := 0
	for _, b := range open {
		if len(b.Authors) > 0 && b.Authors[0].ID == actor.ID {
			mine++
		}
	}
	if err := overLimit("max_open_branches_per_actor", s.limits.MaxOpenBranchesPerActor, mine+1); err != nil {
		return err
	}
	all, err := s.store.Proposals(ctx, nil)
	if err != nil {
		return err
	}
	since := s.now().Add(-24 * time.Hour)
	today := 0
	for _, p := range all {
		if p.CreatedBy.ID == actor.ID && p.Emergency == "" && p.CreatedAt.After(since) {
			today++
		}
	}
	return overLimit("max_proposals_per_actor_per_day", s.limits.MaxProposalsPerActorPerDay, today+1)
}

// checkPendingLimit refuses a review when the author already has too many proposals that wait.
func (s *Service) checkPendingLimit(ctx context.Context, author Actor) error {
	list, err := s.store.Proposals(ctx, []ProposalState{ProposalInReview, ProposalApproved})
	if err != nil {
		return err
	}
	mine := 0
	for _, p := range list {
		if p.CreatedBy.ID == author.ID && p.Emergency == "" {
			mine++
		}
	}
	return overLimit("max_pending_per_actor", s.limits.MaxPendingPerActor, mine+1)
}

// QueueEntry is one approved proposal that waits for its merge.
type QueueEntry struct {
	Proposal Proposal
	// Position is the place in the queue from 1; the merges go in this order.
	Position int
	// ApprovedAt is when the approval that made it ready was given.
	ApprovedAt time.Time
	// Items are the items the branch changes.
	Items []string
	// Stale is true when the main line changed an item of the branch since its base (the merge would be refused).
	Stale bool
	// WaitsFor are the proposals ahead in the queue that change one of the same items.
	WaitsFor []string
}

// MergeQueue lists the proposals that are approved and wait for their merge, in the order the merges go: the oldest approval
// first. There is one queue and one merge at a time (the merge takes the store of the definitions); the queue does not merge
// by itself, it says what is next and what waits for whom.
func (s *Service) MergeQueue(ctx context.Context) ([]QueueEntry, error) {
	list, err := s.store.Proposals(ctx, []ProposalState{ProposalApproved})
	if err != nil {
		return nil, err
	}
	head, headNo, err := s.loadHead(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]QueueEntry, 0, len(list))
	for _, p := range list {
		b, err := s.store.Branch(ctx, p.BranchID)
		if err != nil {
			return nil, err
		}
		e := QueueEntry{Proposal: p}
		if n := len(p.Approvals); n > 0 {
			e.ApprovedAt = p.Approvals[n-1].At
		}
		for _, en := range b.Entries {
			e.Items = append(e.Items, en.ItemID)
		}
		sort.Strings(e.Items)
		e.Stale = s.checkStale(ctx, b, head, headNo) != nil
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].ApprovedAt.Equal(out[j].ApprovedAt) {
			return out[i].ApprovedAt.Before(out[j].ApprovedAt)
		}
		return out[i].Proposal.ID < out[j].Proposal.ID
	})
	for i := range out {
		out[i].Position = i + 1
		for j := 0; j < i; j++ {
			if shares(out[i].Items, out[j].Items) {
				out[i].WaitsFor = append(out[i].WaitsFor, out[j].Proposal.ID)
			}
		}
	}
	return out, nil
}

func shares(a, b []string) bool {
	for _, x := range a {
		i := sort.SearchStrings(b, x)
		if i < len(b) && b[i] == x {
			return true
		}
	}
	return false
}

// NextInQueue tells whether the proposal may be merged now: no proposal ahead of it in the queue changes one of its items. It is
// the rule that keeps the merges that touch the same items in the order of their approvals.
func (s *Service) NextInQueue(ctx context.Context, proposalID string) ([]string, error) {
	q, err := s.MergeQueue(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range q {
		if e.Proposal.ID == proposalID {
			return e.WaitsFor, nil
		}
	}
	return nil, kernel.Errorf(kernel.CodeNotFound, "the proposal %q is not in the merge queue", proposalID)
}
