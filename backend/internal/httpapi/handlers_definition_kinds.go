package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// kindRoute is a kind of definition and the routes that write it: the path of its collection and the name of the wildcard of one item.
type kindRoute struct {
	kind, collection, param string
	// readOne says the routes serve GET of one item (the edge definitions have it already, with the saved queries').
	readOne bool
	// list says the routes serve the list of the items (an overlay has no other list).
	list bool
}

var kindRoutes = []kindRoute{
	{definitions.KindObjective, "/v1/objectives", "objective_id", true, false},
	{definitions.KindAlertRule, "/v1/alert-rules", "rule_id", true, false},
	{definitions.KindEdgeDefinition, "/v1/edge-definitions", "edge_id", false, false},
	{model.OverlayKind, "/v1/type-overlays", "target_id", true, true},
}

func definitionKindRoutes() []routeSpec {
	specs := []routeSpec{
		get("/v1/catalog/{catalog_name}", authed, (*call).getCatalog),
		get("/v1/definition-items/{item_id}/revisions", reader, (*call).listItemRevisions),
		get("/v1/definition-items/{item_id}/revisions/{revision}", reader, (*call).getItemRevision),
		get("/v1/definition-items/{item_id}/diff", reader, (*call).diffItemRevisions),
	}
	for _, k := range kindRoutes {
		k := k
		item := k.collection + "/{" + k.param + "}"
		specs = append(specs,
			post(k.collection, editors, func(c *call) { c.writeKind(k, opCreate) }),
			post(k.collection+":validate", reader, func(c *call) { c.validateKind(k) }),
			routeSpec{method: http.MethodPut, path: item, roles: editors, handle: func(c *call) { c.writeKind(k, opReplace) }},
			routeSpec{method: http.MethodDelete, path: item, roles: editors, handle: func(c *call) { c.writeKind(k, opDelete) }},
		)
		if k.readOne {
			specs = append(specs, get(item, reader, func(c *call) { c.readKind(k) }))
		}
		if k.list && k.collection != "" {
			specs = append(specs, get(k.collection, reader, func(c *call) { c.listKind(k) }))
		}
	}
	return specs
}

const (
	opCreate  = "create"
	opReplace = "replace"
	opDelete  = "delete"
)

// kindSet answers a server that has no kinds to write (not started with a definition store).
func (c *call) kinds() (DefinitionKinds, bool) {
	if c.s.defKinds == nil {
		c.featureOff(featureChanges)
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.defKinds, true
}

func (c *call) kindInfo(dk DefinitionKinds, kind string) (DefinitionKindInfo, bool) {
	for _, k := range dk.Kinds() {
		if k.Name == kind {
			return k, true
		}
	}
	c.notFound("route", c.r.URL.Path)
	return DefinitionKindInfo{}, false
}

// problemFields are the problems of a document as the fields of the answer of a refused call.
func problemFields(ps []DocProblem) []kgread.FieldError {
	out := make([]kgread.FieldError, 0, len(ps))
	for _, p := range ps {
		params := map[string]any{}
		for k, v := range p.Params {
			params[k] = v
		}
		if p.Message != "" {
			params["message"] = p.Message
		}
		out = append(out, kgread.FieldError{Pointer: p.Pointer, Code: p.Code, Params: params})
	}
	return out
}

func problemViewsOf(ps []DocProblem) []map[string]any {
	out := make([]map[string]any, 0, len(ps))
	for _, p := range ps {
		params := p.Params
		if params == nil {
			params = map[string]any{}
		}
		out = append(out, map[string]any{"pointer": p.Pointer, "code": p.Code, "params": params, "message": p.Message})
	}
	return out
}

// readDocument reads the body of a write: the whole document, as it came.
func (c *call) readDocument(create bool) (json.RawMessage, bool) {
	var raw json.RawMessage
	read := c.readBody
	if create {
		read = c.readIdempotent
	}
	if !read(&raw) {
		return nil, false
	}
	if len(raw) == 0 {
		c.fail("invalid_input.field", map[string]any{"message": "the body is the document, and it is empty"}, field("", "invalid_input.field_required", map[string]any{}))
		return nil, false
	}
	return raw, true
}

// validateKind serves POST {collection}:validate: the document is checked as a write checks it, and nothing is stored.
func (c *call) validateKind(k kindRoute) {
	dk, ok := c.kinds()
	if !ok {
		return
	}
	raw, ok := c.readDocument(false)
	if !ok {
		return
	}
	plan, err := dk.Plan(c.r.Context(), k.kind, "", raw, false)
	if err != nil {
		c.changesFailed(err)
		return
	}
	info, _ := c.kindInfo(dk, k.kind)
	var itemID any
	if plan.Name != "" {
		itemID = info.Prefix + plan.Name
	}
	c.ok(map[string]any{"valid": len(plan.Problems) == 0, "kind": k.kind, "name": textOrNil(plan.Name), "item_id": itemID, "problems": problemViewsOf(plan.Problems)}, nil)
}

// headRevision is the revision of an item the head of the definitions holds, with its document; false when the head has no such item.
func (c *call) headRevision(ch *DefinitionChanges, itemID string) (definitions.Revision, bool, error) {
	ctx := c.r.Context()
	set, has, err := ch.Svc.Head(ctx)
	if err != nil || !has {
		return definitions.Revision{}, false, err
	}
	for _, e := range set.Entries {
		if e.ItemID != itemID {
			continue
		}
		revs, err := ch.Svc.ItemHistory(ctx, itemID)
		if err != nil {
			return definitions.Revision{}, false, err
		}
		for _, r := range revs {
			if r.RevNo == e.RevNo {
				return r, true, nil
			}
		}
	}
	return definitions.Revision{}, false, nil
}

func kindItemView(info DefinitionKindInfo, name string, r definitions.Revision) map[string]any {
	return map[string]any{"item_id": r.ItemID, "kind": kindOfPrefix(info), "name": name, "revision": r.RevNo, "etag": ItemETag(r.RevNo), "content_hash": r.ContentHash,
		"schema_version": r.SchemaVersion, "document": rawOrEmpty(r.Body)}
}

func kindOfPrefix(info DefinitionKindInfo) string { return info.Name }

func rawOrEmpty(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("{}")
	}
	return b
}

