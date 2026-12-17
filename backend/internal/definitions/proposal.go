package definitions

import (
	"context"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Policy is what the caller decides about approvals; the unit does not know roles.
type Policy struct {
	// SoloApproval lets an author approve their own proposal. The approval says that it was solo, so the audit shows it.
	SoloApproval bool
	// Belongs says what an item of the proposal belongs to (REQ-163): the scopes it is in and whether it is of the
	// organization standard. Nil means the caller keeps no scope rule.
	Belongs func(BranchEntry) Belonging
	// ApproverScopes are the scopes the approver holds; nil is the whole scope (the server reads them from the grants of the approver role, ADR-0194).
	ApproverScopes []ScopeRef
	// HoldsOrgStandard is true for an approver who may approve items of the organization standard (the model steward).
	HoldsOrgStandard bool
	// SensitivityApprover is true for the admin, the only one who approves an item that lets an attribute be less sensitive than the
	// column it reads (REQ-173).
	SensitivityApprover bool
	// EmergencyApprover lets the approver approve an emergency revert whose author they are (the admin, REQ-129).
	EmergencyApprover bool
	// Need is what the risk of the proposal asks of its approvals (REQ-220); the zero value is one approval of anyone who may approve.
	Need ApprovalNeed
	// Roles are the roles the approver approves with; they are kept on the approval.
	Roles []string
}

// ApprovalNeed is how many people approve a proposal and with which roles: Count distinct people, and, when Roles is not
// empty, at least one of the approvals given with one of the roles.
type ApprovalNeed struct {
	Count int      `json:"count"`
	Roles []string `json:"roles,omitempty"`
	// OrgStandard says that an item of the proposal is of the organization standard, so that every approval is given by someone who holds the role of the standard
	// (the model steward) and not by any approver. The server sets it from the same Belonging that the approval is refused by (Policy.Belongs), so that what a
	// reader is told a proposal asks and what it refuses cannot differ (ADR-0252).
	OrgStandard bool `json:"org_standard,omitempty"`
}

// Met tells whether the approvals of one content are enough: Count distinct people (none counts as one) and one of the roles.
// A solo approval, which the policy of a test deployment allows, needs one approval whatever the count. An emergency approval is enough.
func (n ApprovalNeed) Met(approvals []Approval, contentHash string, solo bool) bool {
	count := max(n.Count, 1)
	if solo {
		count = 1
	}
	var seen []Actor
	roleOK := len(n.Roles) == 0
	for _, a := range approvals {
		if a.ContentHash != contentHash {
			continue
		}
		if a.Emergency {
			return true
		}
		if slices.ContainsFunc(seen, func(o Actor) bool { return sameParty(o, a.By) }) {
			continue
		}
		seen = append(seen, a.By)
		roleOK = roleOK || slices.ContainsFunc(a.Roles, func(r string) bool { return slices.Contains(n.Roles, r) })
	}
	return len(seen) >= count && roleOK
}

// ScopeRef names a scope: a kind such as "type" or "source" and the id of it.
type ScopeRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Belonging is what an item belongs to: the scopes that must cover it and whether it is of the organization standard.
type Belonging struct {
	Scopes      []ScopeRef
	OrgStandard bool
	// LowersSensitivity is true for an item that lets an attribute be less sensitive than the column it reads.
	LowersSensitivity bool
	// WholeScopeOnly is true for an item whose scope cannot be told (a saved query or an edge definition that names no type of the model): only an approver of
	// the whole scope approves it, and the refusal says so (ADR-0208).
	WholeScopeOnly bool
}

// The reasons an approval is refused (ApprovalError.Reason).
const (
	RefusedSelf        = "self_approval"
	RefusedNotPerson   = "not_a_person"
	RefusedOutOfScope  = "out_of_scope"
	RefusedOrgStandard = "org_standard_role"
	RefusedDuplicate   = "already_approved"
	RefusedNeed        = "approvals_missing"
	// RefusedSensitivity is the approval of an item that lowers a sensitivity by someone who is not the admin.
	RefusedSensitivity = "sensitivity_admin_required"
)

// ApprovalError is the refusal of an approval for a reason of who approves; Items are the items that are out of the
// approver's reach for the last two reasons.
type ApprovalError struct {
	Reason string
	Items  []string
	err    *kernel.Error
}

// Error implements error.
func (e *ApprovalError) Error() string { return e.err.Error() }

// Unwrap gives the kernel error that carries the code (conflict).
func (e *ApprovalError) Unwrap() error { return e.err }

func refuseApproval(reason string, items []string, format string, args ...any) error {
	return &ApprovalError{Reason: reason, Items: items, err: kernel.Errorf(kernel.CodeConflict, format, args...)}
}

// checkApproverReach refuses an approver who does not hold the scope of every changed item, or the role of the
// organization standard for an item of it.
func checkApproverReach(p Proposal, b Branch, pol Policy) error {
	if pol.Belongs == nil {
		return nil
	}
	var r reachRefusals
	for _, e := range b.Entries {
		r.add(e.ItemID, pol.Belongs(e), pol)
	}
	return r.refusal(p)
}

// reachRefusals are the items of a branch an approver may not approve, by the reason.
type reachRefusals struct {
	scope, org, lowers, whole []string
}

// add sorts an item into the reasons the approver may not approve it.
func (r *reachRefusals) add(id string, bel Belonging, pol Policy) {
	if bel.WholeScopeOnly && pol.ApproverScopes != nil {
		r.whole = append(r.whole, id)
	}
	if bel.LowersSensitivity && !pol.SensitivityApprover {
		r.lowers = append(r.lowers, id)
	}
	if bel.OrgStandard && !pol.HoldsOrgStandard {
		r.org = append(r.org, id)
	}
	if outOfScope(bel, pol) {
		r.scope = append(r.scope, id)
	}
}

// refusal is the refusal of the first reason there is, or nil.
func (r reachRefusals) refusal(p Proposal) error {
	if len(r.lowers) > 0 {
		return refuseApproval(RefusedSensitivity, r.lowers, "the proposal %q lets an attribute be less sensitive than its column (%s); the admin approves it", p.ID, strings.Join(r.lowers, ", "))
	}
	if len(r.org) > 0 {
		return refuseApproval(RefusedOrgStandard, r.org, "the proposal %q changes organization standard items (%s); the model steward approves them", p.ID, strings.Join(r.org, ", "))
	}
	if len(r.whole) > 0 {
		return refuseApproval(RefusedOutOfScope, r.whole, "the proposal %q changes items whose types cannot be told (%s), so only an approver of the whole scope approves them", p.ID, strings.Join(r.whole, ", "))
	}
	if len(r.scope) > 0 {
		return refuseApproval(RefusedOutOfScope, r.scope, "the proposal %q changes items outside the scope of the approver (%s)", p.ID, strings.Join(r.scope, ", "))
	}
	return nil
}

// outOfScope says whether an item needs a scope the approver does not hold.
func outOfScope(bel Belonging, pol Policy) bool {
	if pol.ApproverScopes == nil {
		return false
	}
	for _, need := range bel.Scopes {
		if !slices.Contains(pol.ApproverScopes, need) {
			return true
		}
	}
	return false
}

// ApproveInput approves one content of a proposal.
type ApproveInput struct {
	ProposalID string
	// ContentHash is the content the approver looked at (the ContentHash of the proposal); an approval of another
	// content is refused, so an edit between looking and approving is not approved by mistake.
	ContentHash string
	Actor       Actor
	Policy      Policy
}

// sameParty tells whether two actors are one party for approvals: the same principal, or one acting on behalf of
// the other, or both on behalf of the same one.
func sameParty(a, b Actor) bool {
	return a.ID == b.ID ||
		(a.OnBehalfOf != "" && (a.OnBehalfOf == b.OnBehalfOf || a.OnBehalfOf == b.ID)) ||
		(b.OnBehalfOf != "" && b.OnBehalfOf == a.ID)
}

// RequestReview takes a draft to in_review. A proposal that changes nothing cannot be reviewed.
func (s *Service) RequestReview(ctx context.Context, proposalID string, actor Actor) (Proposal, error) {
	if err := s.checkActor(actor); err != nil {
		return Proposal{}, err
	}
	p, err := s.store.Proposal(ctx, proposalID)
	if err != nil {
		return Proposal{}, err
	}
	if p.State != ProposalDraft {
		return Proposal{}, kernel.Errorf(kernel.CodeConflict, "the proposal %q is %s; only a draft goes to review", p.ID, p.State)
	}
	b, err := s.store.Branch(ctx, p.BranchID)
	if err != nil {
		return Proposal{}, err
	}
	if len(b.Entries) == 0 {
		return Proposal{}, kernel.Errorf(kernel.CodeInvalidValue, "the proposal %q changes nothing, so there is nothing to review", p.ID)
	}
	if p.Emergency == "" {
		if err := s.checkPendingLimit(ctx, p.CreatedBy); err != nil {
			return Proposal{}, err
		}
	}
	return s.saveProposal(ctx, p, func(p *Proposal) { p.State = ProposalInReview })
}

// Approve records an approval of the content the approver saw and takes the proposal from in_review to approved. An
// author of the branch, or whoever acts for one, cannot approve unless the policy allows a solo approval.
func (s *Service) Approve(ctx context.Context, in ApproveInput) (Proposal, error) {
	if err := s.checkActor(in.Actor); err != nil {
		return Proposal{}, err
	}
	p, err := s.proposalToApprove(ctx, in)
	if err != nil {
		return Proposal{}, err
	}
	b, err := s.store.Branch(ctx, p.BranchID)
	if err != nil {
		return Proposal{}, err
	}
	solo, emergency, err := approverStanding(in, p, b)
	if err != nil {
		return Proposal{}, err
	}
	now := s.now()
	return s.saveProposal(ctx, p, func(p *Proposal) {
		p.Approvals = append(p.Approvals, Approval{By: in.Actor, ContentHash: p.ContentHash, At: now, Solo: solo, Emergency: emergency,
			Roles: slices.Clone(in.Policy.Roles)})
		if in.Policy.Need.Met(p.Approvals, p.ContentHash, in.Policy.SoloApproval && solo) {
			p.State = ProposalApproved
		}
	})
}

// approverStanding judges who approves: only a person, not an author unless the policy allows it or it is an emergency revert, with the
// scope of the items, and once. It says whether the approval is solo or an emergency one.
func approverStanding(in ApproveInput, p Proposal, b Branch) (solo, emergency bool, err error) {
	if !in.Actor.IsPerson() {
		return false, false, refuseApproval(RefusedNotPerson, nil, "only a person approves a proposal, and %q is an %s", in.Actor.ID, in.Actor.Kind)
	}
	solo = isAuthor(in.Actor, p, b)
	emergency = p.Emergency != "" && in.Policy.EmergencyApprover
	if solo && !in.Policy.SoloApproval && !emergency {
		return false, false, refuseApproval(RefusedSelf, nil, "an author of the proposal %q cannot approve it", p.ID)
	}
	if err := checkApproverReach(p, b, in.Policy); err != nil {
		return false, false, err
	}
	if alreadyApproved(p, in.Actor) {
		return false, false, refuseApproval(RefusedDuplicate, nil, "%q or someone on their side already approved the proposal %q", in.Actor.ID, p.ID)
	}
	return solo, emergency, nil
}

// proposalToApprove reads the proposal an approval is for and checks that it is in review and is the content that was looked at.
func (s *Service) proposalToApprove(ctx context.Context, in ApproveInput) (Proposal, error) {
	p, err := s.store.Proposal(ctx, in.ProposalID)
	if err != nil {
		return Proposal{}, err
	}
	if p.State != ProposalInReview {
		return Proposal{}, kernel.Errorf(kernel.CodeConflict, "the proposal %q is %s; only one in review is approved", p.ID, p.State)
	}
	if in.ContentHash != p.ContentHash {
		return Proposal{}, kernel.Errorf(kernel.CodeConflict, "the proposal %q has other content than the one that was looked at", p.ID)
	}
	return p, nil
}

// alreadyApproved tells whether the actor, or one on their side, approved this content of the proposal.
func alreadyApproved(p Proposal, actor Actor) bool {
	return slices.ContainsFunc(p.Approvals, func(a Approval) bool { return a.ContentHash == p.ContentHash && sameParty(a.By, actor) })
}

// isAuthor tells whether the actor is an author of the proposal, or acts for one or is acted for by one.
func isAuthor(a Actor, p Proposal, b Branch) bool {
	solo := sameParty(a, p.CreatedBy)
	for _, author := range b.Authors {
		solo = solo || sameParty(a, author)
	}
	return solo
}

// Close closes a proposal that is not merged or closed, and its branch with it. It is final: a closed proposal does
// not open again, and a new one is made from a new branch.
func (s *Service) Close(ctx context.Context, proposalID string, actor Actor, reason CloseReason) (Proposal, error) {
	if err := s.checkActor(actor); err != nil {
		return Proposal{}, err
	}
	switch reason {
	case CloseAbandoned, CloseRejected, CloseSuperseded:
	default:
		return Proposal{}, kernel.Errorf(kernel.CodeInvalidValue, "a proposal is closed as abandoned, rejected or superseded, not %q", reason)
	}
	b, p, err := s.loadPairOfProposal(ctx, proposalID)
	if err != nil {
		return Proposal{}, err
	}
	if p.State == ProposalMerged || p.State == ProposalClosed {
		return Proposal{}, kernel.Errorf(kernel.CodeConflict, "the proposal %q is %s and cannot be closed", p.ID, p.State)
	}
	bv, pv := b.Version, p.Version
	was := p
	b.State, b.UpdatedAt = BranchClosed, s.now()
	p.State, p.CloseReason, p.ClosedBy, p.UpdatedAt = ProposalClosed, reason, actor.ID, b.UpdatedAt
	if err := s.commit(ctx, Write{Branches: []BranchWrite{{Branch: b, Expect: bv}}, Proposals: []ProposalWrite{{Proposal: p, Expect: pv}}}, was); err != nil {
		return Proposal{}, err
	}
	p.Version = pv + 1
	return p, nil
}

func (s *Service) loadPairOfProposal(ctx context.Context, proposalID string) (Branch, Proposal, error) {
	p, err := s.store.Proposal(ctx, proposalID)
	if err != nil {
		return Branch{}, Proposal{}, err
	}
	b, err := s.store.Branch(ctx, p.BranchID)
	return b, p, err
}

// saveProposal changes a proposal alone, from the version that was read.
func (s *Service) saveProposal(ctx context.Context, p Proposal, change func(*Proposal)) (Proposal, error) {
	expect := p.Version
	was := p
	was.Approvals = append([]Approval(nil), p.Approvals...)
	change(&p)
	p.UpdatedAt = s.now()
	if err := s.commit(ctx, Write{Proposals: []ProposalWrite{{Proposal: p, Expect: expect}}}, was); err != nil {
		return Proposal{}, err
	}
	p.Version = expect + 1
	return p, nil
}
