package definitions

import (
	"context"
	"slices"
	"strings"
)

// OpenTwin finds the open proposal that already holds the very changes of a draft, written by the same author: a command that is run again with the same files, or a
// call that is sent again, would otherwise open a second proposal that every approver has to look at and one of them has to close (ADR-0252). Only a proposal in review
// or approved counts, and the oldest is the answer; an emergency revert is never one of the pair, and a proposal whose changes stand on another base (the main line moved
// an item since) is not the same proposal, as it is not approved for the same change. ok is false when there is none.
func (s *Service) OpenTwin(ctx context.Context, draft Proposal) (twin Proposal, ok bool, err error) {
	if draft.Emergency != "" {
		return Proposal{}, false, nil
	}
	mine, err := s.store.Branch(ctx, draft.BranchID)
	if err != nil {
		return Proposal{}, false, err
	}
	open, err := s.store.Proposals(ctx, []ProposalState{ProposalInReview, ProposalApproved})
	if err != nil {
		return Proposal{}, false, err
	}
	want := entryKeys(mine.Entries)
	for _, q := range open {
		if !couldBeTwin(q, draft) || (ok && !q.CreatedAt.Before(twin.CreatedAt)) {
			continue
		}
		b, err := s.store.Branch(ctx, q.BranchID)
		if err != nil {
			return Proposal{}, false, err
		}
		if b.State == BranchOpen && slices.Equal(want, entryKeys(b.Entries)) {
			twin, ok = q, true
		}
	}
	return twin, ok, nil
}

// couldBeTwin says whether a proposal is another one of the same author that is not an emergency revert.
func couldBeTwin(q, draft Proposal) bool {
	return q.ID != draft.ID && q.Emergency == "" && sameParty(q.CreatedBy, draft.CreatedBy)
}

// entryKeys says what the entries of a branch change, in an order that does not depend on the order they were sent in. The id of an item that is new is left out: it is
// given when the change is sent, so that the same change sent twice has two ids, and the kind, the name and the content tell the item.
func entryKeys(entries []BranchEntry) []string {
	keys := make([]string, len(entries))
	for i, e := range entries {
		id := e.ItemID
		if e.Op == OpAdd {
			id = ""
		}
		keys[i] = strings.Join([]string{id, string(e.Op), e.Kind, e.Name, e.ContentHash, e.BaseHash}, "\x1f")
	}
	slices.Sort(keys)
	return keys
}
