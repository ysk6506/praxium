package httpapi

import (
	"encoding/json"
	"errors"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// One proposal with several type-overlay changes (ADR-0254 decision 7). The changes of the overlays of several types are one change of the definitions: one
// proposal, one approval, one new set when it is merged, and so one restore of the set takes all of them back. The risk of the proposal is the highest of its
// changes (proposalcheck.Assess). The routes of one overlay and this one propose through the same function (proposeChange), so a change that is sent again
// is the one proposal that is open already (already_proposed).

// MaxOverlayBatch is the most changes one batch holds.
const MaxOverlayBatch = 100

func overlayBatchRoutes() []routeSpec {
	return []routeSpec{post("/v1/type-overlays:batch", editors, (*call).overlayBatch)}
}

type overlayBatchBody struct {
	Title   string               `json:"title"`
	DryRun  bool                 `json:"dry_run"`
	Changes []overlayBatchChange `json:"changes"`
}

type overlayBatchChange struct {
	Op       string          `json:"op"`
	Target   string          `json:"target"`
	Document json.RawMessage `json:"document"`
	IfMatch  string          `json:"if_match"`
}

// batchEntry is one change of a batch as it was planned.
type batchEntry struct {
	in      overlayBatchChange
	plan    DefinitionPlan
	cur     definitions.Revision
	exists  bool
	status  string
	changes []definitions.Change
}

// overlayBatch serves POST /v1/type-overlays:batch.
func (c *call) overlayBatch() {
	dk, ok := c.kinds()
	if !ok {
		return
	}
	var body overlayBatchBody
	if !c.readIdempotent(&body) {
		return
	}
	if errs := batchShapeErrors(body); len(errs) > 0 {
		c.fail("invalid_input.field", nil, errs...)
		return
	}
	info, ok := c.kindInfo(dk, model.OverlayKind)
	if !ok {
		return
	}
	ch, ok := c.changes()
	if !ok {
		return
	}
	entries, ok := c.planBatch(dk, info, ch, body)
	if !ok {
		return
	}
	var changes []definitions.Change
	for _, e := range entries {
		changes = append(changes, e.changes...)
	}
	if body.DryRun || len(changes) == 0 {
		c.answerBatchPreview(entries, body.DryRun)
		return
	}
	c.proposeBatch(ch, body.Title, entries, changes)
}

// proposeBatch opens the one proposal of a batch and answers by where it stands.
func (c *call) proposeBatch(ch *DefinitionChanges, title string, entries []batchEntry, changes []definitions.Change) {
	if title == "" {
		title = "Change " + strconv.Itoa(len(entries)) + " type overlays"
	}
	out, err := c.proposeChange(ch, branchTitle("type-overlays/", "batch"), title, changes)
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
	c.audit("definition_batch_saved", "kind", model.OverlayKind, "changes", len(entries), "proposal_id", out.proposal.ID, "state", out.state, "risk_grade", string(out.risk.Grade))
	c.answerBatch(out, entries)
}

func batchShapeErrors(b overlayBatchBody) []fieldError {
	var errs []fieldError
	if len(b.Changes) == 0 || len(b.Changes) > MaxOverlayBatch {
		errs = append(errs, field("/changes", "invalid_input.field_format", map[string]any{"expected": "1 to " + strconv.Itoa(MaxOverlayBatch) + " changes"}))
	}
	seen := map[string]bool{}
	for i, ch := range b.Changes {
		p := "/changes/" + strconv.Itoa(i)
		switch {
		case ch.Op != "put" && ch.Op != "remove":
			errs = append(errs, field(p+"/op", "invalid_input.field_format", map[string]any{"expected": "put or remove"}))
		case ch.Target == "":
			errs = append(errs, field(p+"/target", "invalid_input.field_required", map[string]any{}))
		case seen[ch.Target]:
			errs = append(errs, field(p+"/target", "invalid_input.field_format", map[string]any{"expected": "a target that no other change of the batch names"}))
		case ch.Op == "put" && len(ch.Document) == 0:
			errs = append(errs, field(p+"/document", "invalid_input.field_required", map[string]any{}))
		}
		seen[ch.Target] = true
	}
	return errs
}

// planBatch plans every change with the kind and holds each to the tag it names. It answers the problem itself and says false when a change is refused; the
// problems of every document are said together, at the place of the change.
func (c *call) planBatch(dk DefinitionKinds, info DefinitionKindInfo, ch *DefinitionChanges, body overlayBatchBody) ([]batchEntry, bool) {
	plans, err := planBatchItems(c, dk, body)
	if err != nil {
		c.planFailed(err, model.OverlayKind, "")
		return nil, false
	}
	var entries []batchEntry
	var errs []fieldError
	var mismatch *batchMismatch
	for i, in := range body.Changes {
		e, found, mm, err := c.planOne(ch, info, in, plans[i], "/changes/"+strconv.Itoa(i))
		if err != nil {
			c.changesFailed(err)
			return nil, false
		}
		errs = append(errs, found...)
		if mismatch == nil {
			mismatch = mm
		}
		entries = append(entries, e)
	}
	if len(errs) > 0 {
		c.fail("invalid_input.field", nil, errs...)
		return nil, false
	}
	if mismatch != nil {
		c.w.Header().Set("ETag", mismatch.current)
		c.fail("conflict.version_mismatch", map[string]any{"current_etag": mismatch.current}, field(mismatch.pointer, "conflict.version_mismatch", map[string]any{"current_etag": mismatch.current}))
		return nil, false
	}
	return entries, true
}

// planOne is one change of a batch as it was planned: the problems of its document and of the tag it names, at its place p.
func (c *call) planOne(ch *DefinitionChanges, info DefinitionKindInfo, in overlayBatchChange, plan DefinitionPlan, p string) (batchEntry, []fieldError, *batchMismatch, error) {
	e := batchEntry{in: in, plan: plan}
	var errs []fieldError
	for _, f := range problemFields(plan.Problems) {
		errs = append(errs, field(p+f.Pointer, f.Code, f.Params))
	}
	var err error
	if e.cur, e.exists, err = c.headRevisionOf(ch, info, plan.Name); err != nil {
		return e, nil, nil, err
	}
	var mismatch *batchMismatch
	switch {
	case in.Op == "remove" && !e.exists:
		errs = append(errs, field(p+"/target", "not_found.resource", map[string]any{"resource": model.OverlayKind, "id": in.Target}))
	case in.Op == "put" && !e.exists && in.IfMatch != "":
		errs = append(errs, field(p+"/if_match", "invalid_input.field_format", map[string]any{"expected": "no tag: the overlay is not there yet"}))
	case e.exists && in.IfMatch == "":
		errs = append(errs, field(p+"/if_match", "invalid_input.field_required", map[string]any{"message": "the overlay is there: name the tag you read it with"}))
	case e.exists && !matchesETag(in.IfMatch, ItemETag(e.cur.RevNo)):
		mismatch = &batchMismatch{pointer: p + "/if_match", current: ItemETag(e.cur.RevNo)}
	}
	e.changes, e.status = plan.Changes, batchStatus(in.Op, e)
	return e, errs, mismatch, nil
}

// planBatchItems plans the changes: together when the kinds can (the numbers of new properties follow one another and the set is checked once), else one by one.
func planBatchItems(c *call, dk DefinitionKinds, body overlayBatchBody) ([]DefinitionPlan, error) {
	items := make([]OverlayPlanItem, len(body.Changes))
	for i, in := range body.Changes {
		items[i] = OverlayPlanItem{Target: in.Target, Remove: in.Op == "remove"}
		if in.Op == "put" {
			items[i].Body = in.Document
		}
	}
	if bp, ok := dk.(OverlayBatchPlanner); ok {
		return bp.PlanOverlays(c.r.Context(), items)
	}
	plans := make([]DefinitionPlan, len(items))
	for i, it := range items {
		plan, err := dk.Plan(c.r.Context(), model.OverlayKind, it.Target, it.Body, it.Remove)
		if err != nil {
			return nil, err
		}
		plans[i] = plan
	}
	return plans, nil
}

type batchMismatch struct{ pointer, current string }

func batchStatus(op string, e batchEntry) string {
	switch {
	case len(e.plan.Changes) == 0 || (e.exists && op == "put" && sameAsHead(e.plan.Changes, e.cur.ItemID, e.cur)):
		return "unchanged"
	case op == "remove":
		return "removed"
	case e.exists:
		return "changed"
	}
	return "added"
}

func batchViews(entries []batchEntry) []map[string]any {
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, map[string]any{"op": e.in.Op, "target": e.in.Target, "status": e.status})
	}
	return out
}

// answerBatchPreview answers a batch that is only checked (dry_run), or that changes nothing.
func (c *call) answerBatchPreview(entries []batchEntry, dry bool) {
	out := proposedChange{state: changeUnchanged}
	if dry {
		out.state = "checked"
	}
	c.ok(out.viewAs("changes", batchViews(entries)), nil)
}

// answerBatch answers a batch that was proposed, by where it stands.
func (c *call) answerBatch(out proposedChange, entries []batchEntry) {
	views := batchViews(entries)
	switch {
	case out.state == changeUnchanged:
		c.ok(out.viewAs("changes", views), nil)
	case out.state != changeMerged:
		c.w.Header().Set("Location", "/v1/proposals/"+out.proposal.ID)
		c.accepted(out.viewAs("changes", views), map[string]any{})
	default:
		c.ok(out.viewAs("changes", views), nil)
	}
}
