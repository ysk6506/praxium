package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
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
		c.fail("invalid_input.body_malformed", nil)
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

// writeKind serves POST, PUT and DELETE of a kind: the document is checked, the change goes in a proposal and the answer says where it stands.
func (c *call) writeKind(k kindRoute, op string) {
	dk, ok := c.kinds()
	if !ok {
		return
	}
	info, ok := c.kindInfo(dk, k.kind)
	if !ok {
		return
	}
	name := ""
	if op != opCreate {
		name = c.r.PathValue(k.param)
	}
	var raw json.RawMessage
	if op != opDelete {
		if raw, ok = c.readDocument(op == opCreate); !ok {
			return
		}
	}
	plan, err := dk.Plan(c.r.Context(), k.kind, name, raw, op == opDelete)
	if err != nil {
		c.changesFailed(err)
		return
	}
	if len(plan.Problems) > 0 {
		c.failProblem(&kgread.Problem{Code: "invalid_input.field", Fields: problemFields(plan.Problems)})
		return
	}
	ch, ok := c.changes()
	if !ok {
		return
	}
	itemID := info.Prefix + plan.Name
	cur, exists, err := c.headRevision(ch, itemID)
	if err != nil {
		c.changesFailed(err)
		return
	}
	switch {
	case op == opCreate && exists:
		c.fail("conflict.state_not_allowed", map[string]any{"resource": k.kind, "id": plan.Name, "reason": "already_exists", "current_etag": ItemETag(cur.RevNo)})
		return
	case op != opCreate && !exists:
		c.notFound(k.kind, plan.Name)
		return
	case op != opCreate && !c.ifMatch(ItemETag(cur.RevNo)):
		return
	}
	if len(plan.Changes) == 0 || (exists && op != opDelete && sameAsHead(plan.Changes, itemID, cur)) { // the document makes no change to the definitions
		var item any
		if exists {
			c.w.Header().Set("ETag", ItemETag(cur.RevNo))
			item = kindItemView(info, plan.Name, cur)
		}
		c.ok(proposedChange{state: changeUnchanged}.viewAs("item", item), nil)
		return
	}
	out, err := c.proposeChange(ch, branchTitle(k.kind+"/", plan.Name), plan.Title, plan.Changes)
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
	c.audit(event, "kind", k.kind, "name", plan.Name, "proposal_id", out.proposal.ID, "state", out.state, "risk_grade", string(out.risk.Grade))
	switch {
	case out.state == changeUnchanged:
		c.w.Header().Set("ETag", ItemETag(cur.RevNo))
		c.ok(out.viewAs("item", kindItemView(info, plan.Name, cur)), nil)
	case out.state != changeMerged:
		c.w.Header().Set("Location", "/v1/proposals/"+out.proposal.ID)
		c.accepted(out.viewAs("item", nil), map[string]any{})
	case op == opDelete:
		c.ok(out.viewAs("item", nil), nil)
	default:
		c.answerKindMerged(k, info, plan.Name, out, op == opCreate)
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

// getCatalog serves GET /v1/catalog/{catalog_name}: a list a document of the definitions chooses its values from, made from the lists the checks use.
func (c *call) getCatalog() {
	if c.s.defKinds == nil {
		c.notFound("catalog", c.r.PathValue("catalog_name"))
		return
	}
	name := c.r.PathValue("catalog_name")
	for _, cat := range c.s.defKinds.Catalogs() {
		if cat.Name != name {
			continue
		}
		d := &listDef{filters: map[string][]string{"id": opsText, "applies_to": opsEqIn}, sorts: []string{"id"},
			outFields: []string{"applies_to", "attributes", "description", "fields", "id"}}
		for _, it := range cat.Items {
			fields := []map[string]any{}
			for _, f := range it.Fields {
				fields = append(fields, map[string]any{"name": f.Name, "required": f.Required})
			}
			attrs := it.Attributes
			if attrs == nil {
				attrs = map[string]any{}
			}
			d.rows = append(d.rows, row{id: it.ID, vals: map[string]any{"id": it.ID, "applies_to": nonNilStrings(it.AppliesTo)},
				out: map[string]any{"id": it.ID, "description": it.Description, "applies_to": nonNilStrings(it.AppliesTo), "fields": fields, "attributes": attrs}})
		}
		c.serveList(d, "definition-catalogs", quote(fingerprint("catalog", name)), map[string]any{"catalog": name, "description": cat.Description})
		return
	}
	c.notFound("catalog", name)
}

// itemHistory reads the revisions of an item: the changes service is the one that holds them, for every kind.
func (c *call) itemHistory() (*DefinitionChanges, string, []definitions.Revision, int64, bool) {
	ch, ok := c.changes()
	if !ok {
		return nil, "", nil, 0, false
	}
	id := c.r.PathValue("item_id")
	revs, err := ch.Svc.ItemHistory(c.r.Context(), id)
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			c.notFound("definition-item", id)
			return nil, "", nil, 0, false
		}
		c.changesFailed(err)
		return nil, "", nil, 0, false
	}
	var current int64
	if cur, found, err := c.headRevision(ch, id); err == nil && found {
		current = cur.RevNo
	}
	return ch, id, revs, current, true
}

