package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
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
	// Candidate computes the candidate KG of the entries from the records the KG keeps (REQ-219, ADR-0195); nil computes none, and the dry run has the static
	// grade alone.
	Candidate func(ctx context.Context, entries []definitions.BranchEntry) proposalcheck.Candidate
	// Broken finds the saved queries the entries may break (REQ-594); nil finds none.
	Broken func(ctx context.Context, entries []definitions.BranchEntry) []proposalcheck.BrokenQuery
	// Merged is told of a proposal after its merge, with the grade it was merged at, so that the first run of what a change of a high grade reaches waits for
	// its review (REQ-220, REQ-418, ADR-0195). It may fail without undoing the merge: the failure is logged. Nil does nothing.
	Merged func(ctx context.Context, m MergedProposal) error
}

// MergedProposal is what the hook after a merge is told: the proposal, the set it made, the grade it had at the merge and the entries of its branch.
type MergedProposal struct {
	Proposal definitions.Proposal
	Set      definitions.Set
	Grade    string
	Entries  []definitions.BranchEntry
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
		get("/v1/proposals/{proposal_id}/entries", reader, (*call).listProposalChanges),
		action("/v1/proposals/{proposal_id}:request-review", "proposal_action", changeEditor, (*call).requestReview),
		action("/v1/proposals/{proposal_id}:approve", "proposal_action", approvers, (*call).approveProposal),
		action("/v1/proposals/{proposal_id}:reject", "proposal_action", approvers, (*call).rejectProposal),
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
		c.featureOff(featureChanges)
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
	c.s.observeDefinitions(ch.Svc)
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
			params := p.Params
			if params == nil {
				params = map[string]any{}
			}
			problems[i] = map[string]any{"item_id": textOrNil(p.ItemID), "pointer": p.Pointer, "code": p.Code, "params": params, "message": p.Message}
		}
		c.fail("blocked.proposal", map[string]any{"blockers": []string{"check_failed"}, "problems": problems})
	case errors.As(err, &impact):
		c.fail("blocked.proposal", map[string]any{"blockers": []string{"impact"}, "impacts": impactViews(impact.Impacts)})
	case c.limitFailed(err):
	case errors.As(err, &approval):
		c.approvalFailed(err, approval)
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
			c.fail("server.unavailable", map[string]any{"reason": "timeout"})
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
	d := &listDef{filters: map[string][]string{"state": opsEqIn}, sorts: []string{"created_at", "updated_at", "name", "state"}, defSort: []string{"-created_at"}}
	for _, b := range list {
		d.rows = append(d.rows, row{id: b.ID, out: branchView(b, false), vals: map[string]any{"state": string(b.State), "created_at": stamp(b.CreatedAt),
			"updated_at": stamp(b.UpdatedAt), "name": b.Name}})
	}
	c.serveList(finishFields(d, branchFields...), "definitions", bodyETag, nil)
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
	include, ok := c.getQuery([]string{"before"})
	if !ok {
		return
	}
	view := branchView(b, true)
	if slices.Contains(include, "before") && !c.addBefore(ch, b, view) {
		return
	}
	if c.notModified(tagOf(view)) {
		return
	}
	c.w.Header().Set("Cache-Control", "no-store")
	meta := actionsMeta()
	if p, err := ch.Svc.Proposal(c.r.Context(), b.ProposalID); err == nil {
		meta = c.proposalActions(ch, p, c.conflictsOf(ch, p))
	}
	c.ok(view, meta)
}

// addBefore puts what each item of a branch held where the branch began (the definition set it is based on) beside what the branch makes of it: before is the
// document there, null for an item the branch adds.
func (c *call) addBefore(ch *DefinitionChanges, b definitions.Branch, view map[string]any) bool {
	items, err := ch.Svc.SetItems(c.r.Context(), b.BaseSetNo)
	if err != nil && b.BaseSetNo != 0 {
		c.changesFailed(err)
		return false
	}
	was := map[string]json.RawMessage{}
	for _, it := range items {
		was[it.ItemID] = it.Body
	}
	entries, _ := view["items"].([]map[string]any)
	for _, e := range entries {
		id, _ := e["item_id"].(string)
		if body, ok := was[id]; ok {
			e["before"] = body
		} else {
			e["before"] = nil
		}
	}
	return true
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
	d := &listDef{filters: map[string][]string{"state": opsEqIn, "risk_grade": opsEqIn}, sorts: []string{"created_at", "updated_at", "state"}, defSort: []string{"-created_at"}}
	byID := map[string]definitions.Proposal{}
	for _, p := range list {
		byID[p.ID] = p
		d.rows = append(d.rows, row{id: p.ID, out: proposalView(p), vals: map[string]any{"state": string(p.State), "created_at": stamp(p.CreatedAt),
			"updated_at": stamp(p.UpdatedAt)}})
	}
	d.fill = func(rows []row, lq *listQuery) bool { return c.fillRisk(ch, rows, byID, lq) }
	if lq, fail := parseListQuery(c.r.URL.Query(), finishFields(d, append(proposalFields, riskFields...)...)); fail == nil && lq.filtersOn("risk_grade") {
		// a filter by the grade needs the grade of every proposal, not of the page's
		if !c.fillRisk(ch, d.rows, byID, lq) {
			return
		}
	}
	c.serveList(finishFields(d, append(proposalFields, riskFields...)...), "definitions", bodyETag, nil)
}

