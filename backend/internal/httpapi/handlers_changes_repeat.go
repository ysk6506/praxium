package httpapi

import (
	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// repeatedProposal is the answer of a request for review of a draft whose changes the caller has in review already: the proposal that holds them.
type repeatedProposal struct{ definitions.Proposal }

// reviewOnce takes the draft to review, unless the caller has open a proposal with the very same changes: then the draft is closed and that proposal is the answer, so
// that a push that is sent again does not open a second one (ADR-0252).
func (c *call) reviewOnce(ch *DefinitionChanges, id string, actor definitions.Actor) (any, error) {
	ctx := c.r.Context()
	draft, err := ch.Svc.Proposal(ctx, id)
	if err != nil {
		return nil, err
	}
	if draft.State == definitions.ProposalDraft {
		twin, found, err := ch.Svc.OpenTwin(ctx, draft)
		if err != nil {
			return nil, err
		}
		if found {
			if _, err := ch.Svc.Close(ctx, id, actor, definitions.CloseAbandoned); err != nil {
				return nil, err
			}
			return repeatedProposal{twin}, nil
		}
	}
	return ch.Svc.RequestReview(ctx, id, actor)
}

// answerStep says the answer of a step: a proposal as its view with the risk and what the caller may do next, anything else as it is.
func (c *call) answerStep(ch *DefinitionChanges, out any) {
	var meta map[string]any
	repeated := false
	if r, is := out.(repeatedProposal); is {
		out, repeated = r.Proposal, true
	}
	if p, isProposal := out.(definitions.Proposal); isProposal {
		view := proposalView(p)
		if !c.enrichProposal(ch, p, view) {
			return
		}
		if repeated {
			view["already_proposed"] = true
		}
		out = view
		meta = c.proposalActions(ch, p, c.conflictsOf(ch, p))
	}
	c.ok(out, meta)
}
