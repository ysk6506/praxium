package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// A save or a removal of a saved query goes the way of every change of the definitions (ADR-0208, REQ-592): the route opens a branch with the change, puts it in
// review, has its risk graded, and then the caller approves it where the policy of the server lets the caller (a test deployment of one person) and it is merged;
// otherwise the proposal waits in review for the approval of another person. The answer says which, with the id of the proposal. Nothing is stored beside the
// proposal: the table of the saved queries follows the main line when the change is merged.

// SavedQueryProposer is what a QueryService offers when the saved queries are items of a definition store: a save and a removal are planned (the definition is
// checked, the change it makes is told) and the change then goes in a proposal. A service that does not have it, or that answers ErrSavedQueryNotProposed, keeps
// the saved queries in the table alone and the routes save them there.
type SavedQueryProposer interface {
	// PlanSavedQuery checks a definition and gives the change it makes to the definition store: id is empty for a new query, and for a new revision of one it is
	// the query and in.IfRevision the revision the caller read. Nothing is kept.
	PlanSavedQuery(ctx context.Context, id string, in SavedQueryInput) (SavedQueryPlan, error)
	// PlanDeleteSavedQuery gives the change that removes a saved query.
	PlanDeleteSavedQuery(ctx context.Context, id string) (SavedQueryPlan, error)
	// FollowSavedQueries makes the table follow the main line after a merge.
	FollowSavedQueries(ctx context.Context) error
}

// ErrSavedQueryNotProposed is the answer of a plan of a service whose saved queries are not items of a definition store.
var ErrSavedQueryNotProposed = errors.New("the saved queries are not items of a definition store here")

// SavedQueryPlan is the change a save or a removal makes to the definition store.
type SavedQueryPlan struct {
	Name   string
	Body   json.RawMessage
	Remove bool
	Title  string
	// New says the query is not there yet.
	New bool
	// Unchanged says the head holds this content already: there is nothing to propose.
	Unchanged bool
	// Direct says no item stands behind the query (a row of the table that was written before the kind existed): the removal is the table's alone.
	Direct bool
}

// The states a change of a saved query ends in, as the routes say them.
const (
	changeMerged    = "merged"
	changeInReview  = "in_review"
	changeApproved  = "approved"
	changeUnchanged = "unchanged"
)

// proposedChange is how a change that a route made in one call ended.
type proposedChange struct {
	proposal definitions.Proposal
	risk     proposalcheck.Risk
	graded   bool
	state    string
	setNo    int64
	// repeated says the caller had the very same change open already: the proposal is that one and nothing new was opened.
	repeated bool
}

func (p proposedChange) view(saved any) map[string]any { return p.viewAs("saved_query", saved) }

// viewAs is the answer of a change with the item it made (nil where nothing is stored yet) under the key the kind of the item gives.
func (p proposedChange) viewAs(key string, saved any) map[string]any {
	need := p.risk.Need
	roles := need.Roles
	if len(roles) == 0 {
		roles = []string{}
		if p.proposal.ID != "" {
			roles = approverRoleNames() // the change names no role of its own: any of the roles that approve a proposal may
		}
	}
	given := 0
	for _, a := range p.proposal.Approvals {
		if a.ContentHash == p.proposal.ContentHash {
			given++
		}
	}
	count := max(need.Count, 1)
	if p.proposal.ID == "" {
		count = 0 // nothing was proposed (the table of a server with no definition store, or a definition that is as it was)
	}
	out := map[string]any{"state": p.state, "proposal_id": textOrNil(p.proposal.ID), "risk_grade": textOrNil(string(p.risk.Grade)),
		"approvals_needed": map[string]any{"count": count, "roles": roles}, "approvals_given": given, "approval_requirements": nil, "set_no": nil, key: saved}
	if p.proposal.ID != "" && p.graded && p.state != changeMerged {
		out["approval_requirements"] = approvalRequirementsView(need, p.proposal)
	}
	if p.state == changeMerged && p.setNo > 0 {
		out["set_no"] = p.setNo
	}
	if p.repeated {
		out["already_proposed"] = true
	}
	return out
}

// branchTitle cuts a name to what a branch may be called.
func branchTitle(prefix, name string) string {
	text := prefix + name
	for utf8.RuneCountInString(text) > definitions.DefaultMaxNameLen {
		_, n := utf8.DecodeLastRuneInString(text)
		text = text[:len(text)-n]
	}
	return text
}

