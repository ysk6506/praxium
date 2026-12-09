package httpapi

import (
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
