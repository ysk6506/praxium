package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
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

// blockersOf names what stops the merge of a proposal, in the words of the design.
func blockersOf(p definitions.Proposal, rep definitions.ConflictReport) []string {
	out := []string{}
	for _, cf := range rep.Conflicts {
		switch cf.Class {
		case definitions.ConflictResult:
			out = appendOnce(out, "check_failed")
		case definitions.ConflictSameItem:
			out = appendOnce(out, "stale")
		default:
			out = appendOnce(out, "conflicts")
		}
	}
	if p.State != definitions.ProposalApproved {
		out = append(out, "approvals_missing")
	}
	return out
}

func appendOnce(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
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
			EmergencyApprover: c.subject.Holds(access.RoleAdmin)}
		before, err := ch.Svc.Proposal(c.r.Context(), id)
		if err != nil {
			return nil, err
		}
		if !c.subject.HoldsAny(access.RoleApprover, access.RoleModelSteward) && before.Emergency == "" {
			return nil, &roleMissing{}
		}
		p, err := ch.Svc.Approve(c.r.Context(), definitions.ApproveInput{ProposalID: id, ContentHash: body.ContentHash, Actor: actor, Policy: pol})
		if err == nil && len(p.Approvals) > 0 {
			last := p.Approvals[len(p.Approvals)-1]
			c.audit("definition_approval_marks", "proposal_id", id, "solo", last.Solo, "emergency", last.Emergency)
		}
		return p, err
	})
}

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
		in := definitions.MergeInput{ProposalID: id, Actor: actor, Check: ch.Check}
		if ch.Baseline != nil {
			in.Baseline = ch.Baseline()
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
	case errors.As(err, &rm):
		c.fail("permission.role_missing", map[string]any{"reason": "this proposal is not yours to " + verb})
		return
	case err != nil:
		c.changesFailed(err)
		return
	}
	c.audit(event, "proposal_id", id, "agent_run_id", actor.RunID, "on_behalf_of", actor.OnBehalfOf)
	if p, isProposal := out.(definitions.Proposal); isProposal {
		out = proposalView(p)
	}
	c.ok(out, nil)
}

type restoreBody struct {
	Title           string `json:"title"`
	Summary         string `json:"summary"`
	DryRun          bool   `json:"dry_run"`
	EmergencyReason string `json:"emergency_reason"`
	actorFields
}

// restoreSet serves POST /v1/definition-sets/{set_no}/restores: the content of an earlier set comes back as a new
// proposal. What it would break blocks it and is shown; the admin may go ahead with an emergency reason.
func (c *call) restoreSet() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	no, err := strconv.ParseInt(c.r.PathValue("set_no"), 10, 64)
	if err != nil || no < 1 {
		c.notFound("definition set", c.r.PathValue("set_no"))
		return
	}
	var body restoreBody
	if !c.readIdempotent(&body) {
		return
	}
	actor, ok := c.changeActor(body.OnBehalfOf, body.AgentRunID)
	if !ok {
		return
	}
	emergency := strings.TrimSpace(body.EmergencyReason)
	if emergency != "" && !c.isAdmin() || emergency == "" && !c.subject.Holds(access.RoleEditor) && !body.DryRun {
		c.fail("permission.role_missing", map[string]any{"reason": "an emergency revert is the admin's; any other revert is the editor's"})
		return
	}
	res, err := ch.Svc.Revert(c.r.Context(), definitions.RevertInput{RestoreInput: definitions.RestoreInput{SetNo: no, Title: body.Title,
		Summary: body.Summary, Actor: actor, Adjust: ch.Adjust}, Impact: ch.Impact, Emergency: emergency, DryRun: body.DryRun})
	if err != nil {
		c.changesFailed(err)
		return
	}
	out := map[string]any{"restores_set_no": no, "dry_run": body.DryRun, "items": entryViews(res.Entries, false), "impacts": impactViews(res.Impacts),
		"branch": nil, "proposal": nil}
	if !body.DryRun {
		out["branch"], out["proposal"] = branchView(res.Branch, false), proposalView(res.Proposal)
		c.audit("definition_revert_opened", "proposal_id", res.Proposal.ID, "restores_set_no", no, "emergency", emergency != "", "impacts", len(res.Impacts))
		c.created(out)
		return
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.writeJSON(http.StatusOK, jsonMediaType, envelope{Data: out, Meta: map[string]any{"trace_id": c.trace}})
}

