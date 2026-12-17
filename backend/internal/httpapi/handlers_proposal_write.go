package httpapi

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// Several definitions in one proposal (ADR-0245, REQ-1506). The routes of a kind change one item; POST /v1/proposals changes as many as the caller names, of any
// of the seven kinds, in one proposal, so that a source and the mapping that reads it are reviewed and merged together. Both go the one way: the items are
// checked (the shape of each, the whole set compiled, no value of a secret), the change goes in a proposal that is put in review and graded, and the policy of
// the server (solo_approval) says whether the caller approves it. POST /v1/proposals:validate checks without storing.

func proposalWriteRoutes() []routeSpec {
	return []routeSpec{
		post("/v1/proposals", editors, (*call).createProposal),
		post("/v1/proposals:validate", reader, (*call).validateProposal),
	}
}

// proposalWriteBody is the body of POST /v1/proposals and :validate. The run and the person an agent acts for are taken here and in no other write.
type proposalWriteBody struct {
	Title string     `json:"title"`
	Items []itemBody `json:"items"`
	actorFields
}

// itemsPlan is what the items of a body make of the definitions.
type itemsPlan struct {
	changes  []definitions.Change
	verdicts []ItemVerdict
	problems []ItemProblem
	omitted  int
	// connection says a source is reached in another way (or removed): the caller needs run_sources.
	connection []string
	notices    []ItemProblem
	names      []string
	kinds      []string
	// ch is the definitions, opened when an item of another kind has to be held to the head (the call holds them until it answers).
	ch *DefinitionChanges
}

// isDocumentKind says the kind is one the service of the sources and mappings plans.
func isDocumentKind(it itemBody) bool {
	return it.Kind == kindSource || it.Kind == kindMapping || (it.Kind == "" && it.ItemID != "")
}

// emptyItems answers a change that changes no item: there is nothing to check or store.
func (c *call) emptyItems(n int) bool {
	if n == 0 {
		c.fail("invalid_input.field_required", map[string]any{"field": "items"}, field("/items", "invalid_input.field_required", map[string]any{}))
		return true
	}
	return false
}

// planItems reads every item of a body: the documents of the sources and mappings by the service that holds them, the others by their kind. It judges as a
// write does; what is wrong is in the plan, and an error of the call is one that no document causes (the service of the items has none, the definitions cannot
// be opened). check says the call only checks: the service of the items then tells every problem instead of refusing with the first.
func (c *call) planItems(body proposalWriteBody, check bool) (*itemsPlan, bool) {
	ctx := c.r.Context()
	out := &itemsPlan{}
	docs := make([]ItemInput, len(body.Items))
	anyDoc := false
	for i, it := range body.Items {
		docs[i] = ItemInput{ItemID: it.ItemID, IfMatch: it.IfMatch, Kind: it.Kind, Name: it.Name, Body: it.Body, Remove: it.Remove, Elsewhere: !isDocumentKind(it)}
		anyDoc = anyDoc || !docs[i].Elsewhere
	}
	kindChanges := map[int]DefinitionPlan{}
	if !c.planKindItems(body.Items, out, kindChanges) {
		return nil, false
	}
	var planned ItemsPlanned
	if anyDoc {
		svc, ok := c.itemsService()
		if !ok {
			return nil, false
		}
		in := ItemsInput{Message: body.Title, Items: docs}
		if check {
			v, err := svc.Check(ctx, in)
			if err != nil {
				c.itemsError(err)
				return nil, false
			}
			out.problems, out.omitted = append(out.problems, v.Problems...), v.Omitted
			planned.Items = v.Items
		} else if len(out.problems) == 0 {
			run := c.s.authz.Decide(c.subject, access.AbilityRunSources, access.Target{Kind: "definition-item"})
			var err error
			if planned, err = svc.Plan(ctx, in, ItemsWho{ID: c.subject.ID, AllowConnection: run.Allowed}); err != nil {
				c.itemsError(err)
				return nil, false
			}
		}
	}
	out.verdicts = make([]ItemVerdict, len(body.Items))
	for _, v := range planned.Items {
		out.verdicts[v.Item] = v
		if v.Change == "connection" {
			out.connection = append(out.connection, v.Reasons...)
		}
	}
	return out, c.collectChanges(body.Items, out, planned, kindChanges)
}

