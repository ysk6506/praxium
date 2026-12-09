package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The routes that change the definitions (ADR-0175): a branch with its proposal is opened, edited, put in review,
// approved and merged, and an earlier set is restored as a new change. They are the transport of the definitions
// service; the rules (stale branches, conflicts, who may approve, the impact of a revert) are kept there and in the
// hooks the composition root gives. A screen calls the same routes.

// DefinitionChanges is what the routes need of the definitions of the server. A server with no Svc answers
// server.unavailable on these routes.
type DefinitionChanges struct {
	Svc *definitions.Service
	// Check judges the whole set a merge would make (the check of ingestion and the model); nil judges nothing.
	Check definitions.CheckFunc
	// Belongs says what an item belongs to, for the scope of an approval (REQ-163); nil keeps no scope rule.
	Belongs func(definitions.BranchEntry) definitions.Belonging
	// Impact finds what a revert would break (REQ-129); nil finds nothing.
	Impact definitions.ImpactFunc
	// Adjust is the caller's say over the items of a restore.
	Adjust definitions.AdjustFunc
	// Baseline is the hash of what stands outside the items for a new set; nil keeps the one of the head.
	Baseline func() string
	// Assess computes the risk of the entries of a branch on the main line (REQ-220); nil leaves proposals ungraded.
	Assess func(ctx context.Context, entries []definitions.BranchEntry) (proposalcheck.Risk, error)
}

var (
	changeEditor = []string{string(access.RoleEditor), string(access.RoleAdmin)}
	approvers    = []string{string(access.RoleApprover), string(access.RoleModelSteward), string(access.RoleAdmin)}
	mergers      = []string{string(access.RoleEditor), string(access.RoleApprover), string(access.RoleAdmin)}
)

func changeRoutes() []routeSpec {
	action := func(path, wild string, roles []string, h func(*call)) routeSpec {
		return routeSpec{method: "POST", path: path, roles: roles, handle: h, mux: path[:strings.LastIndex(path, "/")] + "/{" + wild + "}"}
	}
	return []routeSpec{
		get("/v1/branches", reader, (*call).listBranches),
		post("/v1/branches", editors, (*call).openBranch),
		get("/v1/branches/{branch_id}", reader, (*call).getBranch),
		{method: "POST", path: "/v1/branches/{branch_id}/items:batch", roles: editors, handle: (*call).editBranch, mux: "/v1/branches/{branch_id}/{branch_sub}"},
		get("/v1/branches/{branch_id}/conflicts", reader, (*call).branchConflicts),
		get("/v1/proposals", reader, (*call).listProposals),
		get("/v1/proposals/{proposal_id}", reader, (*call).getProposal),
		action("/v1/proposals/{proposal_id}:request-review", "proposal_action", changeEditor, (*call).requestReview),
		action("/v1/proposals/{proposal_id}:approve", "proposal_action", approvers, (*call).approveProposal),
		action("/v1/proposals/{proposal_id}:close", "proposal_action", changeEditor, (*call).closeProposal),
		action("/v1/proposals/{proposal_id}:merge", "proposal_action", mergers, (*call).mergeProposal),
		action("/v1/proposals/{proposal_id}:record-rationale", "proposal_action", changeEditor, (*call).recordRationale),
		action("/v1/proposals/{proposal_id}:dry-run", "proposal_action", mergers, (*call).proposalDryRun),
		get("/v1/merge-queue", reader, (*call).mergeQueue),
		get("/v1/merge-policies", reader, (*call).mergePolicies),
		post("/v1/definition-sets/{set_no}/restores", changeEditor, (*call).restoreSet),
	}
}

// proposal actions share one wildcard; the verb says which handler answers.
func (c *call) proposalAction(verb string) (string, bool) { return c.actionID("proposal_action", verb) }

// DefinitionChangesSource gives the definitions for one request: a read (write false) or a change, which may hold the
// store while it runs; release lets go of it. The composition root decides where the definitions live.
type DefinitionChangesSource interface {
	Open(ctx context.Context, write bool) (changes *DefinitionChanges, release func(), err error)
}

