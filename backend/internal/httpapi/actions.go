package httpapi

import (
	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// The shape of meta.allowed_actions (ADR-0224, REQ-1312): every answer about one mutable resource lists what the caller may do with it next, as entries of
// {action, allowed, reason_code}. A screen hides or greys a button from it and does not have to guess. The reason is one of the codes of
// /v1/catalog/reason-codes: forbidden.role (the role or the ability lacks), forbidden.scope (the grants do not reach the resource), conflict.state (the state
// of the resource does not allow it). The list is a hint: the call itself judges again, so a stale hint never grants anything.

// hint builds one entry from a refusal (empty reason means allowed) and the state of the resource: a refused caller gets the reason of the refusal first,
// and a caller that may act gets conflict.state when the state does not allow it.
func hint(action, refusal string, stateAllows bool) allowedAction {
	e := allowedAction{Action: action, Allowed: refusal == "" && stateAllows}
	switch {
	case refusal != "":
		e.ReasonCode = &refusal
	case !stateAllows:
		reason := access.ReasonConflictState
		e.ReasonCode = &reason
	}
	return e
}

// abilityHint is the entry of an action that needs an ability of the role table over a target.
func (c *call) abilityHint(action string, ability access.Ability, kind, id string, stateAllows bool) allowedAction {
	d := c.s.authz.Decide(c.subject, ability, access.Target{Kind: kind, ID: id})
	refusal := ""
	if !d.Allowed {
		refusal = d.ReasonCode
	}
	return hint(action, refusal, stateAllows)
}

// roleHint is the entry of an action that a route opens to a list of roles.
func (c *call) roleHint(action string, roles []string, stateAllows bool) allowedAction {
	refusal := ""
	if c.s.gate.Authorize(c.subject, roles) != nil {
		refusal = access.ReasonForbiddenRole
	}
	return hint(action, refusal, stateAllows)
}

// actionsMeta is the meta of an answer with the actions the caller may take next.
func actionsMeta(list ...allowedAction) map[string]any {
	if list == nil {
		list = []allowedAction{}
	}
	return map[string]any{"allowed_actions": list}
}

// proposalActions lists what the caller may do with a proposal and its branch (rest-api.md section 4). The approval entry judges the role and the state;
// the scope of the approver and the risk of the change are judged by the approval itself, which says why it refuses.
func (c *call) proposalActions(ch *DefinitionChanges, p definitions.Proposal, rep *definitions.ConflictReport) map[string]any {
	open := p.State != definitions.ProposalMerged && p.State != definitions.ProposalClosed
	b, author := c.branchOf(ch, p)
	review := c.roleHint("request_review", changeEditor, p.State == definitions.ProposalDraft && len(b.Entries) > 0)
	approve := hint("approve", c.approveRefusal(p), p.State == definitions.ProposalInReview && !approvedBy(p, c.subject.ID))
	reject := hint("reject", c.approveRefusal(p), p.State == definitions.ProposalInReview || p.State == definitions.ProposalApproved)
	merge := c.roleHint("merge", mergers, p.State == definitions.ProposalApproved && rep != nil && len(blockersOf(p, *rep)) == 0)
	closeRefusal := ""
	if !c.isAdmin() && (!author || c.s.gate.Authorize(c.subject, changeEditor) != nil) {
		closeRefusal = access.ReasonForbiddenRole
	}
	closeIt := hint("close", closeRefusal, open)
	rationale := c.roleHint("record_rationale", changeEditor, open)
	edit := c.roleHint("edit", changeEditor, open && b.State == definitions.BranchOpen)
	return actionsMeta(edit, review, approve, reject, merge, closeIt, rationale)
}

// approveRefusal is the refusal of the role to approve a proposal: the route is open to the approver roles, and an emergency revert to every editor.
func (c *call) approveRefusal(p definitions.Proposal) string {
	if c.subject.HoldsAny(access.RoleApprover, access.RoleModelSteward) || (p.Emergency != "" && c.s.gate.Authorize(c.subject, approvers) == nil) {
		return ""
	}
	return access.ReasonForbiddenRole
}

// approvedBy tells whether the subject approved this content of the proposal already.
func approvedBy(p definitions.Proposal, id string) bool {
	for _, a := range p.Approvals {
		if a.By.ID == id && a.ContentHash == p.ContentHash {
			return true
		}
	}
	return false
}

// conflictsOf is the conflict report of an open proposal, or nil when it is over or the report cannot be made: the merge entry then says no.
func (c *call) conflictsOf(ch *DefinitionChanges, p definitions.Proposal) *definitions.ConflictReport {
	if p.State == definitions.ProposalMerged || p.State == definitions.ProposalClosed {
		return nil
	}
	rep, err := ch.Svc.Conflicts(c.r.Context(), p.BranchID, ch.Check)
	if err != nil {
		return nil
	}
	return &rep
}

// branchOf is the branch of a proposal and whether the caller wrote it; a branch that cannot be read is empty, so that no action that needs it is offered.
func (c *call) branchOf(ch *DefinitionChanges, p definitions.Proposal) (definitions.Branch, bool) {
	b, err := ch.Svc.Branch(c.r.Context(), p.BranchID)
	if err != nil {
		return definitions.Branch{}, false
	}
	for _, a := range b.Authors {
		if a.ID == c.subject.ID {
			return b, true
		}
	}
	return b, false
}
