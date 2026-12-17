package httpapi

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The risk of a proposal, its reason, the dry run against the declared intent, the merge queue and the policy table
// (ADR-0187, REQ-219, REQ-220, REQ-221). The rules are in core.proposalcheck and core.definitions; the routes ask for them and
// say the answers.

// dryRunAnswer is what a dry run of a proposal keeps: the dry run and the intent set against it.
type dryRunAnswer struct {
	DryRun proposalcheck.DryRun
	Intent proposalcheck.IntentReport
	// Migration is whether a change that breaks compatibility has its migration and whether the candidate KG confirms it (REQ-109).
	Migration proposalcheck.MigrationCheck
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
	spender := ""
	if spend {
		spender = c.subject.ID
	}
	ans, has, over, err := c.s.dryRunOf(c.r.Context(), ch, p, spender, spend)
	switch {
	case over:
		c.fail("rate_limited.compute_budget", map[string]any{"budget": "dry_runs_per_day", "limit": c.s.dryBudget.Limit()})
		return dryRunAnswer{}, false, false
	case err != nil:
		c.changesFailed(err)
		return dryRunAnswer{}, false, false
	}
	return ans, has, true
}

// dryRunOf is dryRun without a call: it is also what the server takes when it merges the queue itself. over says that the budget of the spender is spent.
func (s *Server) dryRunOf(ctx context.Context, ch *DefinitionChanges, p definitions.Proposal, spender string, spend bool) (ans dryRunAnswer, has, over bool, err error) {
	if ch.Assess == nil {
		return dryRunAnswer{}, false, false, nil
	}
	b, err := ch.Svc.Branch(ctx, p.BranchID)
	if err != nil {
		return dryRunAnswer{}, false, false, err
	}
	headHash := ""
	if head, found, err := ch.Svc.Head(ctx); err != nil {
		return dryRunAnswer{}, false, false, err
	} else if found {
		headHash = head.Hash
	}
	baseline := ""
	if ch.Baseline != nil {
		baseline = ch.Baseline()
	}
	key := proposalcheck.Key(b.ContentHash, headHash, baseline)
	if v, hit := s.dryCache.Get(key); hit {
		return withIntent(v.(proposalcheck.DryRun), p), true, false, nil
	}
	if spend && !s.dryBudget.Spend(spender, s.clock.Now()) {
		return dryRunAnswer{}, false, true, nil
	}
	risk, err := ch.Assess(ctx, b.Entries)
	if err != nil {
		return dryRunAnswer{}, false, false, err
	}
	var cand *proposalcheck.Candidate
	if ch.Candidate != nil {
		got := ch.Candidate(ctx, b.Entries)
		cand = &got
		risk = proposalcheck.WithCandidate(risk, cand)
	}
	risk.Need.OrgStandard = orgStandardIn(ch, b.Entries)
	d := proposalcheck.DryRunOf(b.Entries, risk)
	d.Candidate = cand
	if ch.Broken != nil {
		d.Queries = ch.Broken(ctx, b.Entries)
	}
	s.dryCache.Put(key, d, s.clock.Now())
	return withIntent(d, p), true, false, nil
}

func withIntent(d proposalcheck.DryRun, p definitions.Proposal) dryRunAnswer {
	var in *definitions.Intent
	if p.Rationale != nil {
		in = p.Rationale.Intent
	}
	return dryRunAnswer{DryRun: d, Intent: proposalcheck.CompareIntent(in, d), Migration: proposalcheck.CheckMigration(d.Risk, p.Rationale, d.Candidate)}
}

// migrationGate refuses a proposal whose change breaks compatibility and has no migration written (REQ-109), unless the cause is a base that is stale (staleBase). It answers the
// call and says false when it refuses.
func (c *call) migrationGate(ch *DefinitionChanges, p definitions.Proposal, ans dryRunAnswer) bool {
	if ans.Migration.Required && !ans.Migration.Declared {
		if c.staleBase(ch, p) {
			return false // the change looks as if it breaks something because the base it was written on is old: it is told so, not blamed on the change
		}
		c.fail("blocked.proposal", map[string]any{"blockers": []string{"migration_required"}, "breaking": ans.Migration.Breaking,
			"message": "the change breaks compatibility: write the migration with :record-rationale"})
		return false
	}
	return true
}