// ---- views ----

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

var branchFields = []string{"branch_id", "name", "state", "origin", "base_set_no", "content_hash", "authors", "proposal_id", "restores_set_no", "version", "created_at", "updated_at", "items"}
var proposalFields = []string{"proposal_id", "branch_id", "title", "summary", "state", "origin", "created_by", "content_hash", "approvals", "close_reason", "closed_by", "merged_set_no", "emergency_reason", "version", "created_at", "updated_at"}

func actorView(a definitions.Actor) map[string]any {
	kind := a.Kind
	if kind == "" {
		kind = definitions.ActorPerson
	}
	return map[string]any{"id": a.ID, "kind": kind, "on_behalf_of": textOrNil(a.OnBehalfOf), "agent_run_id": textOrNil(a.RunID)}
}

func entryViews(entries []definitions.BranchEntry, withBody bool) []map[string]any {
	out := make([]map[string]any, len(entries))
	for i, e := range entries {
		v := map[string]any{"item_id": e.ItemID, "op": string(e.Op), "kind": textOrNil(e.Kind), "name": textOrNil(e.Name), "schema_version": e.SchemaVersion,
			"content_hash": textOrNil(e.ContentHash), "base_content_hash": textOrNil(e.BaseHash)}
		if withBody {
			v["body"] = json.RawMessage(e.Body)
		}
		out[i] = v
	}
	return out
}

func branchView(b definitions.Branch, withBody bool) map[string]any {
	authors := make([]map[string]any, len(b.Authors))
	for i, a := range b.Authors {
		authors[i] = actorView(a)
	}
	v := map[string]any{"branch_id": b.ID, "name": b.Name, "state": string(b.State), "origin": string(b.Origin), "base_set_no": b.BaseSetNo,
		"content_hash": b.ContentHash, "authors": authors, "proposal_id": b.ProposalID, "version": b.Version,
		"restores_set_no": nil, "created_at": stamp(b.CreatedAt), "updated_at": stamp(b.UpdatedAt), "items": entryViews(b.Entries, withBody)}
	if b.RestoresSetNo != 0 {
		v["restores_set_no"] = b.RestoresSetNo
	}
	return v
}

func proposalView(p definitions.Proposal) map[string]any {
	approvals := make([]map[string]any, len(p.Approvals))
	for i, a := range p.Approvals {
		approvals[i] = map[string]any{"by": actorView(a.By), "content_hash": a.ContentHash, "at": stamp(a.At), "solo": a.Solo, "emergency": a.Emergency}
	}
	v := map[string]any{"proposal_id": p.ID, "branch_id": p.BranchID, "title": p.Title, "summary": textOrNil(p.Summary), "state": string(p.State),
		"origin": string(p.Origin), "created_by": actorView(p.CreatedBy), "content_hash": p.ContentHash, "approvals": approvals,
		"close_reason": textOrNil(string(p.CloseReason)), "closed_by": textOrNil(p.ClosedBy), "merged_set_no": nil, "emergency_reason": textOrNil(p.Emergency),
		"version": p.Version, "created_at": stamp(p.CreatedAt), "updated_at": stamp(p.UpdatedAt)}
	if p.MergedSetNo != 0 {
		v["merged_set_no"] = p.MergedSetNo
	}
	return v
}

func conflictViews(list []definitions.Conflict) []map[string]any {
	out := make([]map[string]any, len(list))
	for i, cf := range list {
		out[i] = map[string]any{"class": string(cf.Class), "item_id": textOrNil(cf.ItemID), "code": cf.Code, "message": cf.Message}
	}
	return out
}

func conflictReportView(r definitions.ConflictReport) map[string]any {
	return map[string]any{"base_set_no": r.BaseSetNo, "head_set_no": r.HeadSetNo, "clear": r.Clear(), "conflicts": conflictViews(r.Conflicts)}
}

func impactViews(list []definitions.Impact) []map[string]any {
	out := make([]map[string]any, len(list))
	for i, im := range list {
		out[i] = map[string]any{"item_id": textOrNil(im.ItemID), "code": im.Code, "message": im.Message}
	}
	return out
}
