package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The decision of a person about a candidate (ADR-0242 decisions 3 and 5): the route makes the row of the exceptions of the type and puts it through the one write
// flow of the definitions (ADR-0245: check, proposal, approval, merge). A person never writes the item by hand.

type duplicateDecisionBody struct {
	Verdict  string `json:"verdict"`
	Survivor string `json:"survivor"`
	Reason   string `json:"reason"`
}

// proposeDuplicateDecision serves POST /v1/kgs/{kg}/duplicate-candidates/{candidate_id}:propose.
func (c *call) proposeDuplicateDecision() {
	id, ok := c.actionID("candidate_action", "propose")
	if !ok || !c.graphReady() {
		return
	}
	var body duplicateDecisionBody
	if !c.readIdempotent(&body) {
		return
	}
	res, p := c.v().read.DuplicateDraft(c.r.Context(), c.request(), id, kgread.DuplicateDecision{Verdict: body.Verdict, Survivor: body.Survivor, Reason: body.Reason})
	if p != nil {
		c.failProblem(p)
		return
	}
	draft := res.Data
	if !c.s.authz.Decide(c.subject, access.AbilityEditDefinitions, access.Target{Kind: access.MemberType, ID: draft.TypeName}).Allowed {
		c.fail("permission.not_in_scope", map[string]any{"reason": "type_scope", "object_type": draft.TypeName})
		return
	}
	w, ok := c.duplicateWrite(draft)
	if !ok {
		return
	}
	var out proposedChange
	if w.same {
		out = proposedChange{state: changeUnchanged}
	} else {
		var err error
		out, err = c.proposeChange(w.ch, branchTitle("duplicates/", draft.TypeName), "Decision about a pair of "+draft.TypeName, w.plan.Changes)
		if c.release != nil {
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
		c.audit("duplicate_decision_proposed", "kg", c.r.PathValue("kg"), "proposal_id", out.proposal.ID, "candidate_id", id, "pair", draft.Row.Pair, "verdict", draft.Row.Verdict,
			"reason_length", utf8.RuneCountInString(draft.Row.Reason), "state", out.state)
	}
	c.answerDuplicateDecision(out, w, draft)
}

// duplicateWrite is the plan of the item of the exceptions with the row of the decision put in it.
type duplicateWrite struct {
	ch   *DefinitionChanges
	plan DefinitionPlan
	same bool
}

// duplicateWrite makes the document of the item (the head's rows and the row of the decision) and has the kind check it. It answers and says false for a document that is wrong.
func (c *call) duplicateWrite(draft kgread.DuplicateDraft) (*duplicateWrite, bool) {
	dk, ok := c.kinds()
	if !ok {
		return nil, false
	}
	info, ok := c.kindInfo(dk, definitions.KindIdentityExceptions)
	if !ok {
		return nil, false
	}
	ch, ok := c.changes()
	if !ok {
		return nil, false
	}
	cur, exists, err := c.headRevisionOf(ch, info, draft.TypeName)
	if err != nil {
		c.changesFailed(err)
		return nil, false
	}
	var body []byte
	if exists {
		body = cur.Body
	}
	edit, err := kgread.EditExceptions(body, exists, draft)
	if err != nil {
		c.changesFailed(err)
		return nil, false
	}
	plan, err := dk.Plan(c.r.Context(), definitions.KindIdentityExceptions, draft.TypeName, json.RawMessage(edit.Body), false)
	if err != nil {
		c.planFailed(err, definitions.KindIdentityExceptions, draft.TypeName)
		return nil, false
	}
	if len(plan.Problems) > 0 {
		c.failProblem(&kgread.Problem{Code: "invalid_input.field", Fields: problemFields(plan.Problems)})
		return nil, false
	}
	return &duplicateWrite{ch: ch, plan: plan, same: edit.Unchanged}, true
}

// answerDuplicateDecision answers where the proposal stands, with what the check of the proposal found (the dry run) and what the merge would do.
func (c *call) answerDuplicateDecision(out proposedChange, w *duplicateWrite, draft kgread.DuplicateDraft) {
	data := out.viewAs("item", nil)
	data["candidate_id"], data["pair"], data["verdict"] = draft.Item.Candidate.ID, draft.Row.Pair, draft.Row.Verdict
	data["merge_preview"] = draft.Preview
	data["dry_run"] = c.duplicateDryRun(w, out)
	switch out.state {
	case changeUnchanged:
		c.ok(data, nil)
	case changeMerged:
		c.w.Header().Set("Location", "/v1/proposals/"+out.proposal.ID)
		c.writeJSON(http.StatusCreated, jsonMediaType, envelope{Data: data, Meta: map[string]any{"trace_id": c.trace}})
	default:
		c.w.Header().Set("Location", "/v1/proposals/"+out.proposal.ID)
		c.accepted(data, map[string]any{})
	}
}

// duplicateDryRun is the summary of the difference the dry run of the proposal found: how many items it adds, changes and removes and what it does to the KG. It is empty
// for a decision that changes nothing and for a proposal that is merged.
func (c *call) duplicateDryRun(w *duplicateWrite, out proposedChange) map[string]any {
	empty := map[string]any{"adds": 0, "modifies": 0, "removes": 0, "kg_effect": "none"}
	if out.proposal.ID == "" || out.state == changeUnchanged || out.state == changeMerged {
		return empty
	}
	ans, has, ok := c.dryRun(w.ch, out.proposal, false)
	if !ok || !has {
		return empty
	}
	d := ans.DryRun
	return map[string]any{"adds": d.Adds, "modifies": d.Modifies, "removes": d.Removes, "kg_effect": d.KGEffect}
}

// decisionRow is a pair that a proposal decides to be the same: the type, the candidate the row was drawn from and the two objects.
type decisionRow struct {
	typeName, evidenceRef string
	pair                  []string
}

// decisionRows are the pairs that a proposal adds or changes in the exceptions of the identity of a type (ADR-0242): the rows of the "same" decisions it makes.
func (c *call) decisionRows(ch *DefinitionChanges, b definitions.Branch) ([]decisionRow, error) {
	var out []decisionRow
	for _, e := range b.Entries {
		if e.Kind != definitions.KindIdentityExceptions || e.Op == definitions.OpRemove {
			continue
		}
		var base []byte
		rev, found, err := c.headRevision(ch, e.ItemID)
		if err != nil {
			return nil, err
		}
		if found {
			base = rev.Body
		}
		typeName, rows := kgread.SameRows(base, e.Body)
		for _, row := range rows {
			out = append(out, decisionRow{typeName: typeName, evidenceRef: row.EvidenceRef, pair: row.Pair})
		}
	}
	return out, nil
}

// duplicateApprovalOK judges the approval of a proposal that decides pairs to be the same (ADR-0242 decision 4): the approver reads both objects of each pair the proposal
// adds or changes. A proposal of no such row is not judged. It answers a caller who may not approve and says false.
func (c *call) duplicateApprovalOK(ch *DefinitionChanges, p definitions.Proposal) bool {
	b, err := ch.Svc.Branch(c.r.Context(), p.BranchID)
	if err != nil {
		c.changesFailed(err)
		return false
	}
	rows, err := c.decisionRows(ch, b)
	if err != nil {
		c.changesFailed(err)
		return false
	}
	for _, row := range rows {
		if !c.pairReadable(c.r.Context(), row.typeName, row.evidenceRef, row.pair) {
			return false
		}
	}
	return true
}

// proposalHidden says that the caller may not see a proposal: it decides pairs of a KG or of a type that the caller does not read, so that its title, its items and its
// existence are no more the caller's than the objects are. An answer that cannot be told hides it. Every other proposal is seen by whoever reads the proposals.
func (c *call) proposalHidden(ch *DefinitionChanges, p definitions.Proposal) bool {
	b, err := ch.Svc.Branch(c.r.Context(), p.BranchID)
	return err != nil || c.branchHidden(ch, b)
}

// readableBranch gives the branch, or the error of one that is not there when the caller does not read what it decides: the same as for an id that is none.
func (c *call) readableBranch(ch *DefinitionChanges, id string) (definitions.Branch, error) {
	b, err := ch.Svc.Branch(c.r.Context(), id)
	if err == nil && c.branchHidden(ch, b) {
		err = kernel.Errorf(kernel.CodeNotFound, "there is no branch %q", id)
	}
	return b, err
}

// branchHidden is proposalHidden for a branch, which holds the same rows.
func (c *call) branchHidden(ch *DefinitionChanges, b definitions.Branch) bool {
	rows, err := c.decisionRows(ch, b)
	if err != nil {
		return true
	}
	ctx := c.r.Context()
	for _, row := range rows {
		req := c.request()
		req.KG = c.v().read.DecisionKG(ctx, row.evidenceRef)
		if !c.v().read.ReadsType(ctx, req, row.typeName) {
			return true
		}
	}
	return false
}

// visibleProposal reads a proposal for a caller: one that is not there and one that the caller may not see are answered the same (a 404), so that the answer does not say
// which of the two it is.
func (c *call) visibleProposal(ch *DefinitionChanges, id string) (definitions.Proposal, bool) {
	p, err := ch.Svc.Proposal(c.r.Context(), id)
	if err == nil && c.proposalHidden(ch, p) {
		err = kernel.Errorf(kernel.CodeNotFound, "there is no proposal %q", id)
	}
	if err != nil {
		c.changesFailed(err)
		return definitions.Proposal{}, false
	}
	return p, true
}

// pairReadable judges one pair of a decision: the approver reads both objects of it. It answers the caller who does not and says false.
func (c *call) pairReadable(ctx context.Context, typeName string, evidenceRef string, pair []string) bool {
	// the route of an approval is a route of the proposal and has no KG in its path: the KG is the one the decision is about
	req := c.request()
	req.KG = c.v().read.DecisionKG(ctx, evidenceRef)
	blocker, prob := c.v().read.DuplicateApprovalGate(ctx, req, typeName, pair)
	if prob != nil && unseen(prob) {
		// a KG, or an object of it, that the caller cannot see is one it cannot read: say that, and not the id of the KG that the caller was never told
		blocker, prob = kgread.BlockerCannotReadBoth, nil
	}
	if prob != nil {
		c.failProblem(prob)
		return false
	}
	if blocker != "" {
		params := map[string]any{"blockers": []string{blocker}, "message": duplicateBlockerMessage(blocker)}
		if c.v().read.ReadsType(ctx, req, typeName) {
			params["object_type"] = typeName // a type that the caller reads; one it does not is not named
		}
		c.fail("blocked.proposal", params)
		return false
	}
	return true
}

// unseen says that a problem is the answer for something the caller may not see: a KG or an object that is not there for it, or one it has no right in.
func unseen(p *kgread.Problem) bool {
	return strings.HasPrefix(p.Code, "not_found.") || strings.HasPrefix(p.Code, "permission.")
}

// duplicateBlockerMessage says what a person does about the blocker of the approval of a decision that two objects are one.
func duplicateBlockerMessage(blocker string) string {
	if blocker == kgread.BlockerScopeWidens {
		return "the approval of this decision needs a reader who covers the scope of both objects: ask an approver whose read covers both"
	}
	return "the approver has to read both objects of the pair to approve the decision that they are one: ask an approver who reads both"
}