// StaticChanges is a source over one service that is always open (the memory store of a development server).
func StaticChanges(ch *DefinitionChanges) DefinitionChangesSource { return staticChanges{ch} }

type staticChanges struct{ ch *DefinitionChanges }

func (s staticChanges) Open(context.Context, bool) (*DefinitionChanges, func(), error) {
	return s.ch, func() {}, nil
}

// changes opens the definitions for the call, or answers that the server has none or cannot open them now.
func (c *call) changes() (*DefinitionChanges, bool) {
	if c.s.changes == nil {
		c.fail("server.unavailable", map[string]any{"reason": "definition_changes_not_served"})
		return nil, false
	}
	ch, release, err := c.s.changes.Open(c.r.Context(), c.r.Method != http.MethodGet)
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			c.notFound("resource", c.r.URL.Path)
			return nil, false
		}
		c.s.log.Warn("the definitions could not be opened", slog.String("error", err.Error()), slog.String("trace_id", c.trace))
		c.fail("server.unavailable", map[string]any{"reason": "definitions_not_available", "message": kgread.PlainMessage(err)})
		return nil, false
	}
	c.release = release
	return ch, true
}

// changeActor is who acts, as the definitions record it: a person, or an agent (a system account) with the run and
// the person it acts for. A person does not state a run or a delegator.
func (c *call) changeActor(onBehalfOf, runID string) (definitions.Actor, bool) {
	a := definitions.Actor{ID: c.subject.ID, Kind: definitions.ActorPerson}
	if c.subject.Kind == access.SubjectSystemAccount {
		a.Kind, a.OnBehalfOf, a.RunID = definitions.ActorAgent, onBehalfOf, runID
		return a, true
	}
	if onBehalfOf != "" || runID != "" {
		c.fail("invalid_input.field", map[string]any{"message": "only an agent states the run and the person it acts for"})
		return a, false
	}
	return a, true
}

type actorFields struct {
	OnBehalfOf string `json:"on_behalf_of"`
	AgentRunID string `json:"agent_run_id"`
}

// changesFailed answers an error of the definitions service as a problem.
func (c *call) changesFailed(err error) {
	var (
		stale    *definitions.StaleError
		conflict *definitions.ConflictError
		checked  *definitions.CheckFailedError
		impact   *definitions.ImpactBlockedError
		approval *definitions.ApprovalError
	)
	switch {
	case errors.As(err, &stale):
		c.fail("stale.branch_behind_trunk", map[string]any{"base_set_no": stale.BaseSetNo, "head_set_no": stale.HeadSetNo, "items": stale.Items})
	case errors.As(err, &conflict):
		c.fail("blocked.proposal", map[string]any{"blockers": []string{"conflicts"}, "conflicts": conflictViews(conflict.Conflicts)})
	case errors.As(err, &checked):
		problems := make([]map[string]any, len(checked.Problems))
		for i, p := range checked.Problems {
			problems[i] = map[string]any{"item_id": textOrNil(p.ItemID), "code": p.Code, "message": p.Message}
		}
		c.fail("blocked.proposal", map[string]any{"blockers": []string{"check_failed"}, "problems": problems})
	case errors.As(err, &impact):
		c.fail("blocked.proposal", map[string]any{"blockers": []string{"impact"}, "impacts": impactViews(impact.Impacts)})
	case c.limitFailed(err):
	case errors.As(err, &approval) && approval.Reason == definitions.RefusedNeed:
		c.fail("blocked.proposal", map[string]any{"blockers": []string{"approvals_missing"}, "message": kgread.PlainMessage(err)})
	case errors.As(err, &approval) && approval.Reason == definitions.RefusedDuplicate:
		c.fail("conflict.state_not_allowed", map[string]any{"reason": approval.Reason, "message": kgread.PlainMessage(err)})
	case errors.As(err, &approval):
		code := map[string]string{definitions.RefusedSelf: "permission.self_approval", definitions.RefusedOutOfScope: "permission.not_in_scope"}[approval.Reason]
		if code == "" {
			code = "permission.role_missing"
		}
		c.fail(code, map[string]any{"reason": approval.Reason, "items": approval.Items})
	default:
		c.changesFailedByCode(err)
	}
}

