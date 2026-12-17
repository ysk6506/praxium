package httpapi

import (
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// The rejection of a proposal by a reviewer (ADR-0225, REQ-1320): POST /v1/proposals/{id}:reject sends back a proposal that is in review or approved. It is the
// counterpart of an approval and is judged by the same people and the same scope, and it needs a reason, which the authors read in the proposal (close_note). The
// proposal is closed with the reason rejected, as :close with that reason does, but :close is the author's and an admin's; the reviewer who may not close may reject.

func (c *call) rejectProposal() {
	c.proposalStep("reject", access.ActionRejectProposal, func(ch *DefinitionChanges, id string, actor definitions.Actor, body *proposalBody) (any, error) {
		reason := strings.TrimSpace(body.Reason)
		switch {
		case reason == "":
			c.fail("invalid_input.field_required", map[string]any{"field": "reason"}, field("/reason", "invalid_input.field_required", map[string]any{}))
			return nil, errAnswered
		case len([]rune(reason)) > definitions.MaxRejectNote:
			c.fail("invalid_input.field", nil, field("/reason", "invalid_input.field_format", map[string]any{"expected": "at most 2000 characters"}))
			return nil, errAnswered
		}
		before, err := ch.Svc.Proposal(c.r.Context(), id)
		if err != nil {
			return nil, err
		}
		if !c.subject.HoldsAny(access.RoleApprover, access.RoleModelSteward) && before.Emergency == "" {
			return nil, &roleMissing{ability: access.AbilityApprove, required: approverRoleNames()}
		}
		pol := definitions.Policy{SoloApproval: c.s.soloApproval, Belongs: ch.Belongs, EmergencyApprover: c.subject.Holds(access.RoleAdmin)}
		if pol.ApproverScopes, err = c.approverScopes(); err != nil {
			return nil, err
		}
		p, err := ch.Svc.Reject(c.r.Context(), definitions.RejectInput{ProposalID: id, ContentHash: body.ContentHash, Reason: reason, Actor: actor, Policy: pol})
		c.recordRefusal(access.ActionRejectionRefused, id, err)
		if err == nil {
			c.s.kickQueue()
		}
		return p, err
	})
}