// readKind serves GET {collection}/{id}: the document as the head holds it, with the tag to change it by.
func (c *call) readKind(k kindRoute) {
	dk, ok := c.kinds()
	if !ok {
		return
	}
	info, ok := c.kindInfo(dk, k.kind)
	if !ok {
		return
	}
	ch, ok := c.changes()
	if !ok {
		return
	}
	name := c.r.PathValue(k.param)
	rev, found, err := c.headRevision(ch, info.Prefix+name)
	if err != nil {
		c.changesFailed(err)
		return
	}
	if !found {
		c.notFound(k.kind, name)
		return
	}
	c.w.Header().Set("ETag", ItemETag(rev.RevNo))
	c.ok(kindItemView(info, name, rev), nil)
}

// listKind serves GET {collection} for a kind that has no other list: the items of the head without their documents.
func (c *call) listKind(k kindRoute) {
	dk, ok := c.kinds()
	if !ok {
		return
	}
	info, ok := c.kindInfo(dk, k.kind)
	if !ok {
		return
	}
	ch, ok := c.changes()
	if !ok {
		return
	}
	set, has, err := ch.Svc.Head(c.r.Context())
	if err != nil {
		c.changesFailed(err)
		return
	}
	d := &listDef{filters: map[string][]string{"name": opsText}, sorts: []string{"name"}, defSort: []string{"name"},
		outFields: []string{"item_id", "kind", "name", "revision", "etag"}}
	if has {
		for _, e := range set.Entries {
			if len(e.ItemID) <= len(info.Prefix) || e.ItemID[:len(info.Prefix)] != info.Prefix {
				continue
			}
			name := e.ItemID[len(info.Prefix):]
			d.rows = append(d.rows, row{id: name, vals: map[string]any{"name": name},
				out: map[string]any{"item_id": e.ItemID, "kind": k.kind, "name": name, "revision": e.RevNo, "etag": ItemETag(e.RevNo)}})
		}
	}
	c.serveList(d, "", "", map[string]any{"set_no": set.No})
}

// kindWrite is one write of a kind in progress: what the route is, the plan the document makes and what the head holds of the item now.
type kindWrite struct {
	k      kindRoute
	info   DefinitionKindInfo
	op     string
	plan   DefinitionPlan
	ch     *DefinitionChanges
	itemID string
	cur    definitions.Revision
	exists bool
}

// writeKind serves POST, PUT and DELETE of a kind: the document is checked, the change goes in a proposal and the answer says where it stands.
func (c *call) writeKind(k kindRoute, op string) {
	w, ok := c.planWrite(k, op)
	if !ok || !c.guardWrite(w) {
		return
	}
	if len(w.plan.Changes) == 0 || (w.exists && op != opDelete && sameAsHead(w.plan.Changes, w.itemID, w.cur)) { // the document makes no change to the definitions
		c.answerUnchanged(w, proposedChange{state: changeUnchanged})
		return
	}
	out, err := c.proposeChange(w.ch, branchTitle(k.kind+"/", w.plan.Name), w.plan.Title, w.plan.Changes)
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
	event := "definition_saved"
	if op == opDelete {
		event = "definition_removed"
	}
	c.audit(event, "kind", k.kind, "name", w.plan.Name, "proposal_id", out.proposal.ID, "state", out.state, "risk_grade", string(out.risk.Grade))
	c.answerWrite(w, out)
}