func (c *call) changesFailedByCode(err error) {
	switch kernel.CodeOf(err) {
	case kernel.CodeInvalidValue:
		c.fail("invalid_input.field", map[string]any{"message": kgread.PlainMessage(err)})
	case kernel.CodeNotFound:
		c.notFound("resource", c.r.URL.Path)
	case kernel.CodeConflict:
		c.fail("conflict.state_not_allowed", map[string]any{"message": kgread.PlainMessage(err)})
	default:
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			c.fail("server.unavailable", map[string]any{"reason": "the call did not end in time"})
			return
		}
		c.s.log.Error("the definitions could not be changed", slog.String("error", err.Error()), slog.String("trace_id", c.trace))
		c.fail("server.internal", nil)
	}
}

// ---- reads ----

func (c *call) listBranches() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	list, err := ch.Svc.Branches(c.r.Context())
	if err != nil {
		c.changesFailed(err)
		return
	}
	d := &listDef{filters: map[string][]string{"state": opsEqIn}, sorts: []string{"created_at"}, defSort: []string{"-created_at"}}
	for _, b := range list {
		d.rows = append(d.rows, row{id: b.ID, out: branchView(b, false), vals: map[string]any{"state": string(b.State), "created_at": stamp(b.CreatedAt)}})
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.serveList(finishFields(d, branchFields...), "definitions", "", nil)
}

func (c *call) getBranch() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	b, err := ch.Svc.Branch(c.r.Context(), c.r.PathValue("branch_id"))
	if err != nil {
		c.changesFailed(err)
		return
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(branchView(b, true), nil)
}

func (c *call) branchConflicts() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	rep, err := ch.Svc.Conflicts(c.r.Context(), c.r.PathValue("branch_id"), ch.Check)
	if err != nil {
		c.changesFailed(err)
		return
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(conflictReportView(rep), nil)
}

func (c *call) listProposals() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	list, err := ch.Svc.Proposals(c.r.Context())
	if err != nil {
		c.changesFailed(err)
		return
	}
	d := &listDef{filters: map[string][]string{"state": opsEqIn}, sorts: []string{"created_at"}, defSort: []string{"-created_at"}}
	for _, p := range list {
		d.rows = append(d.rows, row{id: p.ID, out: proposalView(p), vals: map[string]any{"state": string(p.State), "created_at": stamp(p.CreatedAt)}})
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.serveList(finishFields(d, proposalFields...), "definitions", "", nil)
}

func (c *call) getProposal() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	p, err := ch.Svc.Proposal(c.r.Context(), c.r.PathValue("proposal_id"))
	if err != nil {
		c.changesFailed(err)
		return
	}
	view := proposalView(p)
	view["blockers"] = []string{}
	if !c.enrichProposal(ch, p, view) {
		return
	}
	if p.State != definitions.ProposalMerged && p.State != definitions.ProposalClosed {
		rep, err := ch.Svc.Conflicts(c.r.Context(), p.BranchID, ch.Check)
		if err != nil {
			c.changesFailed(err)
			return
		}
		view["blockers"] = blockersOf(p, rep)
		view["conflicts"] = conflictViews(rep.Conflicts)
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(view, nil)
}

// ---- writes ----

type openBranchBody struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Origin  string `json:"origin"`
	actorFields
}