// planKindItems plans the items that are not the documents of a source or a mapping, each by its kind, and finds the problems of their documents.
func (c *call) planKindItems(items []itemBody, out *itemsPlan, plans map[int]DefinitionPlan) bool {
	var dk DefinitionKinds
	for i, it := range items {
		if isDocumentKind(it) {
			continue
		}
		if dk == nil {
			var ok bool
			if dk, ok = c.kinds(); !ok {
				return false
			}
		}
		if p, wrong := c.shapeOfKindItem(dk, i, it); wrong {
			out.problems = append(out.problems, p)
			continue
		}
		plan, err := dk.Plan(c.r.Context(), it.Kind, it.Name, it.Body, it.Remove)
		if err != nil {
			c.planFailed(err, it.Kind, it.Name)
			return false
		}
		for _, n := range plan.Notices {
			out.notices = append(out.notices, ItemProblem{Item: i, Pointer: itemPointer(i, "body") + n.Pointer, Code: n.Code, Params: map[string]any{"item": i}, Message: n.Message})
		}
		for _, p := range plan.Problems {
			params := map[string]any{"item": i}
			for k, v := range p.Params {
				params[k] = v
			}
			out.problems = append(out.problems, ItemProblem{Item: i, Pointer: itemPointer(i, "body") + p.Pointer, Code: p.Code, Params: params, Message: p.Message})
		}
		plans[i] = plan
	}
	return true
}

// shapeOfKindItem says what is wrong in the way an item of another kind is put: a kind that is none, a removal with a document, a write without one.
func (c *call) shapeOfKindItem(dk DefinitionKinds, i int, it itemBody) (ItemProblem, bool) {
	switch {
	case !c.knownKind(dk, it.Kind):
		return ItemProblem{Item: i, Pointer: itemPointer(i, "kind"), Code: "invalid_input.field_format", Params: map[string]any{"expected": "a kind of definition", "item": i},
			Message: "the kind is not one of the kinds of definition"}, true
	case it.Remove && len(it.Body) > 0:
		return ItemProblem{Item: i, Pointer: itemPointer(i, "body"), Code: "invalid_input.field", Params: map[string]any{"reason": "remove_has_body", "item": i},
			Message: "an item that is removed has no document"}, true
	case !it.Remove && len(it.Body) == 0:
		return ItemProblem{Item: i, Pointer: itemPointer(i, "body"), Code: "invalid_input.field_required", Params: map[string]any{"item": i}, Message: "an item is stored with its whole document"}, true
	}
	return ItemProblem{}, false
}

func (c *call) knownKind(dk DefinitionKinds, kind string) bool {
	_, ok := c.kindInfoQuiet(dk, kind)
	return ok
}

func itemPointer(i int, name string) string { return fmt.Sprintf("/items/%d/%s", i, name) }

// kindInfoQuiet finds a kind by its name and answers nothing when it is not one.
func (c *call) kindInfoQuiet(dk DefinitionKinds, kind string) (DefinitionKindInfo, bool) {
	for _, k := range dk.Kinds() {
		if k.Name == kind {
			return k, true
		}
	}
	return DefinitionKindInfo{}, false
}