// proposeChange makes the changes one proposal of a branch of the main line, puts it in review and has the risk graded; where the policy of the server lets the
// caller approve it, the caller does, and an approved proposal that nothing waits in front of is merged. A proposal that is not merged is left in review. A
// change that the check of the merged set refuses is closed as rejected and answered with its problems.
func (c *call) proposeChange(ch *DefinitionChanges, branch, title string, changes []definitions.Change) (proposedChange, error) {
	return c.proposeChangeBy(ch, branch, title, changes, "", "")
}

// proposeChangeBy is proposeChange for a caller that states the person it acts for and its run (an agent; a person states neither).
func (c *call) proposeChangeBy(ch *DefinitionChanges, branch, title string, changes []definitions.Change, onBehalfOf, runID string) (proposedChange, error) {
	ctx := c.r.Context()
	actor, ok := c.changeActor(onBehalfOf, runID)
	if !ok {
		return proposedChange{}, errAnswered
	}
	b, p, err := ch.Svc.CreateBranch(ctx, definitions.CreateBranchInput{Name: branch, Title: title, Origin: definitions.OriginChange, Actor: actor})
	if err != nil {
		return proposedChange{}, err
	}
	out := proposedChange{proposal: p}
	if b, p, err = ch.Svc.EditBranch(ctx, definitions.EditBranchInput{BranchID: b.ID, ExpectVersion: b.Version, Changes: changes, Actor: actor}); err != nil {
		return out, c.closeFailed(ch, out.proposal.ID, actor, err)
	}
	out.proposal = p
	if len(b.Entries) == 0 {
		_, err := ch.Svc.Close(ctx, p.ID, actor, definitions.CloseAbandoned)
		out.state = changeUnchanged
		return out, err
	}
	if twin, found, err := ch.Svc.OpenTwin(ctx, p); err != nil || found {
		return c.repeatedChange(ch, out, twin, actor, err)
	}
	if out.proposal, err = ch.Svc.RequestReview(ctx, p.ID, actor); err != nil {
		return out, c.closeFailed(ch, p.ID, actor, err)
	}
	out.state = changeInReview
	if err := c.gradeProposal(ch, &out, actor); err != nil {
		return out, err
	}
	// The caller approves its own proposal only where the policy of the server lets a person approve their own change (a test deployment of one person): in
	// any other the approval is another person's, and the proposal waits.
	if !c.s.soloApproval || !actor.IsPerson() || !c.subject.HoldsAny(access.RoleApprover, access.RoleModelSteward) {
		return out, nil
	}
	return c.approveAndMerge(ch, out, actor)
}

// repeatedChange is the end of a change that the caller has open already: the draft that was just made is closed, and the answer is the proposal that holds the same
// change, with what it still needs, so that sending a change again opens no second proposal for the approvers to look at (ADR-0252).
func (c *call) repeatedChange(ch *DefinitionChanges, out proposedChange, twin definitions.Proposal, actor definitions.Actor, cause error) (proposedChange, error) {
	if cause != nil {
		return out, c.closeFailed(ch, out.proposal.ID, actor, cause)
	}
	if _, err := ch.Svc.Close(c.r.Context(), out.proposal.ID, actor, definitions.CloseAbandoned); err != nil {
		return out, err
	}
	out = proposedChange{proposal: twin, state: changeInReview, repeated: true}
	if twin.State == definitions.ProposalApproved {
		out.state = changeApproved
	}
	ans, has, ok := c.dryRun(ch, twin, false)
	if !ok {
		return out, errAnswered
	}
	if has {
		out.risk, out.graded = ans.DryRun.Risk, true
	}
	return out, nil
}

// gradeProposal runs the dry run of the proposal in review and keeps its risk grade; a migration the change needs and has not written closes the proposal.
func (c *call) gradeProposal(ch *DefinitionChanges, out *proposedChange, actor definitions.Actor) error {
	ans, has, ok := c.dryRun(ch, out.proposal, false)
	if !ok {
		return c.closeFailed(ch, out.proposal.ID, actor, errAnswered)
	}
	if has {
		out.risk, out.graded = ans.DryRun.Risk, true
		if ans.Migration.Required && !ans.Migration.Declared && c.staleBase(ch, out.proposal) {
			return c.closeFailed(ch, out.proposal.ID, actor, errAnswered)
		}
		if !c.migrationGate(ans) {
			return c.closeFailed(ch, out.proposal.ID, actor, errAnswered)
		}
	}
	return nil
}