// planWrite reads the document of a write, has the kind check it and opens the definitions; it answers and says false for a document that is wrong.
func (c *call) planWrite(k kindRoute, op string) (*kindWrite, bool) {
	dk, ok := c.kinds()
	if !ok {
		return nil, false
	}
	info, ok := c.kindInfo(dk, k.kind)
	if !ok {
		return nil, false
	}
	name := ""
	if op != opCreate {
		name = c.r.PathValue(k.param)
	}
	var raw json.RawMessage
	if op != opDelete {
		if raw, ok = c.readDocument(op == opCreate); !ok {
			return nil, false
		}
	}
	plan, err := dk.Plan(c.r.Context(), k.kind, name, raw, op == opDelete)
	if err != nil {
		c.changesFailed(err)
		return nil, false
	}
	if len(plan.Problems) > 0 {
		c.failProblem(&kgread.Problem{Code: "invalid_input.field", Fields: problemFields(plan.Problems)})
		return nil, false
	}
	ch, ok := c.changes()
	if !ok {
		return nil, false
	}
	w := &kindWrite{k: k, info: info, op: op, plan: plan, ch: ch, itemID: info.Prefix + plan.Name}
	if w.cur, w.exists, err = c.headRevision(ch, w.itemID); err != nil {
		c.changesFailed(err)
		return nil, false
	}
	return w, true
}

// guardWrite refuses what the head says no to: an item added twice, one that is not there, a tag that is not the current one.
func (c *call) guardWrite(w *kindWrite) bool {
	switch {
	case w.op == opCreate && w.exists:
		c.fail("conflict.state_not_allowed", map[string]any{"resource": w.k.kind, "id": w.plan.Name, "reason": "already_exists", "current_etag": ItemETag(w.cur.RevNo)})
		return false
	case w.op != opCreate && !w.exists:
		c.notFound(w.k.kind, w.plan.Name)
		return false
	case w.op != opCreate:
		return c.ifMatch(ItemETag(w.cur.RevNo))
	}
	return true
}

// answerUnchanged answers a write that changes nothing, with the item of the head when there is one.
func (c *call) answerUnchanged(w *kindWrite, out proposedChange) {
	var item any
	if w.exists {
		c.w.Header().Set("ETag", ItemETag(w.cur.RevNo))
		item = kindItemView(w.info, w.plan.Name, w.cur)
	}
	c.ok(out.viewAs("item", item), nil)
}

// answerWrite answers a change that was proposed, by where it stands.
func (c *call) answerWrite(w *kindWrite, out proposedChange) {
	switch {
	case out.state == changeUnchanged:
		c.answerUnchanged(w, out)
	case out.state != changeMerged:
		c.w.Header().Set("Location", "/v1/proposals/"+out.proposal.ID)
		c.accepted(out.viewAs("item", nil), map[string]any{})
	case w.op == opDelete:
		c.ok(out.viewAs("item", nil), nil)
	default:
		c.answerKindMerged(w.k, w.info, w.plan.Name, out, w.op == opCreate)
	}
}

// answerKindMerged answers a save that is merged: the document as the head holds it now, with the tag to change it by.
func (c *call) answerKindMerged(k kindRoute, info DefinitionKindInfo, name string, out proposedChange, created bool) {
	ch, ok := c.changes()
	if !ok {
		return
	}
	rev, found, err := c.headRevision(ch, info.Prefix+name)
	if err != nil || !found {
		c.ok(out.viewAs("item", nil), nil)
		return
	}
	c.w.Header().Set("ETag", ItemETag(rev.RevNo))
	c.w.Header().Set("Location", k.collection+"/"+name)
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.writeJSON(status, jsonMediaType, envelope{Data: out.viewAs("item", kindItemView(info, name, rev)), Meta: map[string]any{"trace_id": c.trace}})
}

// sameAsHead says the only change of a plan is the document the head holds already.
func sameAsHead(changes []definitions.Change, itemID string, cur definitions.Revision) bool {
	return len(changes) == 1 && changes[0].ItemID == itemID && !changes[0].Remove && bytes.Equal(changes[0].Body, cur.Body)
}