// collectChanges puts the changes of the items in the order of the request, holds the items of the other kinds to the revision the caller read and tells
// what each item is.
func (c *call) collectChanges(items []itemBody, out *itemsPlan, planned ItemsPlanned, plans map[int]DefinitionPlan) bool {
	docNext := 0
	for i, it := range items {
		plan, isKind := plans[i]
		if !isKind {
			if isDocumentKind(it) {
				// the service of the items gives one change for each document it planned, in the order of the request
				if docNext < len(planned.Changes) && out.verdicts[i].Status != "unchanged" {
					out.changes = append(out.changes, planned.Changes[docNext])
				}
				docNext++
				out.names, out.kinds = append(out.names, out.verdicts[i].Name), append(out.kinds, out.verdicts[i].Kind)
			}
			continue
		}
		if len(plan.Changes) == 0 && !it.Remove {
			continue
		}
		if out.ch == nil {
			var ok bool
			if out.ch, ok = c.changes(); !ok {
				return false
			}
		}
		out.connection = append(out.connection, plan.Connection...)
		c.holdKindItem(out.ch, items[i], i, plan, out)
	}
	return true
}

// holdKindItem holds an item of another kind to what the head has: an item that exists is changed with the tag it was read with, one that does not exist
// cannot be removed, and a document that is the one the head holds makes no change.
func (c *call) holdKindItem(ch *DefinitionChanges, it itemBody, i int, plan DefinitionPlan, out *itemsPlan) {
	info, _ := c.kindInfoQuiet(c.s.defKinds, it.Kind)
	cur, exists, err := c.headRevisionOf(ch, info, plan.Name)
	v := ItemVerdict{Item: i, ItemID: info.Prefix + plan.Name, Kind: it.Kind, Name: plan.Name, Status: "new", Change: "definition", Reasons: []string{}}
	if p, wrong := heldProblem(it, i, plan.Name, cur, exists, err); wrong {
		if p.Code == "conflict.version_mismatch" {
			p.Changed = c.changedSinceRead(ch, cur.ItemID, it.IfMatch, cur.RevNo)
		}
		out.problems = append(out.problems, p)
	}
	if exists {
		v.ItemID, v.Status, v.Revision, v.ContentHash = cur.ItemID, "changed", cur.RevNo, cur.ContentHash
	}
	switch {
	case it.Remove:
		v.Status = "removed"
	case exists && sameAsHead(plan.Changes, cur.ItemID, cur):
		v.Status = "unchanged"
	}
	out.verdicts[i] = v
	out.names, out.kinds = append(out.names, plan.Name), append(out.kinds, it.Kind)
	if v.Status != "unchanged" {
		out.changes = append(out.changes, plan.Changes...)
	}
}

// heldProblem is what is wrong in an item against the head: an item that is not there cannot be removed, and one that is there is changed with the tag it was
// read with.
func heldProblem(it itemBody, i int, name string, cur definitions.Revision, exists bool, err error) (ItemProblem, bool) {
	switch {
	case err != nil:
		return ItemProblem{Item: i, Pointer: itemPointer(i, "name"), Code: "server.internal", Params: map[string]any{"item": i}, Message: err.Error()}, true
	case !exists && it.Remove:
		return ItemProblem{Item: i, Pointer: itemPointer(i, "name"), Code: "not_found.resource", Params: map[string]any{"resource": it.Kind, "id": name, "item": i},
			Message: "the head of the definitions has no such item"}, true
	case exists && it.IfMatch == "":
		return ItemProblem{Item: i, Pointer: itemPointer(i, "if_match"), Code: "invalid_input.field_required", Params: map[string]any{"item": i},
			Message: "an item that exists is stored with the tag it was read with"}, true
	case exists && it.IfMatch != ItemETag(cur.RevNo):
		return ItemProblem{Item: i, Pointer: itemPointer(i, "if_match"), Code: "conflict.version_mismatch",
			Params: map[string]any{"item": i, "item_id": cur.ItemID, "current_etag": ItemETag(cur.RevNo)}, Message: "the item has a newer revision than the one that was read"}, true
	}
	return ItemProblem{}, false
}

