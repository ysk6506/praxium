package httpapi

import (
	"errors"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The risk of a proposal, its reason, the dry run against the declared intent, the merge queue and the policy table
// (ADR-0187, REQ-219, REQ-220, REQ-221). The rules are in core.proposalcheck and core.definitions; the routes ask for them and
// say the answers.

// dryRunAnswer is what a dry run of a proposal keeps: the dry run and the intent set against it.
type dryRunAnswer struct {
	DryRun proposalcheck.DryRun
	Intent proposalcheck.IntentReport
}

// approverRoles are the roles an approval is given with, in the order of their power.
var approverRoles = []access.Role{access.RoleAdmin, access.RoleModelSteward, access.RoleApprover}

// rolesOfApprover are the roles of the subject that approve; they stay on the approval.
func (c *call) rolesOfApprover() []string {
	var out []string
	for _, r := range approverRoles {
		if c.subject.Holds(r) {
			out = append(out, string(r))
		}
	}
	return out
}

// dryRun computes the dry run of the branch of a proposal on the main line as it is now, or takes it from the cache of the key
// (branch content, main line, baseline). spend says that a computation that is not answered from the cache is taken from the budget
// of the principal; false is for a read of a proposal. ok is false when the call was answered.
func (c *call) dryRun(ch *DefinitionChanges, p definitions.Proposal, spend bool) (ans dryRunAnswer, has bool, ok bool) {
	if ch.Assess == nil {
		return dryRunAnswer{}, false, true
	}
	b, err := ch.Svc.Branch(c.r.Context(), p.BranchID)
	if err != nil {
		c.changesFailed(err)
		return dryRunAnswer{}, false, false
	}
	headHash := ""
	if head, found, err := ch.Svc.Head(c.r.Context()); err != nil {
		c.changesFailed(err)
		return dryRunAnswer{}, false, false
	} else if found {
		headHash = head.Hash
	}
	baseline := ""
	if ch.Baseline != nil {
		baseline = ch.Baseline()
	}
	key := proposalcheck.Key(b.ContentHash, headHash, baseline)
	if v, hit := c.s.dryCache.Get(key); hit {
		return withIntent(v.(proposalcheck.DryRun), p), true, true
	}
	if spend && !c.s.dryBudget.Spend(c.subject.ID, c.s.clock.Now()) {
		c.fail("rate_limited.compute_budget", map[string]any{"budget": "dry_runs_per_day", "limit": c.s.dryBudget.Limit()})
		return dryRunAnswer{}, false, false
	}
	risk, err := ch.Assess(c.r.Context(), b.Entries)
	if err != nil {
		c.changesFailed(err)
		return dryRunAnswer{}, false, false
	}
	d := proposalcheck.DryRunOf(b.Entries, risk)
	c.s.dryCache.Put(key, d, c.s.clock.Now())
	return withIntent(d, p), true, true
}

func withIntent(d proposalcheck.DryRun, p definitions.Proposal) dryRunAnswer {
	var in *definitions.Intent
	if p.Rationale != nil {
		in = p.Rationale.Intent
	}
	return dryRunAnswer{DryRun: d, Intent: proposalcheck.CompareIntent(in, d)}
}

func riskView(r proposalcheck.Risk, p definitions.Proposal) map[string]any {
	reasons := make([]map[string]any, len(r.Reasons))
	for i, rs := range r.Reasons {
		reasons[i] = map[string]any{"item_id": rs.ItemID, "kind": textOrNil(rs.Kind), "name": textOrNil(rs.Name), "op": rs.Op, "code": rs.Code,
			"grade": string(rs.Grade), "message": rs.Message, "floor": rs.Floor}
	}
	roles := r.Need.Roles
	if roles == nil {
		roles = []string{}
	}
	given := 0
	for _, a := range p.Approvals {
		if a.ContentHash == p.ContentHash {
			given++
		}
	}
	return map[string]any{"grade": string(r.Grade), "floor": textOrNil(string(r.Floor)), "kg_effect": r.KGEffect, "types": nonNilStrings(r.Types), "reasons": reasons,
		"approvals_needed": map[string]any{"count": max(r.Need.Count, 1), "roles": roles}, "approvals_given": given,
		"human_confirmation": r.Grade.Rank() >= proposalcheck.R2.Rank()}
}

func rationaleView(r *definitions.Rationale) any {
	if r == nil {
		return nil
	}
	evidence := make([]map[string]any, len(r.Evidence))
	for i, e := range r.Evidence {
		evidence[i] = map[string]any{"kg_version": textOrNil(e.KGVersion), "query": textOrNil(e.Query), "note": textOrNil(e.Note)}
	}
	alts := make([]map[string]any, len(r.Alternatives))
	for i, a := range r.Alternatives {
		alts[i] = map[string]any{"option": a.Option, "why_not": textOrNil(a.WhyNot)}
	}
	var intent any
	if in := r.Intent; in != nil {
		intent = map[string]any{"summary": textOrNil(in.Summary), "kg_effect": textOrNil(in.KGEffect), "adds": in.Adds, "modifies": in.Modifies, "removes": in.Removes,
			"affects": nonNilStrings(in.Affects)}
	}
	return map[string]any{"trigger_ref": textOrNil(r.TriggerRef), "evidence": evidence, "intent": intent, "alternatives": alts}
}

func intentReportView(r proposalcheck.IntentReport) map[string]any {
	diffs := make([]map[string]any, len(r.Differences))
	for i, d := range r.Differences {
		diffs[i] = map[string]any{"field": d.Field, "declared": d.Declared, "observed": d.Observed, "message": d.Message}
	}
	return map[string]any{"declared": r.Declared, "matches": r.Matches, "differences": diffs}
}

func dryRunView(a dryRunAnswer) map[string]any {
	d := a.DryRun
	return map[string]any{"adds": d.Adds, "modifies": d.Modifies, "removes": d.Removes, "kg_effect": d.KGEffect, "types": nonNilStrings(d.Types),
		"intent_check": intentReportView(a.Intent)}
}

// enrichProposal puts the reason, the risk and the intent check on the view of a proposal.
func (c *call) enrichProposal(ch *DefinitionChanges, p definitions.Proposal, view map[string]any) bool {
	view["rationale"] = rationaleView(p.Rationale)
	view["risk"], view["intent_check"] = nil, nil
	if p.State == definitions.ProposalMerged || p.State == definitions.ProposalClosed {
		return true
	}
	ans, has, ok := c.dryRun(ch, p, false)
	if !ok {
		return false
	}
	if has {
		view["risk"] = riskView(ans.DryRun.Risk, p)
		view["intent_check"] = intentReportView(ans.Intent)
	}
	return true
}

// ---- routes ----

type rationaleBody struct {
	TriggerRef string `json:"trigger_ref"`
	Evidence   []struct {
		KGVersion string `json:"kg_version"`
		Query     string `json:"query"`
		Note      string `json:"note"`
	} `json:"evidence"`
	Intent *struct {
		Summary  string   `json:"summary"`
		KGEffect string   `json:"kg_effect"`
		Adds     *int     `json:"adds"`
		Modifies *int     `json:"modifies"`
		Removes  *int     `json:"removes"`
		Affects  []string `json:"affects"`
	} `json:"intent"`
	Alternatives []struct {
		Option string `json:"option"`
		WhyNot string `json:"why_not"`
	} `json:"alternatives"`
	actorFields
}

func (b rationaleBody) rationale() definitions.Rationale {
	r := definitions.Rationale{TriggerRef: b.TriggerRef}
	for _, e := range b.Evidence {
		r.Evidence = append(r.Evidence, definitions.Evidence{KGVersion: e.KGVersion, Query: e.Query, Note: e.Note})
	}
	for _, a := range b.Alternatives {
		r.Alternatives = append(r.Alternatives, definitions.Alternative{Option: a.Option, WhyNot: a.WhyNot})
	}
	if in := b.Intent; in != nil {
		r.Intent = &definitions.Intent{Summary: in.Summary, KGEffect: in.KGEffect, Adds: in.Adds, Modifies: in.Modifies, Removes: in.Removes, Affects: in.Affects}
	}
	return r
}

// recordRationale serves POST /v1/proposals/{id}:record-rationale: the reason of the change, which the approver reads beside the dry run.
// The author of the branch, or an admin, writes it.
func (c *call) recordRationale() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	id, ok := c.proposalAction("record-rationale")
	if !ok {
		return
	}
	var body rationaleBody
	if !c.readIdempotent(&body) {
		return
	}
	actor, ok := c.changeActor(body.OnBehalfOf, body.AgentRunID)
	if !ok {
		return
	}
	if !c.isAdmin() {
		mine, err := c.authorOf(ch, id, actor)
		if err != nil {
			c.changesFailed(err)
			return
		}
		if !mine {
			c.fail("permission.role_missing", map[string]any{"reason": "this proposal is not yours to write the reason of"})
			return
		}
	}
	p, err := ch.Svc.SetRationale(c.r.Context(), definitions.SetRationaleInput{ProposalID: id, Rationale: body.rationale(), Actor: actor})
	if err != nil {
		c.changesFailed(err)
		return
	}
	c.audit("definition_rationale_recorded", "proposal_id", id, "agent_run_id", actor.RunID, "on_behalf_of", actor.OnBehalfOf)
	view := proposalView(p)
	if !c.enrichProposal(ch, p, view) {
		return
	}
	c.ok(view, nil)
}