func riskView(r proposalcheck.Risk, p definitions.Proposal) map[string]any {
	reasons := make([]map[string]any, len(r.Reasons))
	for i, rs := range r.Reasons {
		reasons[i] = map[string]any{"item_id": rs.ItemID, "kind": textOrNil(rs.Kind), "name": textOrNil(rs.Name), "op": rs.Op, "code": rs.Code,
			"grade": string(rs.Grade), "message": rs.Message, "floor": rs.Floor}
	}
	roles := approverRolesFor(r.Need) // the roles whose approval counts for this proposal: the same ones approval_requirements names for the people
	given := 0
	for _, a := range p.Approvals {
		if a.ContentHash == p.ContentHash {
			given++
		}
	}
	return map[string]any{"grade": string(r.Grade), "floor": textOrNil(string(r.Floor)), "kg_effect": r.KGEffect, "types": nonNilStrings(r.Types), "reasons": reasons,
		"approvals_needed": map[string]any{"count": max(r.Need.Count, 1), "roles": roles}, "approvals_given": given,
		"approval_requirements": approvalRequirementsView(r.Need, p),
		"human_confirmation":    r.Grade.Rank() >= proposalcheck.R2.Rank()}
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
			"affects": nonNilStrings(in.Affects), "objects_delta": in.ObjectsDelta, "links_delta": in.LinksDelta}
	}
	var migration any
	if m := r.Migration; m != nil {
		migration = map[string]any{"summary": m.Summary, "steps": nonNilStrings(m.Steps)}
	}
	return map[string]any{"trigger_ref": textOrNil(r.TriggerRef), "evidence": evidence, "intent": intent, "alternatives": alts, "migration": migration}
}

func intentReportView(r proposalcheck.IntentReport) map[string]any {
	diffs := make([]map[string]any, len(r.Differences))
	for i, d := range r.Differences {
		diffs[i] = differenceView("intent.", d)
	}
	return map[string]any{"declared": r.Declared, "matches": r.Matches, "differences": diffs}
}

func (c *call) dryRunView(a dryRunAnswer) map[string]any {
	d := a.DryRun
	return map[string]any{"adds": d.Adds, "modifies": d.Modifies, "removes": d.Removes, "kg_effect": d.KGEffect, "types": nonNilStrings(d.Types),
		"intent_check": intentReportView(a.Intent), "candidate": c.candidateView(d.Candidate), "queries": d.Queries, "migration_check": migrationView(a.Migration)}
}

// candidateView is the candidate KG of a dry run, or null when the server computed none. The candidate is made of the main KG: the rows by type of it
// are those of the types the caller reads there, the same rule as the counts of an event and the report of a run (REQ-1232), and the totals are of those.
func (c *call) candidateView(cand *proposalcheck.Candidate) any {
	if cand == nil {
		return nil
	}
	k := c.newSight().kg(graph.MainAlias)
	if k.filter != nil && k.filter.Exact() && k.filter.Floor() == model.SensitivityConfidential {
		return cand
	}
	reg := c.v().reg
	out := *cand
	out.Objects, out.Links = []proposalcheck.TypeDelta{}, []proposalcheck.TypeDelta{}
	out.ObjectsBase, out.ObjectsNext, out.LinksBase, out.LinksNext = 0, 0, 0, 0
	for _, d := range cand.Objects {
		if tallyShown(reg, k.filter, "object", d.Type) {
			out.Objects = append(out.Objects, d)
			out.ObjectsBase += d.Base
			out.ObjectsNext += d.Next
		}
	}
	for _, d := range cand.Links {
		if tallyShown(reg, k.filter, "link", d.Type) {
			out.Links = append(out.Links, d)
			out.LinksBase += d.Base
			out.LinksNext += d.Next
		}
	}
	return &out
}

func migrationView(m proposalcheck.MigrationCheck) map[string]any {
	diffs := make([]map[string]any, len(m.Differences))
	for i, d := range m.Differences {
		diffs[i] = differenceView("migration.", d)
	}
	return map[string]any{"required": m.Required, "breaking": nonNilStrings(m.Breaking), "declared": m.Declared, "verified": m.Verified, "differences": diffs}
}