// verdictViews are what each item of a body is, in the order of the body.
func verdictViews(vs []ItemVerdict) []map[string]any {
	out := make([]map[string]any, 0, len(vs))
	for _, v := range vs {
		out = append(out, verdictView(v))
	}
	return out
}

// validateProposal serves POST /v1/proposals:validate: the judgement of a write, nothing stored and no request to any source, so the role that reads is
// enough. A change that is wrong is a 200 that lists the problems, not an error of the call.
func (c *call) validateProposal() {
	var body proposalWriteBody
	if !c.readBody(&body) || c.emptyItems(len(body.Items)) {
		return
	}
	plan, ok := c.planItems(body, true)
	if !ok {
		return
	}
	edit := c.s.authz.Decide(c.subject, access.AbilityEditDefinitions, access.Target{Kind: "definition-item"})
	run := c.s.authz.Decide(c.subject, access.AbilityRunSources, access.Target{Kind: "definition-item"})
	views := verdictViews(plan.verdicts)
	for i, v := range plan.verdicts {
		views[i]["allowed"] = edit.Allowed && (v.Change != "connection" || run.Allowed)
	}
	if len(plan.problems) > maxProposalProblems {
		plan.omitted += len(plan.problems) - maxProposalProblems
		plan.problems = plan.problems[:maxProposalProblems]
	}
	c.ok(map[string]any{"valid": len(plan.problems) == 0, "problems": problemViews(plan.problems), "notices": problemViews(plan.notices), "omitted": plan.omitted, "items": views}, nil)
}

// maxProposalProblems is the most problems a check lists.
const maxProposalProblems = 100

// createProposal serves POST /v1/proposals: the items are one change of the definitions that goes in one proposal.
func (c *call) createProposal() {
	var body proposalWriteBody
	if !c.readIdempotent(&body) || c.emptyItems(len(body.Items)) {
		return
	}
	plan, ok := c.planItems(body, false)
	if !ok {
		return
	}
	if len(plan.problems) > 0 {
		c.failProposal(plan)
		return
	}
	if !c.mayChangeConnection(plan.connection) {
		return
	}
	if len(plan.changes) == 0 {
		c.answerProposal(proposedChange{state: changeUnchanged}, plan)
		return
	}
	ch, ok := c.changesFor(plan)
	if !ok {
		return
	}
	out, err := c.proposeChangeBy(ch, branchTitle("changes/", plan.names[0]), body.titleOr(plan), plan.changes, body.OnBehalfOf, body.AgentRunID)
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
	c.audit("definitions_proposed", "proposal_id", out.proposal.ID, "state", out.state, "kinds", plan.kinds, "names", plan.names, "risk_grade", string(out.risk.Grade),
		"connection_change", len(plan.connection) > 0, "agent_run_id", body.AgentRunID, "on_behalf_of", body.OnBehalfOf)
	c.answerProposal(out, plan)
}

// changesFor is the changes service the plan found, or the server's own. It says false when it has answered that there is none.
func (c *call) changesFor(plan *itemsPlan) (*DefinitionChanges, bool) {
	if plan.ch != nil {
		return plan.ch, true
	}
	return c.changes()
}