// proposalDryRun serves POST /v1/proposals/{id}:dry-run: the dry run of the change on the main line as it is now, with the risk and the
// declared intent set against it. The same answer is kept under the key of (branch, main line, baseline), so asking again costs nothing
// until one of them moves; a computation is taken from the budget of the principal.
func (c *call) proposalDryRun() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	id, ok := c.proposalAction("dry-run")
	if !ok {
		return
	}
	p, err := ch.Svc.Proposal(c.r.Context(), id)
	if err != nil {
		c.changesFailed(err)
		return
	}
	if p.State == definitions.ProposalMerged || p.State == definitions.ProposalClosed {
		c.fail("conflict.state_not_allowed", map[string]any{"message": "the proposal is " + string(p.State) + "; there is nothing to run"})
		return
	}
	ans, has, ok := c.dryRun(ch, p, true)
	if !ok {
		return
	}
	if !has {
		c.fail("server.unavailable", map[string]any{"reason": "dry_run_not_served"})
		return
	}
	rep, err := ch.Svc.Conflicts(c.r.Context(), p.BranchID, ch.Check)
	if err != nil {
		c.changesFailed(err)
		return
	}
	view := dryRunView(ans)
	view["risk"] = riskView(ans.DryRun.Risk, p)
	view["proposal_id"] = p.ID
	view["rationale"] = rationaleView(p.Rationale)
	view["blockers"] = blockersOf(p, rep)
	view["conflicts"] = conflictViews(rep.Conflicts)
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(view, nil)
}