// riskFields are the fields of a proposal of the list that its dry run gives: the grade of its risk, the approvals it needs and the approvals it has. A
// proposal that is merged or closed has no risk to assess any more: its grade and its need are null.
var riskFields = []string{"risk_grade", "approvals_needed", "approvals_given"}

// fillRisk gives the rows the fields of riskFields. It asks the dry run of each proposal that is not merged or closed, from the cache of the dry runs when
// it is there (the same dry run the proposal itself shows, REQ-219) and without spending the budget of the caller. It does nothing for a request that selects
// fields without them, and for rows that already have them.
func (c *call) fillRisk(ch *DefinitionChanges, rows []row, byID map[string]definitions.Proposal, lq *listQuery) bool {
	if len(lq.fields) > 0 && !slices.ContainsFunc(lq.fields, func(f string) bool { return contains(riskFields, f) }) && !lq.filtersOn("risk_grade") {
		return true
	}
	for _, r := range rows {
		if _, done := r.out["risk_grade"]; done {
			continue
		}
		p := byID[r.id]
		given := 0
		for _, a := range p.Approvals {
			if a.ContentHash == p.ContentHash {
				given++
			}
		}
		r.out["risk_grade"], r.out["approvals_needed"], r.out["approvals_given"] = nil, nil, given
		r.vals["risk_grade"] = ""
		if p.State == definitions.ProposalMerged || p.State == definitions.ProposalClosed {
			continue
		}
		ans, has, ok := c.dryRun(ch, p, false)
		if !ok {
			return false
		}
		if !has {
			continue
		}
		view := riskView(ans.DryRun.Risk, p)
		r.out["risk_grade"], r.out["approvals_needed"], r.out["approvals_given"] = view["grade"], view["approvals_needed"].(map[string]any)["count"], view["approvals_given"]
		r.vals["risk_grade"] = view["grade"]
	}
	return true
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
	var found *definitions.ConflictReport
	if p.State != definitions.ProposalMerged && p.State != definitions.ProposalClosed {
		rep, err := ch.Svc.Conflicts(c.r.Context(), p.BranchID, ch.Check)
		if err != nil {
			c.changesFailed(err)
			return
		}
		view["blockers"] = blockersOf(p, rep)
		view["conflicts"] = conflictViews(rep.Conflicts)
		found = &rep
	}
	if c.notModified(tagOf(view)) {
		return
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(view, c.proposalActions(ch, p, found))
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
	c.createdWith(map[string]any{"branch": branchView(b, true), "proposal": proposalView(p)}, c.proposalActions(ch, p, c.conflictsOf(ch, p)))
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
	include, ok := c.getQuery([]string{"before"})
	if !ok {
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
	if !c.checkBranchChanges(changes) {
		return
	}
	b, p, err := ch.Svc.EditBranch(c.r.Context(), definitions.EditBranchInput{BranchID: id, ExpectVersion: body.ExpectVersion, Changes: changes, Actor: actor})
	if err != nil {
		c.changesFailed(err)
		return
	}
	c.audit("definition_branch_edited", "branch_id", b.ID, "proposal_id", p.ID, "changes", len(changes), "agent_run_id", actor.RunID, "on_behalf_of", actor.OnBehalfOf)
	view := branchView(b, true)
	if slices.Contains(include, "before") && !c.addBefore(ch, b, view) {
		return
	}
	c.ok(map[string]any{"branch": view, "proposal": proposalView(p)}, c.proposalActions(ch, p, c.conflictsOf(ch, p)))
}

func (c *call) requestReview() {
	c.proposalStep("request-review", "definition_review_requested", func(ch *DefinitionChanges, id string, actor definitions.Actor, _ *proposalBody) (any, error) {
		if !c.subject.Holds(access.RoleEditor) {
			before, err := ch.Svc.Proposal(c.r.Context(), id) // an admin takes only an emergency revert to review
			if err != nil || before.Emergency == "" {
				return nil, errors.Join(err, &roleMissing{})
			}
		}
		if p, err := ch.Svc.Proposal(c.r.Context(), id); err == nil {
			if ans, has, ok := c.dryRun(ch, p, false); !ok {
				return nil, errAnswered
			} else if has && !c.migrationGate(ans) {
				return nil, errAnswered
			}
		}
		return ch.Svc.RequestReview(c.r.Context(), id, actor)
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
	var meta map[string]any
	if p, isProposal := out.(definitions.Proposal); isProposal {
		view := proposalView(p)
		if !c.enrichProposal(ch, p, view) {
			return
		}
		out = view
		meta = c.proposalActions(ch, p, c.conflictsOf(ch, p))
	}
	c.ok(out, meta)
}