// enrichProposal puts the reason, the risk and the intent check on the view of a proposal.
func (c *call) enrichProposal(ch *DefinitionChanges, p definitions.Proposal, view map[string]any) bool {
	view["rationale"] = rationaleView(p.Rationale)
	view["risk"], view["intent_check"], view["candidate"], view["queries"], view["migration_check"] = nil, nil, nil, nil, nil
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
		view["candidate"], view["queries"], view["migration_check"] = c.candidateView(ans.DryRun.Candidate), ans.DryRun.Queries, migrationView(ans.Migration)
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
		Summary      string   `json:"summary"`
		KGEffect     string   `json:"kg_effect"`
		Adds         *int     `json:"adds"`
		Modifies     *int     `json:"modifies"`
		Removes      *int     `json:"removes"`
		Affects      []string `json:"affects"`
		ObjectsDelta *int     `json:"objects_delta"`
		LinksDelta   *int     `json:"links_delta"`
	} `json:"intent"`
	Alternatives []struct {
		Option string `json:"option"`
		WhyNot string `json:"why_not"`
	} `json:"alternatives"`
	Migration *struct {
		Summary string   `json:"summary"`
		Steps   []string `json:"steps"`
	} `json:"migration"`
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
		r.Intent = &definitions.Intent{Summary: in.Summary, KGEffect: in.KGEffect, Adds: in.Adds, Modifies: in.Modifies, Removes: in.Removes, Affects: in.Affects,
			ObjectsDelta: in.ObjectsDelta, LinksDelta: in.LinksDelta}
	}
	if m := b.Migration; m != nil {
		r.Migration = &definitions.Migration{Summary: m.Summary, Steps: m.Steps}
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
	if _, seen := c.visibleProposal(ch, id); !seen {
		return
	}
	if !c.isAdmin() {
		mine, err := c.authorOf(ch, id, actor)
		if err != nil {
			c.changesFailed(err)
			return
		}
		if !mine {
			c.fail("permission.role_missing", c.deniedParams("", []string{string(access.RoleEditor)}, "this proposal is not yours to write the reason of: its author does", "write the reason of a proposal"))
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
	c.ok(view, c.proposalActions(ch, p, c.conflictsOf(ch, p)))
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
	p, seen := c.visibleProposal(ch, id)
	if !seen {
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
	view := c.dryRunView(ans)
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
	out = out[:0]
	for _, e := range q {
		if c.proposalHidden(ch, e.Proposal) {
			continue
		}
		out = append(out, map[string]any{"position": e.Position, "proposal_id": e.Proposal.ID, "title": e.Proposal.Title, "approved_at": stamp(e.ApprovedAt),
			"items": nonNilStrings(e.Items), "stale": e.Stale, "waits_for": nonNilStrings(e.WaitsFor), "ready": !e.Stale && len(e.WaitsFor) == 0})
	}
	c.serveRows(out, "", map[string]any{})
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
		"auto_merge": map[string]any{"enabled": c.s.autoMerge, "grades": autoMergeGrades(c.s.autoMerge)},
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

// autoMergeGrades are the grades the server merges itself when auto_merge is on: all of them, for the approvals the risk asks for are what holds a proposal back,
// and the first run of what a high grade reaches waits for its review.
func autoMergeGrades(on bool) []string {
	if !on {
		return []string{}
	}
	return []string{"R0", "R1", "R2", "R3"}
}

// differenceView is a difference with the stable code a screen says it by (the family and the field) and the values of its sentence (REQ-1272).
func differenceView(family string, d proposalcheck.Difference) map[string]any {
	return map[string]any{"field": d.Field, "code": family + d.Field, "declared": d.Declared, "observed": d.Observed,
		"params": map[string]any{"declared": d.Declared, "observed": d.Observed}, "message": d.Message}
}

// orgStandardIn says whether an entry of a branch is an item of the organization standard: the same Belonging that the approval is judged by (Policy.Belongs) says it, so that
// the need that is shown and the approval that is refused cannot disagree.
func orgStandardIn(ch *DefinitionChanges, entries []definitions.BranchEntry) bool {
	if ch.Belongs == nil {
		return false
	}
	return slices.ContainsFunc(entries, func(e definitions.BranchEntry) bool { return ch.Belongs(e).OrgStandard })
}
