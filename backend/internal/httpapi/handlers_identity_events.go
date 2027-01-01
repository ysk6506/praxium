package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// The identity history of a KG (ADR-0242 decision 4, kg-model 10.4): what was merged, split and revived, and the revert of a merge, which is a proposal that decides the pair
// to be two things (the history is never rewound; the split is a new event).

// identityCursorGeneration is the generation the cursors of the list of events are issued at.
const identityCursorGeneration = "identity-events"

var identityListDef = &listDef{
	filters:   map[string][]string{"kind": {"equals"}, "object_id": {"equals"}, "cause": opsEqIn},
	sorts:     []string{"change_seq"},
	defSort:   []string{"-change_seq"},
	outFields: []string{"event_id", "kind", "change_seq", "object_type", "retired", "into", "links_moved", "revertible", "cause", "absorbed_keys"},
}

func identityEventRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/kgs/{kg}/identity-events", reader, (*call).listIdentityEvents),
		get("/v1/kgs/{kg}/identity-events/{event_id}", reader, (*call).getIdentityEvent),
		{method: http.MethodPost, path: "/v1/kgs/{kg}/identity-events/{event_id}:revert", roles: editors, handle: (*call).revertIdentityEvent,
			mux: "/v1/kgs/{kg}/identity-events/{event_action}"},
	}
}

// listIdentityEvents serves GET /v1/kgs/{kg}/identity-events: the newest first, the events whose two objects the caller reads.
func (c *call) listIdentityEvents() {
	if !c.graphReady() {
		return
	}
	lq, in, ok := c.identityListQuery()
	if !ok {
		return
	}
	res, p := c.v().read.IdentityEventList(c.r.Context(), c.request(), in)
	if p != nil {
		c.failProblem(p)
		return
	}
	items := make([]map[string]any, 0, len(res.Data.Items))
	for _, it := range res.Data.Items {
		items = append(items, project(c.v().read.IdentityEventView(it, false), lq.fields))
	}
	var next any
	if res.Data.Next != "" {
		next = encodeCursor(cursorBody{Gen: identityCursorGeneration, Query: lq.fingerprint(), ID: res.Data.Next})
	}
	meta := res.Meta
	total, relation := len(items), "eq"
	if next != nil {
		total, relation = total+1, "gte"
	}
	meta["result_complete"] = map[string]any{"total": total, "total_relation": relation, "returned": len(items), "truncated": false, "reason": nil, "next_cursor": next, "has_more": next != nil}
	c.readRecord("identity_events", nil, res.Count)
	c.s.readLimits.Read(c.subject.ID, res.Count)
	c.kgOK(items, meta)
}

// identityListQuery reads the query of the list of events: only the newest first is given, the filters and the page it goes on from.
func (c *call) identityListQuery() (*listQuery, kgread.IdentityEventListInput, bool) {
	var in kgread.IdentityEventListInput
	lq, fail := parseListQuery(c.r.URL.Query(), identityListDef)
	if fail != nil {
		c.fail(fail.code, fail.params)
		return nil, in, false
	}
	for _, k := range lq.sort {
		if k.field != "change_seq" || !k.desc {
			c.fail("invalid_input.sort_field_unknown", map[string]any{"field": k.field, "allowed": []string{"-change_seq"}})
			return nil, in, false
		}
	}
	in = kgread.IdentityEventListInput{Limit: lq.limit}
	for _, cond := range lq.filters {
		switch cond.field {
		case "kind":
			in.Kind = cond.values[0]
		case "object_id":
			in.ObjectID = cond.values[0]
		case "cause":
			in.Cause = func(v string) bool { return matchText(v, cond) }
		}
	}
	if lq.cursor != "" {
		cur, status := decodeCursor(lq.cursor, identityCursorGeneration, lq.fingerprint())
		if status != cursorOK {
			c.fail("invalid_input.cursor_invalid", nil)
			return nil, in, false
		}
		in.After = cur.ID
	}
	return lq, in, true
}

// getIdentityEvent serves GET /v1/kgs/{kg}/identity-events/{event_id}.
func (c *call) getIdentityEvent() {
	if !c.graphReady() {
		return
	}
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	res, p := c.v().read.IdentityEventGet(c.r.Context(), c.request(), c.r.PathValue("event_id"))
	if p != nil {
		c.failProblem(p)
		return
	}
	c.readRecord("identity_event", nil, res.Count)
	c.s.readLimits.Read(c.subject.ID, res.Count)
	c.kgOK(c.v().read.IdentityEventView(res.Data, true), res.Meta)
}

type revertBody struct {
	Reason string `json:"reason"`
	// KeyAssignments is not taken any more (ADR-0266): a body that has it is refused.
	KeyAssignments json.RawMessage `json:"key_assignments,omitempty"`
}

// revertIdentityEvent serves POST /v1/kgs/{kg}/identity-events/{event_id}:revert: the proposal that turns the pair of a merge into different. The merge is split when it is
// approved and the job applies it.
func (c *call) revertIdentityEvent() {
	id, ok := c.actionID("event_action", "revert")
	if !ok || !c.graphReady() {
		return
	}
	var body revertBody
	if !c.readIdempotent(&body) {
		return
	}
	if body.KeyAssignments != nil {
		c.fail("invalid_input.field", map[string]any{"field": "key_assignments", "reason": "removed"})
		return
	}
	res, p := c.v().read.IdentityRevertDraft(c.r.Context(), c.request(), id, body.Reason)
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
	out, ok := c.proposeRevert(id, draft, w)
	if !ok {
		return
	}
	c.answerDuplicateDecision(out, w, draft)
}

// proposeRevert proposes the change of a revert; a revert of what is held already changes nothing.
func (c *call) proposeRevert(id string, draft kgread.DuplicateDraft, w *duplicateWrite) (proposedChange, bool) {
	out := proposedChange{state: changeUnchanged}
	if w.same {
		return out, true
	}
	out, err := c.proposeChange(w.ch, branchTitle("duplicates/", draft.TypeName), "Revert a merge of "+draft.TypeName, w.plan.Changes)
	if c.release != nil {
		c.release()
		c.release = nil
	}
	switch {
	case errors.Is(err, errAnswered):
		return out, false
	case err != nil:
		c.changesFailed(err)
		return out, false
	}
	c.audit("duplicate_decision_proposed", "kg", c.r.PathValue("kg"), "proposal_id", out.proposal.ID, "identity_event", id, "pair", draft.Row.Pair, "verdict", draft.Row.Verdict,
		"reason_length", utf8.RuneCountInString(draft.Row.Reason), "state", out.state)
	return out, true
}