// answerProposal says where a proposal of several items stands: merged is a 201, a proposal that waits a 202 (Location is the proposal).
func (c *call) answerProposal(out proposedChange, plan *itemsPlan) {
	data := out.viewAs("item", nil)
	data["items"] = verdictViews(plan.verdicts)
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

// failProposal answers a change whose items are wrong. The first kind of refusal that has a status of its own is answered with it: a tag that is not the
// current one is a conflict, an item that is not there is not found; the rest are problems of the request.
func (c *call) failProposal(plan *itemsPlan) {
	for _, p := range plan.problems {
		switch p.Code {
		case "conflict.version_mismatch":
			c.w.Header().Set("ETag", fmt.Sprint(p.Params["current_etag"]))
			c.failWith("conflict.version_mismatch", map[string]any{"item": p.Item, "item_id": p.Params["item_id"], "current_etag": p.Params["current_etag"]}, p.Changed, nil)
			return
		}
	}
	params := map[string]any{}
	if plan.omitted > 0 {
		params["omitted"] = plan.omitted
	}
	c.failProblem(&kgread.Problem{Code: "invalid_input.field", Params: params, Fields: proposalProblemFields(plan.problems)})
}

func proposalProblemFields(ps []ItemProblem) []kgread.FieldError {
	out := make([]kgread.FieldError, 0, len(ps))
	for _, p := range ps {
		out = append(out, kgread.FieldError{Pointer: p.Pointer, Code: p.Code, Params: problemParams(p)})
	}
	return out
}

// titleOr is the title the caller gave, or the one the items make.
func (b proposalWriteBody) titleOr(plan *itemsPlan) string {
	if b.Title != "" {
		return b.Title
	}
	return proposalTitle(plan.kinds, plan.names)
}

// proposalTitle is the title of a proposal of several definitions that the caller gave none to.
func proposalTitle(kinds, names []string) string {
	if len(names) == 1 {
		return kinds[0] + " " + names[0]
	}
	return fmt.Sprintf("%d definitions: %s and others", len(names), names[0])
}

// checkBranchChanges judges the documents of a batch of a branch as every write does: the shape of each document by its kind (a source or a mapping by the service
// that holds them, no value of a secret), and run_sources for a change of how a source is reached. The set the batch makes is judged whole when the proposal is
// checked, as the branch may be put together by several batches. It answers a batch that is wrong and says false.
func (c *call) checkBranchChanges(changes []definitions.Change) bool {
	problems, docs, at, ok := c.judgeBranchKinds(changes)
	if !ok {
		return false
	}
	if len(problems) > 0 {
		c.failProblem(&kgread.Problem{Code: "invalid_input.field", Fields: proposalProblemFields(problems)})
		return false
	}
	if len(docs) == 0 || c.s.items == nil {
		return true
	}
	planned, err := c.s.items.Plan(c.r.Context(), ItemsInput{ByName: true, DocumentsOnly: true, Items: docs}, ItemsWho{ID: c.subject.ID, AllowConnection: true})
	if err != nil {
		c.itemsErrorAt(err, at)
		return false
	}
	var reasons []string
	for _, v := range planned.Items {
		if v.Change == "connection" {
			reasons = append(reasons, v.Reasons...)
		}
	}
	return c.mayChangeConnection(reasons)
}

// judgeBranchKinds judges the kinds the definitions service of the kinds holds, and sets aside the sources and mappings (docs, and where each is in the batch).
// It says false when it has answered a failure.
func (c *call) judgeBranchKinds(changes []definitions.Change) (problems []ItemProblem, docs []ItemInput, at []int, ok bool) {
	for i, ch := range changes {
		if ch.Remove || len(ch.Body) == 0 {
			continue
		}
		if ch.Kind == kindSource || ch.Kind == kindMapping {
			docs, at = append(docs, ItemInput{ItemID: ch.ItemID, Kind: ch.Kind, Name: ch.Name, Body: ch.Body}), append(at, i)
			continue
		}
		if c.s.defKinds == nil || !c.knownKind(c.s.defKinds, ch.Kind) {
			continue
		}
		plan, err := c.s.defKinds.Plan(c.r.Context(), ch.Kind, ch.Name, ch.Body, false)
		if err != nil {
			c.planFailed(err, ch.Kind, ch.Name)
			return nil, nil, nil, false
		}
		for _, p := range plan.Problems {
			problems = append(problems, ItemProblem{Item: i, Pointer: fmt.Sprintf("/changes/%d/body", i) + p.Pointer, Code: p.Code, Params: map[string]any{"item": i}, Message: p.Message})
		}
	}
	return problems, docs, at, true
}