// staleBase answers a proposal whose items were changed on the main line after it was read, and says true when it did. A change that looks as if it breaks something because the
// base it was written on is old is told so, not blamed on the change: the migration gate would say that the change breaks compatibility.
func (c *call) staleBase(ch *DefinitionChanges, p definitions.Proposal) bool {
	rep, err := ch.Svc.Conflicts(c.r.Context(), p.BranchID, nil)
	if err != nil || rep.BaseSetNo == rep.HeadSetNo {
		return false
	}
	var items []string
	for _, cf := range rep.Conflicts {
		if cf.Code == "changed_on_main" {
			items = append(items, cf.ItemID)
		}
	}
	if len(items) == 0 {
		return false
	}
	c.fail("stale.branch_behind_trunk", map[string]any{"base_set_no": rep.BaseSetNo, "head_set_no": rep.HeadSetNo, "items": items,
		"message": "the base of the change is stale: the items it changes were changed on the main line after it was read (the main line is at D-" + strconv.FormatInt(rep.HeadSetNo, 10) + ", the change was written on D-" + strconv.FormatInt(rep.BaseSetNo, 10) + ")",
		"fix":     "Read the items again, write the change on what is there now and send it again."})
	return true
}

// approveAndMerge approves the proposal as its author and merges it when it is approved and nothing waits in front of it.
func (c *call) approveAndMerge(ch *DefinitionChanges, out proposedChange, actor definitions.Actor) (proposedChange, error) {
	approved, err := c.approveStep(ch, out.proposal.ID, actor, out.proposal.ContentHash)
	var refused *definitions.ApprovalError
	switch {
	case errors.As(err, &refused):
		return out, nil // not the caller's to approve (the scope of the grants, an item that only the admin approves): it waits for the one who may
	case err != nil:
		return out, err
	}
	out.proposal = approved.(definitions.Proposal)
	if out.proposal.State != definitions.ProposalApproved {
		return out, nil
	}
	out.state = changeApproved
	return c.mergeOwn(ch, out, actor)
}

// mergeOwn merges the approved proposal of the caller, unless a proposal ahead of it in the queue changes the same items.
func (c *call) mergeOwn(ch *DefinitionChanges, out proposedChange, actor definitions.Actor) (proposedChange, error) {
	ctx := c.r.Context()
	if waits, err := ch.Svc.NextInQueue(ctx, out.proposal.ID); err != nil || len(waits) > 0 {
		return out, err
	}
	in := definitions.MergeInput{ProposalID: out.proposal.ID, Actor: actor, Check: ch.Check, Solo: c.s.soloApproval}
	if ch.Baseline != nil {
		in.Baseline = ch.Baseline()
	}
	if out.graded {
		need := out.risk.Need
		in.Need = &need
	}
	res, err := ch.Svc.Merge(ctx, in)
	if err != nil {
		return out, c.closeFailed(ch, out.proposal.ID, actor, err)
	}
	out.proposal, out.setNo, out.state = res.Proposal, res.Set.No, changeMerged
	c.audit("definition_merged", "proposal_id", res.Proposal.ID, "agent_run_id", actor.RunID, "on_behalf_of", actor.OnBehalfOf)
	c.noteMerged(ch, res, string(out.risk.Grade))
	return out, nil
}

// closeFailed closes the proposal of a step that failed, so that no branch is left behind by a call that was answered with a refusal, and gives the cause. A
// proposal the check of the merged set refuses is closed as rejected, any other as abandoned. An error the call has answered already stays answered.
func (c *call) closeFailed(ch *DefinitionChanges, proposalID string, actor definitions.Actor, cause error) error {
	reason := definitions.CloseAbandoned
	var checked *definitions.CheckFailedError
	if errors.As(cause, &checked) {
		reason = definitions.CloseRejected
	}
	if _, err := ch.Svc.Close(c.r.Context(), proposalID, actor, reason); err != nil {
		c.s.log.Warn("a proposal of a saved query could not be closed after a refusal", "proposal", proposalID, "error", err.Error(), "trace_id", c.trace)
	}
	return cause
}

