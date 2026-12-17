package httpapi

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The steps of a proposal that judge who may take them: approve, close and merge (ADR-0175, ADR-0187). proposalStep, which they share,
// is in handlers_changes.go.

// approvalFailed answers the refusal of an approval or of a merge for the approvals it holds.
func (c *call) approvalFailed(err error, approval *definitions.ApprovalError) {
	switch approval.Reason {
	case definitions.RefusedNeed:
		c.fail("blocked.proposal", map[string]any{"blockers": []string{"approvals_missing"}, "message": kgread.PlainMessage(err)})
	case definitions.RefusedDuplicate:
		c.fail("conflict.state_not_allowed", map[string]any{"reason": approval.Reason, "message": kgread.PlainMessage(err)})
	default:
		code := map[string]string{definitions.RefusedSelf: "permission.self_approval", definitions.RefusedOutOfScope: "permission.not_in_scope"}[approval.Reason]
		if code == "" {
			code = "permission.role_missing"
		}
		c.fail(code, c.approvalRefusedParams(approval, err))
	}
}

// approvalRefusedParams are the params of a refusal of an approval for who approves: the reason and the items, and, as every refusal for a role says, the roles the caller holds,
// the roles that may do what it asked, and a sentence. The roles are the ones the rule of who approves names (approverRolesFor), the organization standard being the
// model steward's alone.
func (c *call) approvalRefusedParams(approval *definitions.ApprovalError, err error) map[string]any {
	required, ability := approverRoleNames(), access.AbilityApprove
	if approval.Reason == definitions.RefusedOrgStandard {
		required, ability = rolesOf(access.AbilityApproveOrgTypes), access.AbilityApproveOrgTypes
	}
	params := c.deniedParams(ability, required, "", "approve this proposal")
	params["reason"], params["items"] = approval.Reason, nonNilStrings(approval.Items)
	params["message"] = kgread.PlainMessage(err)
	if approval.Reason == definitions.RefusedSelf {
		params["message"] = kgread.PlainMessage(err) + "; another person who holds the role " + strings.Join(required, " or ") + " approves it"
	}
	return params
}

type proposalBody struct {
	ContentHash string `json:"content_hash"`
	CloseReason string `json:"close_reason"`
	// Reason is why a reviewer rejects the proposal (:reject).
	Reason string `json:"reason"`
	actorFields
}

func (c *call) approveProposal() {
	c.proposalStep("approve", "definition_approved", func(ch *DefinitionChanges, id string, actor definitions.Actor, body *proposalBody) (any, error) {
		return c.approveStep(ch, id, actor, body.ContentHash)
	})
}

// approveStep is the approval of a proposal by the caller, under the policy of the server and the grants of the caller: the risk it has now says how many
// approvals it needs. A route that makes a change in one call (ADR-0208) takes the same step, so a change that way is approved as any other.
func (c *call) approveStep(ch *DefinitionChanges, id string, actor definitions.Actor, contentHash string) (any, error) {
	pol := definitions.Policy{SoloApproval: c.s.soloApproval, Belongs: ch.Belongs,
		HoldsOrgStandard:    c.holdsOrgStandard(),
		SensitivityApprover: c.subject.Holds(access.RoleAdmin), EmergencyApprover: c.subject.Holds(access.RoleAdmin), Roles: c.rolesOfApprover()}
	before, err := ch.Svc.Proposal(c.r.Context(), id)
	if err != nil {
		return nil, err
	}
	if !c.holdsAnyOf(approverRoleNames()) && before.Emergency == "" {
		return nil, &roleMissing{ability: access.AbilityApprove, required: approverRoleNames()}
	}
	if ans, has, ok := c.dryRun(ch, before, false); !ok {
		return nil, errAnswered
	} else if has {
		pol.Need = ans.DryRun.Risk.Need
		if !c.migrationGate(ch, before, ans) {
			return nil, errAnswered
		}
	}
	if !c.duplicateApprovalOK(ch, before) {
		return nil, errAnswered
	}
	if pol.ApproverScopes, err = c.approverScopes(); err != nil {
		return nil, err
	}
	p, err := ch.Svc.Approve(c.r.Context(), definitions.ApproveInput{ProposalID: id, ContentHash: contentHash, Actor: actor, Policy: pol})
	if err == nil {
		c.s.kickQueue()
	}
	if err == nil && len(p.Approvals) > 0 {
		last := p.Approvals[len(p.Approvals)-1]
		c.audit("definition_approval_marks", "proposal_id", id, "solo", last.Solo, "emergency", last.Emergency, "roles", strings.Join(last.Roles, ","))
	}
	c.recordRefusedApproval(id, err)
	return p, err
}