func revisionView(r definitions.Revision, current int64, withBody bool) map[string]any {
	out := map[string]any{"item_id": r.ItemID, "revision": r.RevNo, "etag": ItemETag(r.RevNo), "content_hash": r.ContentHash, "schema_version": r.SchemaVersion,
		"created_by": r.CreatedBy, "created_at": r.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"), "message": textOrNil(r.Message), "current": r.RevNo == current}
	if withBody {
		out["document"] = rawOrEmpty(r.Body)
	}
	return out
}

// listItemRevisions serves GET /v1/definition-items/{item_id}/revisions: the revisions an item had, the newest first, of any kind.
func (c *call) listItemRevisions() {
	_, _, revs, current, ok := c.itemHistory()
	if !ok {
		return
	}
	d := &listDef{filters: map[string][]string{}, sorts: []string{"revision"}, defSort: []string{"-revision"},
		outFields: []string{"content_hash", "created_at", "created_by", "current", "etag", "item_id", "message", "revision", "schema_version"}}
	for _, r := range revs {
		d.rows = append(d.rows, row{id: strconv.FormatInt(r.RevNo, 10), vals: map[string]any{"revision": int(r.RevNo)}, out: revisionView(r, current, false)})
	}
	c.serveList(d, "", "", map[string]any{"current_revision": current})
}

func pickRevision(revs []definitions.Revision, no int64) (definitions.Revision, bool) {
	for _, r := range revs {
		if r.RevNo == no {
			return r, true
		}
	}
	return definitions.Revision{}, false
}

// getItemRevision serves GET /v1/definition-items/{item_id}/revisions/{revision}: one revision with its document.
func (c *call) getItemRevision() {
	_, id, revs, current, ok := c.itemHistory()
	if !ok {
		return
	}
	no, err := strconv.ParseInt(c.r.PathValue("revision"), 10, 64)
	r, found := pickRevision(revs, no)
	if err != nil || !found {
		c.notFound("definition-item-revision", id+"/"+c.r.PathValue("revision"))
		return
	}
	c.w.Header().Set("ETag", ItemETag(r.RevNo))
	c.ok(revisionView(r, current, true), nil)
}

// diffItemRevisions serves GET /v1/definition-items/{item_id}/diff?from=&to=: what differs between two revisions, by the pointer of each value; to is the
// revision the head holds when it is left out.
func (c *call) diffItemRevisions() {
	_, id, revs, current, ok := c.itemHistory()
	if !ok {
		return
	}
	q := c.r.URL.Query()
	number := func(name string, fallback int64) (int64, bool) {
		text := q.Get(name)
		if text == "" {
			return fallback, fallback > 0
		}
		n, err := strconv.ParseInt(text, 10, 64)
		return n, err == nil && n > 0
	}
	if q.Get("from") == "" {
		c.fail("invalid_input.field", map[string]any{"message": "from is the revision to start from"}, fieldError{Pointer: "/from", Code: "invalid_input.field_required", Params: map[string]any{}})
		return
	}
	from, okFrom := number("from", 0)
	to, okTo := number("to", current)
	if !okFrom || !okTo {
		c.fail("invalid_input.field", map[string]any{"message": "from and to are revision numbers"})
		return
	}
	a, foundA := pickRevision(revs, from)
	b, foundB := pickRevision(revs, to)
	if !foundA || !foundB {
		missing := from
		if foundA {
			missing = to
		}
		c.notFound("definition-item-revision", id+"/"+strconv.FormatInt(missing, 10))
		return
	}
	diff, err := diffBodies(a.Body, b.Body)
	if err != nil {
		c.changesFailed(err)
		return
	}
	changes := make([]map[string]any, 0, len(diff))
	for _, d := range diff {
		changes = append(changes, map[string]any{"pointer": d.Pointer, "op": d.Op, "before": d.Before, "after": d.After})
	}
	sort.SliceStable(changes, func(i, j int) bool { return changes[i]["pointer"].(string) < changes[j]["pointer"].(string) })
	c.ok(map[string]any{"item_id": id, "from": revisionView(a, current, false), "to": revisionView(b, current, false), "same": len(changes) == 0, "changes": changes}, nil)
}

// listCatalogs serves GET /v1/catalog: the catalogs of the registry and, where the server has the kinds of definition, the catalogs of the definitions.
func (c *call) listCatalogs() {
	d := *c.v().lists.catalogs
	d.rows = append([]row{}, d.rows...)
	if c.s.defKinds != nil {
		for _, cat := range c.s.defKinds.Catalogs() {
			d.rows = append(d.rows, row{id: cat.Name, vals: map[string]any{},
				out: map[string]any{"name": cat.Name, "href": "/v1/catalog/" + cat.Name, "description": cat.Description}})
		}
	}
	listWith(c, &d)
}

// sameAsHead says the only change of a plan is the document the head holds already.
func sameAsHead(changes []definitions.Change, itemID string, cur definitions.Revision) bool {
	return len(changes) == 1 && changes[0].ItemID == itemID && !changes[0].Remove && bytes.Equal(changes[0].Body, cur.Body)
}