// proposeSavedQuery saves a query or removes one by a proposal. It says false when the service keeps the saved queries in the table alone, and the caller
// saves them there.
func (c *call) proposeSavedQuery(svc QueryService, id string, in *SavedQueryInput) bool {
	pr, ok := svc.(SavedQueryProposer)
	if !ok {
		return false
	}
	var (
		plan SavedQueryPlan
		err  error
	)
	if in != nil {
		plan, err = pr.PlanSavedQuery(c.r.Context(), id, *in)
	} else {
		plan, err = pr.PlanDeleteSavedQuery(c.r.Context(), id)
	}
	if errors.Is(err, ErrSavedQueryNotProposed) {
		return false
	}
	if err != nil {
		c.queryError(err, "saved-query", id)
		return true
	}
	c.sendSavedQueryChange(svc, pr, plan, in == nil)
	return true
}

func (c *call) sendSavedQueryChange(svc QueryService, pr SavedQueryProposer, plan SavedQueryPlan, remove bool) {
	if c.answerWithoutProposal(svc, plan) {
		return
	}
	ch, ok := c.changes()
	if !ok {
		return
	}
	change := definitions.Change{ItemID: definitions.SavedQueryItemPrefix + plan.Name, Kind: definitions.KindSavedQuery, Name: plan.Name, SchemaVersion: 1, Body: plan.Body, Remove: plan.Remove}
	out, err := c.proposeChange(ch, branchTitle("saved-query/", plan.Name), plan.Title, []definitions.Change{change})
	if c.release != nil { // the change is made or refused: the definitions are let go before the table follows them
		c.release()
		c.release = nil
	}
	switch {
	case errors.Is(err, errAnswered):
		return
	case err != nil:
		c.changesFailed(err)
		return
	}
	event := "saved_query_saved"
	if remove {
		event = "saved_query_deleted"
	}
	c.audit(event, "query_id", plan.Name, "proposal_id", out.proposal.ID, "state", out.state, "risk_grade", string(out.risk.Grade))
	if out.state != changeMerged {
		c.w.Header().Set("Location", "/v1/proposals/"+out.proposal.ID)
		c.accepted(out.view(nil), map[string]any{})
		return
	}
	if err := pr.FollowSavedQueries(c.r.Context()); err != nil {
		c.s.log.Warn("the saved queries could not follow a merge", "proposal", out.proposal.ID, "error", err.Error(), "trace_id", c.trace)
	}
	c.answerMerged(svc, plan, out, remove)
}

// answerWithoutProposal answers a plan that makes no proposal: the removal of a row no item stands behind, which is deleted from the table, and a save of the
// content the query has already. It says whether it answered.
func (c *call) answerWithoutProposal(svc QueryService, plan SavedQueryPlan) bool {
	ctx := c.r.Context()
	if plan.Direct {
		if err := svc.DeleteSavedQuery(ctx, plan.Name, c.subject.ID); err != nil {
			c.queryError(err, "saved-query", plan.Name)
			return true
		}
		c.audit("saved_query_deleted", "query_id", plan.Name)
		c.ok(proposedChange{state: changeMerged}.view(nil), nil)
		return true
	}
	if !plan.Unchanged {
		return false
	}
	cur, err := svc.SavedQuery(ctx, plan.Name)
	if err != nil {
		c.queryError(err, "saved-query", plan.Name)
		return true
	}
	c.w.Header().Set("ETag", cur.ETag())
	c.ok(proposedChange{state: changeUnchanged}.view(c.savedQueryView(cur)), nil)
	return true
}

// answerMerged answers a save or a removal that is merged: the query as it is now, with the tag to change it by.
func (c *call) answerMerged(svc QueryService, plan SavedQueryPlan, out proposedChange, remove bool) {
	if remove {
		c.ok(out.view(nil), nil)
		return
	}
	cur, err := svc.SavedQuery(c.r.Context(), plan.Name)
	if err != nil {
		c.ok(out.view(nil), nil) // merged; the table has not followed yet and the next read has it
		return
	}
	c.w.Header().Set("ETag", cur.ETag())
	c.w.Header().Set("Location", "/v1/saved-queries/"+plan.Name)
	status := http.StatusOK
	if plan.New {
		status = http.StatusCreated
	}
	c.writeJSON(status, jsonMediaType, envelope{Data: out.view(c.savedQueryView(cur)), Meta: map[string]any{"trace_id": c.trace}})
}