// errAnswered is what a step returns after it answered the call itself.
var errAnswered = errors.New("answered")

// roleMissing is the refusal of a role that holds the route but not this proposal: what the step needs (the ability and the roles that hold it) says what is missing.
type roleMissing struct {
	ability  access.Ability
	required []string
	reason   string // what the step asks when no ability says it: who may do it
}

func (*roleMissing) Error() string { return "the role does not approve this proposal" }

// roleMissingParams are the params of the refusal of a role that holds the route but not this proposal: what the step needs and what the caller holds, so that a caller who is
// refused knows what to ask for. An admin who is refused an approval is told that the role admin does not approve (ADR-0252).
func (c *call) roleMissingParams(rm *roleMissing, verb string) map[string]any {
	if rm.ability == "" {
		reason := rm.reason
		if reason == "" {
			reason = "this proposal is not yours to " + verb
		}
		return c.deniedParams("", rm.required, reason, verb+" a proposal")
	}
	return c.deniedParams(rm.ability, rm.required, "this proposal is not yours to "+verb, verb+" a proposal")
}

// heldRoles are the roles of the caller, as names.
func (c *call) heldRoles() []string {
	held := make([]string, 0, len(c.subject.Roles))
	for _, r := range c.subject.Roles {
		held = append(held, string(r))
	}
	return held
}

// holdsAnyOf says whether the caller holds one of the roles.
func (c *call) holdsAnyOf(roles []string) bool {
	return slices.ContainsFunc(roles, func(r string) bool { return c.subject.Holds(access.Role(r)) })
}

// deniedParams is the one answer of a refusal for a role (permission.role_missing, and the refusals of an approval): the roles the caller holds, the roles of which one may do
// what it asked and the ability they hold, and a sentence. A route that refuses for its roles and a step that refuses for the proposal say it with this function, so that a
// caller is told the same things whichever of the two refused it.
func (c *call) deniedParams(ability access.Ability, required []string, reason, action string) map[string]any {
	held := c.heldRoles()
	params := map[string]any{"held_roles": held, "required": nonNilStrings(required)}
	if reason != "" {
		params["reason"] = reason
	}
	if ability != "" {
		params["ability"] = string(ability)
	}
	holds := "no role"
	if len(held) > 0 {
		holds = strings.Join(held, ", ")
	}
	msg := "to " + action + " a person needs one of the roles " + strings.Join(required, " or ")
	if ability == "" && reason != "" {
		msg = reason
	}
	if ability != "" {
		msg = "to " + action + " a person needs the ability " + string(ability) + ", which comes with " + roleWords(required)
	}
	msg += "; this caller holds " + holds
	if ability == access.AbilityApprove && c.subject.Holds(access.RoleAdmin) {
		msg += "; the role admin does not approve by itself: an admin grants the role approver to the one who approves (POST /v1/grants), and an approval that a proposal of a high risk asks of an admin is given by someone who holds both"
	}
	params["message"] = msg
	return params
}

// roleWords says which roles an ability comes with: "the role operator", "the roles approver and model_steward".
func roleWords(roles []string) string {
	if len(roles) == 1 {
		return "the role " + roles[0]
	}
	return "each of the roles " + strings.Join(roles, " and ")
}

// failRole answers a call that lacks the ability a route asks of its caller with permission.role_missing, as every refusal for a role says it: the roles it holds, the
// roles that hold the ability, the ability and a sentence. extra is what else the route knows of the refusal (the item of a batch).
func (c *call) failRole(ability access.Ability, action string, extra map[string]any) {
	params := c.deniedParams(ability, rolesOf(ability), "", action)
	maps.Copy(params, extra)
	c.fail("permission.role_missing", params)
}

