package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The routes of the definition items (source-editing.md 4). A screen that edits a source or a mapping reads the list and one item and looks at what a
// sample makes of it with :preview; it writes through the routes every kind of definition has (source-definitions, mapping-definitions and the others, or
// POST /v1/proposals), which put the change in a proposal (ADR-0245). The editing role is editor (edit_definitions); a change of the connection of a source
// needs run_sources too (REQ-439), which the answers say beforehand (allowed_actions of an item, change and allowed of a check) so that a screen does not
// offer what the server will refuse.

// editors are the roles that may store a change of the definitions: the roles of the ability edit_definitions.
var editors = []string{string(access.RoleEditor)}

// maxPreviewRows is the most rows of one dataset a preview takes, and defaultPreviewRows what it takes when the request says none.
const (
	maxPreviewRows     = 1000
	defaultPreviewRows = 200
)

func definitionItemRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/adapters", reader, (*call).listAdapters),
		get("/v1/definition-items", reader, (*call).listDefinitionItems),
		get("/v1/definition-items/{item_id}", reader, (*call).getDefinitionItem),
		post("/v1/definition-items:preview", reader, (*call).previewDefinitionItems),
		definitionSetRoutes()[0],
	}
}

// itemsService is the service of the definition items, or the answer of a server that has none: it was not started with
// -source-ingestion, as the routes of the sources say.
func (c *call) itemsService() (DefinitionItems, bool) {
	if c.s.items == nil {
		c.featureOff(featureIngest)
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.items, true
}

// listAdapters serves GET /v1/adapters: what each adapter is, fixed by the build. It is a list like any other (a limit, a cursor, a sort
// by the id and the choice of fields), so the screen reads it the way it reads the others.
func (c *call) listAdapters() {
	infos := ingestsvc.Adapters()
	d := &listDef{filters: map[string][]string{}, sorts: []string{"id"}, defSort: []string{"id"},
		outFields: []string{"auth_kinds", "capabilities", "connection_fields", "dataset_fields", "id", "name", "pagination_kinds", "parsers", "runs_on_server"}}
	for _, a := range infos {
		d.rows = append(d.rows, row{id: a.ID, vals: map[string]any{"id": a.ID}, out: map[string]any{"id": a.ID, "name": a.Name, "runs_on_server": a.RunsOnServer,
			"connection_fields": nonNilStrings(a.ConnectionFields), "dataset_fields": nonNilStrings(a.DatasetFields), "auth_kinds": nonNilStrings(a.AuthKinds),
			"pagination_kinds": nonNilStrings(a.PaginationKinds), "parsers": nonNilStrings(a.Parsers), "capabilities": nonNilStrings(a.Capabilities)}})
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.serveList(d, "adapters", "", nil)
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// itemListDef is the items as a list the closed grammar reads: filtered by the kind, sorted by the name or the kind (the id comes last).
func itemListDef(items []ItemInfo) *listDef {
	d := &listDef{
		filters:   map[string][]string{"kind": opsEqIn},
		sorts:     []string{"kind", "name"},
		defSort:   []string{"kind", "name"},
		outFields: []string{"content_hash", "disabled", "etag", "item_id", "kind", "name", "revision"},
	}
	for _, it := range items {
		d.rows = append(d.rows, row{id: it.ItemID, out: itemView(it), vals: map[string]any{"kind": it.Kind, "name": it.Name}})
	}
	return d
}

func itemView(it ItemInfo) map[string]any {
	var disabled any
	if it.Disabled != nil {
		disabled = *it.Disabled
	}
	return map[string]any{"item_id": it.ItemID, "kind": it.Kind, "name": it.Name, "revision": it.Revision, "etag": it.ETag(), "content_hash": it.ContentHash, "disabled": disabled}
}

// listDefinitionItems serves GET /v1/definition-items.
func (c *call) listDefinitionItems() {
	svc, ok := c.itemsService()
	if !ok {
		return
	}
	list, err := svc.Items(c.r.Context())
	if err != nil {
		c.itemsError(err)
		return
	}
	// the definition of a source is read by the callers whose grants cover the source (REQ-1232)
	sees := c.newSight()
	kept := make([]ItemInfo, 0, len(list.Items))
	for _, it := range list.Items {
		if it.Kind != "source" || sees.source(it.Name) {
			kept = append(kept, it)
		}
	}
	// a cursor is of the set it was issued at: the set moves, and a page of another set is not one list
	c.serveList(itemListDef(kept), "definition-items."+list.SetHash, "", map[string]any{"definition_set": setView(DefinitionSetRef{No: list.SetNo, Hash: list.SetHash})})
}

// getDefinitionItem serves GET /v1/definition-items/{item_id}: the item with its document, the tag to send back as if_match, and its
// revisions. This is the read path of the export of a definition.
func (c *call) getDefinitionItem() {
	svc, ok := c.itemsService()
	if !ok {
		return
	}
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	id := c.r.PathValue("item_id")
	it, err := svc.Item(c.r.Context(), id)
	if err != nil {
		var missing *ItemsMissing
		if errors.As(err, &missing) {
			c.notFound("definition-item", id)
			return
		}
		c.itemsError(err)
		return
	}
	if it.Kind == "source" && !c.newSight().source(it.Name) {
		c.notFound("definition-item", id)
		return
	}
	history := make([]map[string]any, 0, len(it.History))
	for _, r := range it.History {
		history = append(history, map[string]any{"revision": r.Revision, "etag": ItemETag(r.Revision), "content_hash": r.ContentHash, "created_by": r.CreatedBy,
			"message": textOrNil(r.Message), "created_at": timeText(r.CreatedAt), "current": r.Current})
	}
	c.auditItemExport(it)
	data := itemView(it.ItemInfo)
	data["set_no"], data["body"], data["history"] = it.SetNo, json.RawMessage(it.Body), history
	c.w.Header().Set("ETag", it.ETag())
	c.ok(data, map[string]any{"allowed_actions": c.itemActions(it.ItemID, it.Kind)})
}

// itemActions are what the caller may do with an item: edit (edit_definitions) and edit_connection, the change of the connection of a
// source (edit_definitions and run_sources, REQ-439). A mapping has no connection.
func (c *call) itemActions(id, kind string) []allowedAction {
	target := access.Target{Kind: "definition-item", ID: id}
	edit := c.s.authz.Decide(c.subject, access.AbilityEditDefinitions, target)
	out := []allowedAction{decisionAction("edit", edit)}
	if kind == "source" {
		run := c.s.authz.Decide(c.subject, access.AbilityRunSources, target)
		both := run
		if !edit.Allowed {
			both = edit
		}
		out = append(out, decisionAction("edit_connection", both))
	}
	return out
}

func decisionAction(action string, d access.Decision) allowedAction {
	refusal := ""
	if !d.Allowed {
		refusal = d.ReasonCode
	}
	return hint(action, refusal, true)
}

// itemBody is one item of a body. The document is kept as it came: the service reads it.
type itemBody struct {
	ItemID  string          `json:"item_id"`
	IfMatch string          `json:"if_match"`
	Kind    string          `json:"kind"`
	Name    string          `json:"name"`
	Body    json.RawMessage `json:"body"`
	Remove  bool            `json:"remove"`
}

func itemInputs(in []itemBody) []ItemInput {
	out := make([]ItemInput, 0, len(in))
	for _, it := range in {
		out = append(out, ItemInput{ItemID: it.ItemID, IfMatch: it.IfMatch, Kind: it.Kind, Name: it.Name, Body: it.Body, Remove: it.Remove})
	}
	return out
}

// verdictView is what a check or a plan says of one item.
func verdictView(it ItemVerdict) map[string]any {
	var revision any
	if it.Revision > 0 {
		revision = it.Revision
	}
	etag := any(nil)
	if it.Revision > 0 {
		etag = ItemETag(it.Revision)
	}
	return map[string]any{"item": it.Item, "item_id": textOrNil(it.ItemID), "kind": it.Kind, "name": it.Name, "status": it.Status, "change": it.Change,
		"reasons": nonNilStrings(it.Reasons), "revision": revision, "etag": etag}
}

// problemViews are the problems as the screen reads them: the place in the request, the code and the params the sentence is made of,
// and the English sentence for a code the screen has no words for.
func problemViews(ps []ItemProblem) []map[string]any {
	out := make([]map[string]any, 0, len(ps))
	for _, p := range ps {
		out = append(out, map[string]any{"item": p.Item, "document": textOrNil(p.Document), "pointer": p.Pointer, "code": p.Code, "params": problemParams(p), "message": p.Message})
	}
	return out
}

// problemParams are the params of a problem: those of the definition error with the item it is in, the document and the sentence.
func problemParams(p ItemProblem) map[string]any {
	out := map[string]any{}
	for k, v := range p.Params {
		out[k] = v
	}
	out["item"], out["message"] = p.Item, p.Message
	if p.Document != "" {
		out["document"] = p.Document
	}
	return out
}

// previewBody is the body of :preview.
type previewBody struct {
	Items     []itemBody                   `json:"items"`
	MappingID string                       `json:"mapping_id"`
	Samples   map[string][]json.RawMessage `json:"samples"`
	// SampleHandle names the samples an introspection kept for the caller (REQ-483); rows given in samples take the place of those of
	// the same dataset.
	SampleHandle string `json:"sample_handle"`
	MaxRows      int    `json:"max_rows"`
}

// previewDefinitionItems serves POST /v1/definition-items:preview: what the rows of a sample make of a mapping. It computes from the
// rows of the request and the definitions, with no secret and no request to a source, so the role that reads is enough; the keys of the
// records and the sentences of the problems hold values of the source, and a caller who may not inspect sources gets the counts only.
func (c *call) previewDefinitionItems() {
	svc, ok := c.itemsService()
	if !ok {
		return
	}
	var body previewBody
	if !c.readBody(&body) {
		return
	}
	if body.MaxRows < 0 || body.MaxRows > maxPreviewRows {
		c.fail("invalid_input.field", nil, field("/max_rows", "invalid_input.field_format", map[string]any{"expected": "a number from 1 to 1000"}))
		return
	}
	viaHandle := body.SampleHandle != ""
	if viaHandle && !c.mergeHandleSamples(&body) {
		return
	}
	if len(body.Samples) == 0 {
		c.fail("invalid_input.field_required", map[string]any{"field": "samples"}, field("/samples", "invalid_input.field_required", map[string]any{}))
		return
	}
	rows := body.MaxRows
	if rows == 0 {
		rows = defaultPreviewRows
	}
	res, err := svc.Preview(c.r.Context(), PreviewInput{Items: itemInputs(body.Items), MappingID: body.MappingID, Samples: body.Samples, MaxRows: rows})
	if err != nil {
		c.itemsError(err)
		return
	}
	shown := c.s.authz.Decide(c.subject, access.AbilityInspectSources, access.Target{Kind: "source", ID: res.SourceID}).Allowed
	view := previewView(res, body.Samples, shown)
	if viaHandle {
		// a sample that was read from a source has the values of the columns with a secret's name left out, and the preview computes from them as they are
		view["sample"].(map[string]any)["origin"] = "introspection"
		view["sample"].(map[string]any)["masked_values_used"] = true
	}
	c.ok(view, nil)
}

// mergeHandleSamples puts the rows a sample handle keeps into the samples of the request; the rows of the request win for a dataset both give.
func (c *call) mergeHandleSamples(body *previewBody) bool {
	kept, ok := c.handleSamples(body.SampleHandle)
	if !ok {
		return false
	}
	merged := map[string][]json.RawMessage{}
	for id, rows := range kept {
		merged[id] = rows
	}
	for id, rows := range body.Samples {
		merged[id] = rows
	}
	body.Samples = merged
	return true
}

// previewView is the answer of a preview. The counts of the problems by kind are always there; the problems themselves (with the key
// and the sentence) only when values are shown.
func previewView(res PreviewResult, samples map[string][]json.RawMessage, shown bool) map[string]any {
	counts := map[string]int{}
	for _, p := range res.Problems {
		counts[p.Kind]++
	}
	problems := []map[string]any{}
	if shown {
		for _, p := range res.Problems {
			problems = append(problems, map[string]any{"dataset": p.Dataset, "feed": textOrNil(p.Feed), "kind": p.Kind, "field": textOrNil(p.Field), "row": p.Row, "key": textOrNil(p.Key), "reason": p.Reason})
		}
	}
	datasets := make([]map[string]any, 0, len(res.Datasets))
	given := make([]map[string]any, 0, len(res.Datasets))
	for _, d := range res.Datasets {
		feeds := make([]map[string]any, 0, len(d.Feeds))
		for _, f := range d.Feeds {
			feeds = append(feeds, map[string]any{"feed": f.Feed, "object_type": f.ObjectType, "keyed": f.Keyed, "distinct_keys": f.Distinct, "no_identity": f.NoIdentity, "claims": f.Claims})
		}
		datasets = append(datasets, map[string]any{"dataset": d.Dataset, "rows": d.Rows, "records": d.Records, "unreadable": d.Unreadable, "skipped": d.Skipped, "filtered": d.Filtered,
			"duplicate_keys": d.DuplicateKeys, "feeds": feeds})
		given = append(given, map[string]any{"dataset": d.Dataset, "rows": len(samples[d.Dataset])})
	}
	links, outside := make([]map[string]any, 0, len(res.Links)), 0
	for _, l := range res.Links {
		outside += l.OutsideMay
		links = append(links, map[string]any{"link": l.Link, "link_type": l.LinkType, "from_ends": l.FromEnds, "to_ends": l.ToEnds, "matched": l.Matched,
			"may_be_outside_sample": l.OutsideMay, "to_dataset_given": l.ToDatasetGiven})
	}
	return map[string]any{
		"source_id": res.SourceID, "mapping_id": res.MappingID,
		"sample":   map[string]any{"origin": "request", "selection": "rows as given", "max_rows": res.MaxRows, "datasets": given},
		"datasets": datasets, "links": links, "problem_counts": counts, "problems": problems, "values_shown": shown,
		"may_be_outside_sample": map[string]any{"link_ends": outside}, "unchecked": nonNilStrings(res.Unchecked),
	}
}

// itemsError answers a refusal of the service of the definition items. A problem of the request (the items, the set they make, the
// revision, the name, the role) is told with the item it is about; what the person cannot mend by asking again is logged with its words
// and the trace id of the answer.
func (c *call) itemsError(err error) {
	var invalid *ItemsInvalid
	var need *ItemsNeedConnection
	var stale *ItemsStale
	var taken *ItemsNameTaken
	var missing *ItemsMissing
	var busy *ItemsBusy
	switch {
	case errors.As(err, &invalid):
		errs := make([]fieldError, 0, len(invalid.Problems))
		for _, p := range invalid.Problems {
			errs = append(errs, field(p.Pointer, p.Code, problemParams(p)))
		}
		params := map[string]any{}
		if invalid.Omitted > 0 {
			params["omitted"] = invalid.Omitted
		}
		c.fail("invalid_input.field", params, errs...)
	case errors.As(err, &need):
		c.failRole(access.AbilityRunSources, fmt.Sprintf("change how a source is reached (item %d: %s)", need.Item, strings.Join(need.Reasons, ", ")),
			map[string]any{"item": need.Item, "reasons": nonNilStrings(need.Reasons)})
	case errors.As(err, &stale):
		c.w.Header().Set("ETag", stale.Current)
		c.failWith("conflict.version_mismatch", map[string]any{"item": stale.Item, "item_id": stale.ItemID, "current_etag": stale.Current}, stale.Changed, nil)
	case errors.As(err, &taken):
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "definition-item", "reason": "name_taken", "item": taken.Item, "kind": taken.Kind,
			"name": taken.Name, "item_id": taken.ItemID})
	case errors.As(err, &missing):
		c.fail("not_found.resource", map[string]any{"resource": "definition-item", "id": missing.ItemID, "item": missing.Item})
	case errors.As(err, &busy):
		c.fail("server.unavailable", map[string]any{"reason": busy.Reason})
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		c.fail("server.unavailable", map[string]any{"reason": "timeout"})
	default:
		c.s.log.Error("a request about the definition items failed", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.internal", nil)
	}
}

// isItemsError says whether the error is one of the refusals of the service of the items (the types of definition_items.go).
func isItemsError(err error) bool {
	var invalid *ItemsInvalid
	var need *ItemsNeedConnection
	var stale *ItemsStale
	var taken *ItemsNameTaken
	var missing *ItemsMissing
	var busy *ItemsBusy
	return errors.As(err, &invalid) || errors.As(err, &need) || errors.As(err, &stale) || errors.As(err, &taken) || errors.As(err, &missing) || errors.As(err, &busy)
}

// itemsErrorAt answers a refusal of the service of the items for a batch of a branch: the places it names are those of the documents it was given, and the caller
// reads them at the changes of the request they came from (at is the place of each).
func (c *call) itemsErrorAt(err error, at []int) {
	var invalid *ItemsInvalid
	if !errors.As(err, &invalid) {
		c.itemsError(err)
		return
	}
	fixed := &ItemsInvalid{Omitted: invalid.Omitted}
	for _, p := range invalid.Problems {
		if p.Item >= 0 && p.Item < len(at) {
			p.Pointer = fmt.Sprintf("/changes/%d/body", at[p.Item]) + strings.TrimPrefix(p.Pointer, fmt.Sprintf("/items/%d/body", p.Item))
			p.Item = at[p.Item]
		}
		fixed.Problems = append(fixed.Problems, p)
	}
	c.itemsError(fixed)
}

// auditItemExport puts the hand-out of the document of an item into the audit record (REQ-164, ADR-0247): who, which item and revision. The document is not in it.
func (c *call) auditItemExport(it ItemDetail) {
	if c.s.audits == nil {
		return
	}
	actor := definitions.Actor{ID: c.subject.ID, Kind: definitions.ActorPerson}
	if c.subject.Kind == access.SubjectSystemAccount {
		actor.Kind = definitions.ActorAgent
	}
	var rev int64
	for _, r := range it.History {
		if r.Current {
			rev = r.Revision
		}
	}
	DefinitionsAuditor{Log: c.s.audits, Logger: c.s.log}.Exported(c.r.Context(), definitions.ExportRecord{At: c.s.clock.Now(), Actor: actor, SetNo: it.SetNo,
		Items: []definitions.ExportedItem{{ItemID: it.ItemID, Kind: it.Kind, Name: it.Name, Revision: rev}}})
}
