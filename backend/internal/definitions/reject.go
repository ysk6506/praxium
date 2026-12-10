package definitions

import (
	"context"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// closePair closes a proposal and its branch in one write, with the note of a rejection.
func (s *Service) closePair(ctx context.Context, b Branch, p Proposal, actor Actor, reason CloseReason, note string) (Proposal, error) {
	bv, pv := b.Version, p.Version
	was := p
	b.State, b.UpdatedAt = BranchClosed, s.now()
	p.State, p.CloseReason, p.ClosedBy, p.CloseNote, p.UpdatedAt = ProposalClosed, reason, actor.ID, note, b.UpdatedAt
	if err := s.commit(ctx, Write{Branches: []BranchWrite{{Branch: b, Expect: bv}}, Proposals: []ProposalWrite{{Proposal: p, Expect: pv}}}, was); err != nil {
		return Proposal{}, err
	}
	p.Version = pv + 1
	return p, nil
}

// MaxRejectNote is how many characters the reason of a rejection may have.
const MaxRejectNote = 2000

// RejectInput is the rejection of one content of a proposal by someone who may approve it.
type RejectInput struct {
	ProposalID string
	// ContentHash is the content the reviewer looked at; a proposal whose content is another one is not rejected, as it is not approved, so that an edit between
	// looking and rejecting is not rejected unseen.
	ContentHash string
	// Reason is why the proposal is sent back; it is required, and it is what the authors read.
	Reason string
	Actor  Actor
	Policy Policy
}

// Reject closes a proposal that is in review or approved, with the reason rejected and the note the reviewer wrote (ADR-0225). It is the reviewer's counterpart of
// an approval and is judged like it: only a person, not an author of the proposal unless it is an emergency revert of the admin, and only for items the
// reviewer holds the scope of. The rules of the organization standard and of the sensitivity are for approving: a reviewer who may not approve an item may still
// send it back.
func (s *Service) Reject(ctx context.Context, in RejectInput) (Proposal, error) {
	if err := s.checkActor(in.Actor); err != nil {
		return Proposal{}, err
	}
	note, err := rejectNote(in.Reason)
	if err != nil {
		return Proposal{}, err
	}
	b, p, err := s.loadPairOfProposal(ctx, in.ProposalID)
	if err != nil {
		return Proposal{}, err
	}
	if err := checkRejectable(p, in.ContentHash); err != nil {
		return Proposal{}, err
	}
	if err := checkRejector(in, b, p); err != nil {
		return Proposal{}, err
	}
	return s.closePair(ctx, b, p, in.Actor, CloseRejected, note)
}

// rejectNote is the reason as it is kept: it is needed and it is not longer than MaxRejectNote characters.
func rejectNote(reason string) (string, error) {
	note := strings.TrimSpace(reason)
	switch {
	case note == "":
		return "", kernel.Errorf(kernel.CodeInvalidValue, "a proposal is rejected with a reason")
	case len([]rune(note)) > MaxRejectNote:
		return "", kernel.Errorf(kernel.CodeInvalidValue, "the reason of a rejection has at most %d characters", MaxRejectNote)
	}
	return note, nil
}

// checkRejectable refuses a proposal that is not in review or approved, or whose content is not the one that was looked at.
func checkRejectable(p Proposal, contentHash string) error {
	if p.State != ProposalInReview && p.State != ProposalApproved {
		return kernel.Errorf(kernel.CodeConflict, "the proposal %q is %s; only one in review or approved is rejected", p.ID, p.State)
	}
	if contentHash != p.ContentHash {
		return kernel.Errorf(kernel.CodeConflict, "the proposal %q has other content than the one that was looked at", p.ID)
	}
	return nil
}

// checkRejector refuses a reviewer who is not a person, who is an author of the proposal (unless the policy lets one approve alone, or it is an emergency of the
// admin), or who does not hold the scope of the changed items.
func checkRejector(in RejectInput, b Branch, p Proposal) error {
	if !in.Actor.IsPerson() {
		return refuseApproval(RefusedNotPerson, nil, "only a person rejects a proposal, and %q is an %s", in.Actor.ID, in.Actor.Kind)
	}
	if emergency := p.Emergency != "" && in.Policy.EmergencyApprover; isAuthor(in.Actor, p, b) && !in.Policy.SoloApproval && !emergency {
		return refuseApproval(RefusedSelf, nil, "an author of the proposal %q cannot reject it; the author closes it", p.ID)
	}
	return checkRejectorReach(b, p, in.Policy)
}

// checkRejectorReach refuses a reviewer who does not hold the scope of every changed item: a rejection is judged by the scope alone.
func checkRejectorReach(b Branch, p Proposal, pol Policy) error {
	if pol.Belongs == nil {
		return nil
	}
	var r reachRefusals
	for _, e := range b.Entries {
		bel := pol.Belongs(e)
		if bel.WholeScopeOnly && pol.ApproverScopes != nil {
			r.whole = append(r.whole, e.ItemID)
		}
		if outOfScope(bel, pol) {
			r.scope = append(r.scope, e.ItemID)
		}
	}
	return r.refusal(p)
}