func (c *call) closeProposal() {
	c.proposalStep("close", "definition_proposal_closed", func(ch *DefinitionChanges, id string, actor definitions.Actor, body *proposalBody) (any, error) {
		if !c.isAdmin() {
			b, err := c.authorOf(ch, id, actor)
			if err != nil || !b {
				return nil, errors.Join(err, &roleMissing{required: []string{string(access.RoleAdmin)}, reason: "a proposal is closed by the person who wrote it or by an admin"})
			}
		}
		return ch.Svc.Close(c.r.Context(), id, actor, definitions.CloseReason(body.CloseReason))
	})
}

// authorOf tells whether the actor wrote the branch of a proposal.
func (c *call) authorOf(ch *DefinitionChanges, proposalID string, actor definitions.Actor) (bool, error) {
	p, err := ch.Svc.Proposal(c.r.Context(), proposalID)
	if err != nil {
		return false, err
	}
	b, err := ch.Svc.Branch(c.r.Context(), p.BranchID)
	if err != nil {
		return false, err
	}
	for _, a := range b.Authors {
		if a.ID == actor.ID {
			return true, nil
		}
	}
	return false, nil
}

func (c *call) mergeProposal() {
	c.proposalStep("merge", "definition_merged", func(ch *DefinitionChanges, id string, actor definitions.Actor, _ *proposalBody) (any, error) {
		if !actor.IsPerson() {
			return nil, &roleMissing{reason: "a proposal is merged by a person, not by a service account or an agent on its own"}
		}
		in := definitions.MergeInput{ProposalID: id, Actor: actor, Check: ch.Check, Solo: c.s.soloApproval}
		if ch.Baseline != nil {
			in.Baseline = ch.Baseline()
		}
		grade := ""
		if before, err := ch.Svc.Proposal(c.r.Context(), id); err == nil && before.Emergency == "" {
			// the risk is computed again at the merge: the main line may have moved since the approval
			if ans, has, ok := c.dryRun(ch, before, false); !ok {
				return nil, errAnswered
			} else if has {
				need := ans.DryRun.Risk.Need
				in.Need = &need
				grade = string(ans.DryRun.Risk.Grade)
				if !c.migrationGate(ch, before, ans) {
					return nil, errAnswered
				}
			}
			waits, err := ch.Svc.NextInQueue(c.r.Context(), id)
			if err == nil && len(waits) > 0 {
				c.fail("blocked.proposal", map[string]any{"blockers": []string{"queue_order"}, "waits_for": waits,
					"message": "an earlier proposal of the queue is merged or closed first (see waits_for)"})
				return nil, errAnswered
			}
		}
		res, err := ch.Svc.Merge(c.r.Context(), in)
		if err != nil {
			return nil, err
		}
		c.noteMerged(ch, res, grade)
		return map[string]any{"proposal": proposalView(res.Proposal), "set_no": res.Set.No, "set_hash": res.Set.Hash, "changed": res.Changed}, nil
	})
}

// noteMerged tells the hook after a merge of the grade the proposal had, so that the first run of what it reaches waits for its review. A hook that fails
// leaves the merge as it is and is logged; the hold is then the work of whoever reads the log, as any step that follows a merge is.
func (c *call) noteMerged(ch *DefinitionChanges, res definitions.MergeResult, grade string) {
	c.s.noteMerged(c.r.Context(), ch, res, grade, c.trace)
}

func (s *Server) noteMerged(ctx context.Context, ch *DefinitionChanges, res definitions.MergeResult, grade, trace string) {
	if ch.Merged == nil || !res.Changed {
		return
	}
	p, err := ch.Svc.Proposal(ctx, res.Proposal.ID)
	if err != nil {
		return
	}
	b, err := ch.Svc.Branch(ctx, p.BranchID)
	if err != nil {
		return
	}
	if err := ch.Merged(ctx, MergedProposal{Proposal: res.Proposal, Set: res.Set, Grade: grade, Entries: b.Entries}); err != nil {
		s.log.Error("the first apply of a merged set could not be held", "proposal", res.Proposal.ID, "error", err.Error(), "trace_id", trace)
	}
}
