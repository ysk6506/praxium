package httpapi

import (
	"errors"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// approverScopes are the scopes the caller approves in, from the grants of the approver role (ADR-0194 6): nil is the whole scope (no grant of that
// role, or a whole one), a list is what the active grants name, which may be empty. A server with no grants gives every approver the whole scope.
func (c *call) approverScopes() ([]definitions.ScopeRef, error) {
	if c.s.grants == nil {
		return nil, nil
	}
	grants, err := c.s.grants.GrantsOf(c.r.Context(), c.subject.ID)
	if err != nil {
		return nil, err
	}
	members, whole := access.StandingOf(grants, c.subject.Roles, c.s.clock.Now()).ApproverScopes()
	if whole || members == nil {
		return nil, nil
	}
	out := make([]definitions.ScopeRef, 0, len(members))
	for _, m := range members {
		out = append(out, definitions.ScopeRef{Kind: m.Kind, ID: m.ID})
	}
	return out, nil
}

// recordRefusedApproval puts a refused approval into the audit record: which proposal, why and for which items, and no content (ADR-0194 8).
func (c *call) recordRefusedApproval(proposalID string, err error) {
	c.recordRefusal(access.ActionApprovalRefused, proposalID, err)
}

// recordRefusal puts the refusal of a step of a reviewer into the audit record under the action of the step.
func (c *call) recordRefusal(action, proposalID string, err error) {
	var refused *definitions.ApprovalError
	if errors.As(err, &refused) {
		c.record(action, access.OutcomeDenied, []any{"proposal_id", proposalID, "reason", refused.Reason, "items", refused.Items})
	}
}
