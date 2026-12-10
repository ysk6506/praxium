package definitions

import (
	"context"
	"sync/atomic"
)

// What the service tells after it has written (ADR-0224): a proposal that was made or came to another state, and a set that was made. A screen is told by
// the events of the server, which hang on this one place, so that every way a proposal moves (a route, the merge queue, a revert) is told the same.

// ProposalNotice says that a proposal was made (From is empty) or came to another state, or that its approvals changed.
type ProposalNotice struct {
	ID, BranchID string
	From, To     ProposalState
	Approvals    int
	CloseReason  CloseReason
	// MergedSetNo is the number of the set a merge made, 0 for any other change.
	MergedSetNo int64
}

// SetNotice says that a write made the set No: how it came to be and the proposal that was merged into it ("" for a direct apply).
type SetNotice struct {
	No         int64
	Origin     Origin
	ProposalID string
}

// Notice is what one write did. Either part may be nil.
type Notice struct {
	Proposals []ProposalNotice
	Set       *SetNotice
}

// Observe sets the function that is told of every write the service makes (nil tells nobody). It is for the server, which sets it once; it must be quick and
// must not call the service.
func (s *Service) Observe(fn func(Notice)) {
	if fn == nil {
		s.observer.Store(nil)
		return
	}
	s.observer.Store(&fn)
}

// observerFn is the pointer the service keeps the function in.
type observerFn = atomic.Pointer[func(Notice)]

// commit writes to the store and, when that worked, tells the observer what changed. before are the proposals as they were read before the write: a proposal
// of the write that is not among them was made by it.
func (s *Service) commit(ctx context.Context, w Write, before ...Proposal) error {
	if err := s.store.Commit(ctx, w); err != nil {
		return err
	}
	if fn := s.observer.Load(); fn != nil {
		if n, ok := noticeOf(w, before); ok {
			(*fn)(n)
		}
	}
	return nil
}

// noticeOf says what a write did.
func noticeOf(w Write, before []Proposal) (Notice, bool) {
	var n Notice
	for _, pw := range w.Proposals {
		p := pw.Proposal
		var was *Proposal
		for i := range before {
			if before[i].ID == p.ID {
				was = &before[i]
			}
		}
		pn := ProposalNotice{ID: p.ID, BranchID: p.BranchID, To: p.State, Approvals: len(p.Approvals), CloseReason: p.CloseReason, MergedSetNo: p.MergedSetNo}
		if was != nil {
			if was.State == p.State && len(was.Approvals) == len(p.Approvals) {
				continue
			}
			pn.From = was.State
		}
		n.Proposals = append(n.Proposals, pn)
	}
	if w.Set != nil {
		n.Set = &SetNotice{No: w.Set.No, Origin: w.Set.Origin, ProposalID: w.Set.ProposalID}
	}
	return n, len(n.Proposals) > 0 || n.Set != nil
}