func (c *call) openBranch() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	var body openBranchBody
	if !c.readIdempotent(&body) {
		return
	}
	actor, ok := c.changeActor(body.OnBehalfOf, body.AgentRunID)
	if !ok {
		return
	}
	b, p, err := ch.Svc.CreateBranch(c.r.Context(), definitions.CreateBranchInput{Name: body.Name, Title: body.Title, Summary: body.Summary,
		Origin: definitions.Origin(body.Origin), Actor: actor})
	if err != nil {
		c.changesFailed(err)
		return
	}
	c.audit("definition_branch_opened", "branch_id", b.ID, "proposal_id", p.ID, "agent_run_id", actor.RunID, "on_behalf_of", actor.OnBehalfOf)
	c.created(map[string]any{"branch": branchView(b, true), "proposal": proposalView(p)})
}

type changeBody struct {
	ItemID        string          `json:"item_id"`
	Kind          string          `json:"kind"`
	Name          string          `json:"name"`
	SchemaVersion int             `json:"schema_version"`
	Body          json.RawMessage `json:"body"`
	Remove        bool            `json:"remove"`
}

type editBody struct {
	ExpectVersion int64        `json:"expect_version"`
	Changes       []changeBody `json:"changes"`
	actorFields
}

func (c *call) editBranch() {
	if c.r.PathValue("branch_sub") != "items:batch" {
		c.notFound("route", c.r.URL.Path)
		return
	}
	ch, ok := c.changes()
	if !ok {
		return
	}
	var body editBody
	if !c.readIdempotent(&body) {
		return
	}
	actor, ok := c.changeActor(body.OnBehalfOf, body.AgentRunID)
	if !ok {
		return
	}
	id := c.r.PathValue("branch_id")
	current, err := ch.Svc.Branch(c.r.Context(), id)
	if err != nil {
		c.changesFailed(err)
		return
	}
	if current.Version != body.ExpectVersion {
		c.fail("conflict.version_mismatch", map[string]any{"current_version": current.Version})
		return
	}
	changes := make([]definitions.Change, len(body.Changes))
	for i, ct := range body.Changes {
		changes[i] = definitions.Change{ItemID: ct.ItemID, Kind: ct.Kind, Name: ct.Name, SchemaVersion: ct.SchemaVersion, Body: []byte(ct.Body), Remove: ct.Remove}
	}
	b, p, err := ch.Svc.EditBranch(c.r.Context(), definitions.EditBranchInput{BranchID: id, ExpectVersion: body.ExpectVersion, Changes: changes, Actor: actor})
	if err != nil {
		c.changesFailed(err)
		return
	}
	c.audit("definition_branch_edited", "branch_id", b.ID, "proposal_id", p.ID, "changes", len(changes), "agent_run_id", actor.RunID, "on_behalf_of", actor.OnBehalfOf)
	c.ok(map[string]any{"branch": branchView(b, true), "proposal": proposalView(p)}, nil)
}

func (c *call) requestReview() {
	c.proposalStep("request-review", "definition_review_requested", func(ch *DefinitionChanges, id string, actor definitions.Actor, _ *proposalBody) (any, error) {
		if !c.subject.Holds(access.RoleEditor) {
			before, err := ch.Svc.Proposal(c.r.Context(), id) // an admin takes only an emergency revert to review
			if err != nil || before.Emergency == "" {
				return nil, errors.Join(err, &roleMissing{})
			}
		}
		return ch.Svc.RequestReview(c.r.Context(), id, actor)
	})
}

type proposalBody struct {
	ContentHash string `json:"content_hash"`
	CloseReason string `json:"close_reason"`
	actorFields
}