// mergeQueue serves GET /v1/merge-queue: the approved proposals in the order their merges go, with what each waits for.
func (c *call) mergeQueue() {
	ch, ok := c.changes()
	if !ok {
		return
	}
	q, err := ch.Svc.MergeQueue(c.r.Context())
	if err != nil {
		c.changesFailed(err)
		return
	}
	out := make([]map[string]any, len(q))
	for i, e := range q {
		out[i] = map[string]any{"position": e.Position, "proposal_id": e.Proposal.ID, "title": e.Proposal.Title, "approved_at": stamp(e.ApprovedAt),
			"items": nonNilStrings(e.Items), "stale": e.Stale, "waits_for": nonNilStrings(e.WaitsFor), "ready": !e.Stale && len(e.WaitsFor) == 0}
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(map[string]any{"queue": out}, nil)
}

// mergePolicies serves GET /v1/merge-policies: the table of the grades, what each asks of the approvals, the floors of the kinds, the limits
// of one principal and the state of the automatic merge (off: it is for the closed beta and an admin turns it on).
func (c *call) mergePolicies() {
	grades := []map[string]any{}
	for _, g := range []proposalcheck.Grade{proposalcheck.R0, proposalcheck.R1, proposalcheck.R2, proposalcheck.R3} {
		n := proposalcheck.NeedOf(g)
		grades = append(grades, map[string]any{"grade": string(g), "approvals": max(n.Count, 1), "roles": nonNilStrings(n.Roles),
			"human_confirmation": g.Rank() >= proposalcheck.R2.Rank()})
	}
	lim := definitions.Limits{}
	if ch, ok := c.changes(); ok {
		lim = ch.Svc.Limits()
	} else {
		return
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(map[string]any{
		"grades":     grades,
		"floors":     []string{"source connection", "removed items", "identity rule of a feed", "sensitivity lowered", "item kinds without a grade"},
		"limits":     map[string]any{"open_branches_per_actor": lim.MaxOpenBranchesPerActor, "pending_proposals_per_actor": lim.MaxPendingPerActor, "proposals_per_actor_per_day": lim.MaxProposalsPerActorPerDay, "dry_runs_per_actor_per_day": c.s.dryBudget.Limit()},
		"auto_merge": map[string]any{"enabled": false, "grades": []string{}},
	}, nil)
}

// limitFailed answers a limit of one principal as a budget that is used up; any other limit is a wrong value.
func (c *call) limitFailed(err error) bool {
	var lim *definitions.LimitError
	if errors.As(err, &lim) && (strings.HasSuffix(lim.Limit, "_per_actor") || strings.HasSuffix(lim.Limit, "_per_actor_per_day")) {
		c.fail("rate_limited.compute_budget", map[string]any{"budget": lim.Limit, "limit": lim.Max})
		return true
	}
	return false
}