func (c *call) approveProposal() {
	c.proposalStep("approve", "definition_approved", func(ch *DefinitionChanges, id string, actor definitions.Actor, body *proposalBody) (any, error) {
		pol := definitions.Policy{SoloApproval: c.s.soloApproval, Belongs: ch.Belongs,
			HoldsOrgStandard:  c.subject.Holds(access.RoleModelSteward),
			EmergencyApprover: c.subject.Holds(access.RoleAdmin), Roles: c.rolesOfApprover()}
		before, err := ch.Svc.Proposal(c.r.Context(), id)
		if err != nil {
			return nil, err
		}
		if !c.subject.HoldsAny(access.RoleApprover, access.RoleModelSteward) && before.Emergency == "" {
			return nil, &roleMissing{}
		}
		if ans, has, ok := c.dryRun(ch, before, false); !ok {
			return nil, errAnswered
		} else if has {
			pol.Need = ans.DryRun.Risk.Need
		}
		p, err := ch.Svc.Approve(c.r.Context(), definitions.ApproveInput{ProposalID: id, ContentHash: body.ContentHash, Actor: actor, Policy: pol})
		if err == nil && len(p.Approvals) > 0 {
			last := p.Approvals[len(p.Approvals)-1]
			c.audit("definition_approval_marks", "proposal_id", id, "solo", last.Solo, "emergency", last.Emergency, "roles", strings.Join(last.Roles, ","))
		}
		return p, err
	})
}

// errAnswered is what a step returns after it answered the call itself.
var errAnswered = errors.New("answered")

// roleMissing is the refusal of a role that holds the route but not this proposal.
type roleMissing struct{}

func (*roleMissing) Error() string { return "the role does not approve this proposal" }

func (c *call) closeProposal() {
	c.proposalStep("close", "definition_proposal_closed", func(ch *DefinitionChanges, id string, actor definitions.Actor, body *proposalBody) (any, error) {
		if !c.isAdmin() {
			b, err := c.authorOf(ch, id, actor)
			if err != nil || !b {
				return nil, errors.Join(err, &roleMissing{})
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
			return nil, &roleMissing{}
		}
		in := definitions.MergeInput{ProposalID: id, Actor: actor, Check: ch.Check, Solo: c.s.soloApproval}
		if ch.Baseline != nil {
			in.Baseline = ch.Baseline()
		}
		if before, err := ch.Svc.Proposal(c.r.Context(), id); err == nil && before.Emergency == "" {
			// the risk is computed again at the merge: the main line may have moved since the approval
			if ans, has, ok := c.dryRun(ch, before, false); !ok {
				return nil, errAnswered
			} else if has {
				need := ans.DryRun.Risk.Need
				in.Need = &need
			}
			waits, err := ch.Svc.NextInQueue(c.r.Context(), id)
			if err == nil && len(waits) > 0 {
				c.fail("blocked.proposal", map[string]any{"blockers": []string{"queue_order"}, "waits_for": waits})
				return nil, errAnswered
			}
		}
		res, err := ch.Svc.Merge(c.r.Context(), in)
		if err != nil {
			return nil, err
		}
		return map[string]any{"proposal": proposalView(res.Proposal), "set_no": res.Set.No, "set_hash": res.Set.Hash, "changed": res.Changed}, nil
	})
}

// proposalStep is the shape the actions of a proposal share: the id of the verb, the body, the actor, the step, the
// audit line and the answer.
func (c *call) proposalStep(verb string, event string, step func(*DefinitionChanges, string, definitions.Actor, *proposalBody) (any, error)) {
	ch, ok := c.changes()
	if !ok {
		return
	}
	id, ok := c.proposalAction(verb)
	if !ok {
		return
	}
	var body proposalBody
	if !c.readIdempotent(&body) {
		return
	}
	actor, ok := c.changeActor(body.OnBehalfOf, body.AgentRunID)
	if !ok {
		return
	}
	out, err := step(ch, id, actor, &body)
	var rm *roleMissing
	switch {
	case errors.Is(err, errAnswered):
		return
	case errors.As(err, &rm):
		c.fail("permission.role_missing", map[string]any{"reason": "this proposal is not yours to " + verb})
		return
	case err != nil:
		c.changesFailed(err)
		return
	}
	c.audit(event, "proposal_id", id, "agent_run_id", actor.RunID, "on_behalf_of", actor.OnBehalfOf)
	if p, isProposal := out.(definitions.Proposal); isProposal {
		view := proposalView(p)
		if !c.enrichProposal(ch, p, view) {
			return
		}
		out = view
	}
	c.ok(out, nil)
}
