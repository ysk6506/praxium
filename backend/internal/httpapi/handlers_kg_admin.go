package httpapi

import (
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The routes of the life of a KG (ADR-0254): POST /v1/kgs makes an empty KG, DELETE /v1/kgs/{kg} asks for its deletion, which two people approve
// (/v1/kg-deletions), and /v1/kgs/{kg}/rekeys moves a KG to the hash key of the installation as a job.

var featureKGAdmin = feature{"kg_admin", "", "postgres"}

var kgNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func kgAdminRoutes() []routeSpec {
	return []routeSpec{
		post("/v1/kgs", admins, (*call).createKG),
		{method: "DELETE", path: "/v1/kgs/{kg}", roles: admins, handle: (*call).requestKGDeletion},
		get("/v1/kg-deletions", reader, (*call).listKGDeletions),
		get("/v1/kg-deletions/{deletion_id}", reader, (*call).getKGDeletion),
		{method: "POST", path: "/v1/kg-deletions/{deletion_id}:approve", roles: approvers, handle: (*call).approveKGDeletion, mux: "/v1/kg-deletions/{deletion_action}"},
		{method: "POST", path: "/v1/kg-deletions/{deletion_id}:cancel", roles: admins, handle: (*call).cancelKGDeletion, mux: "/v1/kg-deletions/{deletion_action}"},
		{method: "POST", path: "/v1/kg-deletions/{deletion_id}:retry", roles: admins, handle: (*call).retryKGDeletion, mux: "/v1/kg-deletions/{deletion_action}"},
		post("/v1/kgs/{kg}/rekeys", admins, (*call).startKGRekey),
		get("/v1/kgs/{kg}/rekeys", admins, (*call).listKGRekeys),
		get("/v1/kgs/{kg}/rekeys/{rekey_id}", admins, (*call).getKGRekey),
		{method: "POST", path: "/v1/kgs/{kg}/rekeys/{rekey_id}:cancel", roles: admins, handle: (*call).cancelKGRekey, mux: "/v1/kgs/{kg}/rekeys/{rekey_action}"},
	}
}

// kgAdminService is the service of the lifecycle, or the answer of a server whose store keeps none.
func (c *call) kgAdminService() (KGAdmin, bool) {
	if c.s.kgAdmin == nil {
		c.featureOff(featureKGAdmin)
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.kgAdmin, true
}

// kgAdminError answers an error of the lifecycle service.
func (c *call) kgAdminError(err error, resource, id string) {
	switch kernel.CodeOf(err) {
	case kernel.CodeInvalidValue:
		c.fail("invalid_input.field", map[string]any{"message": kgread.PlainMessage(err)})
	case kernel.CodeNotFound:
		c.notFound(resource, id)
	case kernel.CodeConflict:
		c.fail("conflict.state_not_allowed", map[string]any{"resource": resource, "id": id, "message": kgread.PlainMessage(err)})
	case graph.CodeKGNotFound:
		c.failErr(err)
	default:
		c.s.log.Error("the KG service failed", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
	}
}

type kgCreateBody struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

// kgCreateErrors are the wrong fields of a request to make a KG: the production KG is named main, any other has a name of the pattern and is not named main.
func kgCreateErrors(body kgCreateBody, role graph.Role) []fieldError {
	var errs []fieldError
	switch {
	case body.Name == "":
		errs = append(errs, field("/name", "invalid_input.field_required", map[string]any{}))
	case role == graph.RoleProduction && body.Name != graph.MainAlias:
		errs = append(errs, field("/name", "invalid_input.field_format", map[string]any{"expected": "main: the production KG is named main"}))
	case role != graph.RoleProduction && (body.Name == graph.MainAlias || !kgNamePattern.MatchString(body.Name)):
		errs = append(errs, field("/name", "invalid_input.field_format", map[string]any{"expected": "1 to 63 characters of a-z, 0-9, _ and -, not main"}))
	}
	if role != graph.RoleProduction && role != graph.RoleTest && role != graph.RoleCandidate {
		errs = append(errs, field("/role", "invalid_input.field_format", map[string]any{"expected": "production, test or candidate"}))
	}
	return errs
}

// createKG serves POST /v1/kgs: an empty KG with the role asked, which a trial or a run can use at once.
func (c *call) createKG() {
	svc, ok := c.kgAdminService()
	if !ok || !c.graphReady() {
		return
	}
	var body kgCreateBody
	if !c.readIdempotent(&body) {
		return
	}
	role := graph.Role(body.Role)
	if errs := kgCreateErrors(body, role); len(errs) > 0 {
		c.fail("invalid_input.field", nil, errs...)
		return
	}
	kg, err := svc.CreateKG(c.r.Context(), KGCreate{Name: body.Name, Role: role})
	if err != nil {
		c.kgAdminError(err, "kg", body.Name)
		return
	}
	c.audit("kg_created", "kg", kg.ID.String(), "name", kg.Name, "role", string(kg.Role))
	c.r.SetPathValue("kg", kg.ID.String())
	view, ok := c.kgAnswer(kg)
	if !ok {
		return
	}
	c.w.Header().Set("Location", "/v1/kgs/"+kg.ID.String())
	c.createdWith(view, map[string]any{"allowed_actions": c.allowedActions("kg", kg.ID.String())})
}

// addAdminViews puts what the lifecycle knows of a KG into its view: the hash key and the request to delete it that is open.
func (c *call) addAdminViews(kg graph.KG, view map[string]any) {
	view["hash_key"], view["deletion"] = nil, nil
	if c.s.kgAdmin == nil {
		return
	}
	hk, err := c.s.kgAdmin.HashKey(c.r.Context(), kg.ID)
	if err == nil {
		view["hash_key"] = map[string]any{"generation": hk.Generation, "needs_rekey": hk.NeedsRekey}
	}
	if d, found, err := c.s.kgAdmin.OpenDeletion(c.r.Context(), kg.ID); err == nil && found {
		view["deletion"] = map[string]any{"id": kernel.DeletionRef(d.No), "state": d.State}
	}
}

// deletionNeed is what a deletion asks of its approvals: the need of the highest risk (R3).
func deletionNeed() definitions.ApprovalNeed { return proposalcheck.NeedOf(proposalcheck.R3) }

func deletionProposal(d KGDeletion) definitions.Proposal {
	return definitions.Proposal{ContentHash: d.ContentHash, Approvals: d.Approvals}
}

// deletionView names the KG as every answer does (kg and kg_alias), and keeps its name, which the record holds after the KG is gone.
func (c *call) deletionView(d KGDeletion) map[string]any {
	view := map[string]any{
		"id": kernel.DeletionRef(d.No), "kg": d.KG, "kg_name": d.KGName, "state": d.State, "risk": string(proposalcheck.R3),
		"requested_by": d.RequestedBy, "reason": textOrNil(d.Reason), "requested_at": d.RequestedAt.UTC().Format(time.RFC3339),
		"content_hash": d.ContentHash, "ended_at": nil, "error": nil,
		"approvals": approvalViews(d.Approvals),
	}
	c.putKG(view, "kg")
	if d.EndedAt != nil {
		view["ended_at"] = d.EndedAt.UTC().Format(time.RFC3339)
	}
	if d.ErrorCode != "" {
		view["error"] = map[string]any{"code": d.ErrorCode, "message": d.ErrorText}
	}
	if d.State == "awaiting_approval" {
		view["approval_requirements"] = approvalRequirementsView(deletionNeed(), deletionProposal(d))
	}
	view["graph_store_copy"] = nil
	if d.GraphCopy != "" {
		view["graph_store_copy"] = map[string]any{"state": d.GraphCopy, "name": textOrNil(d.GraphName)}
	}
	return view
}

func approvalViews(list []definitions.Approval) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, a := range list {
		out = append(out, map[string]any{"by": actorView(a.By), "roles": nonNilStrings(a.Roles), "at": a.At.UTC().Format(time.RFC3339), "solo": a.Solo})
	}
	return out
}

func (c *call) deletionMeta(d KGDeletion) map[string]any {
	waiting := d.State == "awaiting_approval"
	return map[string]any{"allowed_actions": []allowedAction{
		c.abilityHint("approve", access.AbilityApprove, "kg-deletion", kernel.DeletionRef(d.No), waiting),
		c.abilityHint("cancel", access.AbilityManageKGs, "kg-deletion", kernel.DeletionRef(d.No), waiting),
		c.abilityHint("retry", access.AbilityManageKGs, "kg-deletion", kernel.DeletionRef(d.No), d.State == "failed"),
	}}
}

// requestKGDeletion serves DELETE /v1/kgs/{kg}: nothing is deleted by it. It keeps a request that two approvals start (ADR-0254 decision 2).
func (c *call) requestKGDeletion() {
	svc, ok := c.kgAdminService()
	if !ok || !c.graphReady() {
		return
	}
	ref := c.r.PathValue("kg")
	kg, err := c.s.kgs.GetKG(c.r.Context(), ref)
	if err != nil {
		c.failErr(err)
		return
	}
	if !c.kgIfMatch(ref) {
		return
	}
	if confirm := c.r.URL.Query().Get("confirm"); confirm != kg.Name {
		c.fail("invalid_input.param_invalid", map[string]any{"param": "confirm", "message": "confirm names the KG to delete: " + strconv.Quote(kg.Name)})
		return
	}
	d, err := svc.RequestDeletion(c.r.Context(), kg, c.subject.ID, c.r.URL.Query().Get("reason"))
	if err != nil {
		c.kgAdminError(err, "kg", ref)
		return
	}
	c.audit("kg_deletion_requested", "deletion_id", kernel.DeletionRef(d.No), "kg", kg.ID.String(), "risk", string(proposalcheck.R3))
	c.w.Header().Set("Location", "/v1/kg-deletions/"+kernel.DeletionRef(d.No))
	c.accepted(c.deletionView(d), c.deletionMeta(d))
}

func (c *call) deletionNumber(text string) (int64, bool) {
	no, ok := kernel.ParseDeletionRef(text)
	if !ok {
		c.notFound("kg-deletion", text)
	}
	return no, ok
}

func (c *call) listKGDeletions() {
	svc, ok := c.kgAdminService()
	if !ok {
		return
	}
	items, err := svc.Deletions(c.r.Context(), "", 0, 200)
	if err != nil {
		c.kgAdminError(err, "kg-deletion", "")
		return
	}
	def := &listDef{filters: map[string][]string{"state": opsText}, sorts: []string{"requested_at"}, defSort: []string{"-requested_at"}}
	for _, d := range items {
		def.rows = append(def.rows, row{id: kernel.DeletionRef(d.No), out: c.deletionView(d), vals: map[string]any{"state": d.State, "requested_at": d.RequestedAt.UTC().Format(time.RFC3339)}})
	}
	c.serveList(finishFields(def, "id", "kg", "kg_alias", "kg_name", "state", "risk", "requested_by", "reason", "requested_at", "content_hash", "ended_at", "error", "approvals", "approval_requirements"), "kg-deletions", bodyETag, nil)
}

func (c *call) getKGDeletion() {
	svc, ok := c.kgAdminService()
	if !ok {
		return
	}
	id := c.r.PathValue("deletion_id")
	no, ok := c.deletionNumber(id)
	if !ok {
		return
	}
	d, err := svc.Deletion(c.r.Context(), no)
	if err != nil {
		c.kgAdminError(err, "kg-deletion", id)
		return
	}
	c.kgOK(c.deletionView(d), c.deletionMeta(d))
}

// approvalRefused answers a deletion that this caller may not approve: the one who asked for it does not (unless the deployment allows the single approval), and nobody approves twice.
func (c *call) approvalRefused(d KGDeletion, id string, solo bool) bool {
	switch {
	case d.RequestedBy == c.subject.ID && !solo:
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "kg-deletion", "id": id, "reason": definitions.RefusedSelf, "message": "the one who asked for the deletion does not approve it"})
	case slices.ContainsFunc(d.Approvals, func(a definitions.Approval) bool { return a.By.ID == c.subject.ID }):
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "kg-deletion", "id": id, "reason": definitions.RefusedDuplicate, "message": "this caller approved the deletion already"})
	default:
		return false
	}
	return true
}

// approveKGDeletion serves POST /v1/kg-deletions/{deletion_id}:approve. The approvals are counted as the approvals of a proposal of the highest risk: two
// people, one of them an admin; the deletion starts with the approval that meets the need.
func (c *call) approveKGDeletion() {
	svc, ok := c.kgAdminService()
	if !ok {
		return
	}
	id, ok := c.actionID("deletion_action", "approve")
	if !ok {
		return
	}
	no, ok := c.deletionNumber(id)
	if !ok || !c.readIdempotent(&struct{}{}) {
		return
	}
	if !c.holdsAnyOf(approverRoleNames()) {
		c.failRole(access.AbilityApprove, "approve the deletion of a KG", nil)
		return
	}
	d, err := svc.Deletion(c.r.Context(), no)
	if err != nil {
		c.kgAdminError(err, "kg-deletion", id)
		return
	}
	if d.State != "awaiting_approval" {
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "kg-deletion", "id": id, "message": "the deletion is " + d.State + ", so it takes no approval"})
		return
	}
	solo := c.s.soloApproval
	if c.approvalRefused(d, id, solo) {
		return
	}
	a := definitions.Approval{By: definitions.Actor{ID: c.subject.ID, Kind: definitions.ActorPerson}, ContentHash: d.ContentHash, At: c.s.clock.Now(), Solo: solo, Roles: c.heldRoles()}
	approvals := append(slices.Clone(d.Approvals), a)
	met := deletionNeed().Met(approvals, d.ContentHash, solo)
	d, err = svc.ApproveDeletion(c.r.Context(), no, approvals, solo, met)
	if err != nil {
		c.kgAdminError(err, "kg-deletion", id)
		return
	}
	c.audit("kg_deletion_approved", "deletion_id", id, "kg", d.KG, "solo", solo, "met", met)
	if met {
		c.accepted(c.deletionView(d), c.deletionMeta(d))
		return
	}
	c.ok(c.deletionView(d), c.deletionMeta(d))
}

type deletionRetryBody struct {
	LeaveGraphCopy bool `json:"leave_graph_copy"`
}

// retryKGDeletion serves POST /v1/kg-deletions/{deletion_id}:retry: a deletion that failed (the copy in a graph store could not be removed, or the store could not delete
// the KG) goes on with the approvals it has. With leave_graph_copy the KG is deleted although the copy cannot be removed; the request then names the copy that stays,
// for the operator of the graph store to remove.
func (c *call) retryKGDeletion() {
	svc, ok := c.kgAdminService()
	if !ok {
		return
	}
	id, ok := c.actionID("deletion_action", "retry")
	if !ok {
		return
	}
	no, ok := c.deletionNumber(id)
	if !ok {
		return
	}
	var body deletionRetryBody
	if !c.readIdempotent(&body) {
		return
	}
	d, err := svc.RetryDeletion(c.r.Context(), no, body.LeaveGraphCopy)
	if err != nil {
		c.kgAdminError(err, "kg-deletion", id)
		return
	}
	c.audit("kg_deletion_retried", "deletion_id", id, "kg", d.KG, "leave_graph_copy", body.LeaveGraphCopy)
	c.accepted(c.deletionView(d), c.deletionMeta(d))
}

func (c *call) cancelKGDeletion() {
	svc, ok := c.kgAdminService()
	if !ok {
		return
	}
	id, ok := c.actionID("deletion_action", "cancel")
	if !ok {
		return
	}
	no, ok := c.deletionNumber(id)
	if !ok || !c.readIdempotent(&struct{}{}) {
		return
	}
	d, err := svc.CancelDeletion(c.r.Context(), no)
	if err != nil {
		c.kgAdminError(err, "kg-deletion", id)
		return
	}
	c.audit("kg_deletion_canceled", "deletion_id", id, "kg", d.KG)
	c.ok(c.deletionView(d), c.deletionMeta(d))
}

func (c *call) rekeyView(r KGRekey) map[string]any {
	view := map[string]any{
		"id": kernel.RekeyRef(r.No), "kg": r.KG, "state": r.State, "requested_by": r.RequestedBy, "requested_at": r.RequestedAt.UTC().Format(time.RFC3339),
		"ended_at": nil, "cancel_asked": r.CancelAsked, "result": nil, "error": nil,
	}
	c.putKG(view, "kg")
	if r.EndedAt != nil {
		view["ended_at"] = r.EndedAt.UTC().Format(time.RFC3339)
	}
	if r.State == "succeeded" {
		res := map[string]any{"objects": r.Objects, "links": r.Links, "already": r.Already, "sealed_version": nil}
		if r.SealedNo > 0 {
			res["sealed_version"] = r.SealedNo
		}
		view["result"] = res
	}
	if r.ErrorCode != "" {
		view["error"] = map[string]any{"code": r.ErrorCode, "message": r.ErrorText}
	}
	return view
}

func (c *call) rekeyMeta(r KGRekey) map[string]any {
	return map[string]any{"allowed_actions": []allowedAction{c.abilityHint("cancel", access.AbilityManageKGs, "kg-rekey", kernel.RekeyRef(r.No), r.State == "running")}}
}

// rekeyTarget finds the KG of the path and the service.
func (c *call) rekeyTarget() (KGAdmin, graph.KG, bool) {
	svc, ok := c.kgAdminService()
	if !ok || !c.graphReady() {
		return nil, graph.KG{}, false
	}
	kg, err := c.s.kgs.GetKG(c.r.Context(), c.r.PathValue("kg"))
	if err != nil {
		c.failErr(err)
		return nil, graph.KG{}, false
	}
	return svc, kg, true
}

// startKGRekey serves POST /v1/kgs/{kg}/rekeys: the job starts in the background and the answer is the job, 202.
func (c *call) startKGRekey() {
	svc, kg, ok := c.rekeyTarget()
	if !ok || !c.readIdempotent(&struct{}{}) {
		return
	}
	r, err := svc.StartRekey(c.r.Context(), kg, c.subject.ID)
	if err != nil {
		c.kgAdminError(err, "kg", kg.ID.String())
		return
	}
	c.audit("kg_rekey_started", "rekey_id", kernel.RekeyRef(r.No), "kg", kg.ID.String())
	c.w.Header().Set("Location", "/v1/kgs/"+kg.ID.String()+"/rekeys/"+kernel.RekeyRef(r.No))
	c.accepted(c.rekeyView(r), c.rekeyMeta(r))
}

func (c *call) listKGRekeys() {
	svc, kg, ok := c.rekeyTarget()
	if !ok {
		return
	}
	items, err := svc.Rekeys(c.r.Context(), kg.ID, 0, 200)
	if err != nil {
		c.kgAdminError(err, "kg", kg.ID.String())
		return
	}
	def := &listDef{filters: map[string][]string{"state": opsText}, sorts: []string{"requested_at"}, defSort: []string{"-requested_at"}}
	for _, r := range items {
		def.rows = append(def.rows, row{id: kernel.RekeyRef(r.No), out: c.rekeyView(r), vals: map[string]any{"state": r.State, "requested_at": r.RequestedAt.UTC().Format(time.RFC3339)}})
	}
	c.serveList(finishFields(def, "id", "kg", "kg_alias", "state", "requested_by", "requested_at", "ended_at", "cancel_asked", "result", "error"), "kg-rekeys", bodyETag, nil)
}

func (c *call) rekeyNumber(text string) (int64, bool) {
	no, ok := kernel.ParseRekeyRef(text)
	if !ok {
		c.notFound("kg-rekey", text)
	}
	return no, ok
}

func (c *call) getKGRekey() {
	svc, kg, ok := c.rekeyTarget()
	if !ok {
		return
	}
	id := c.r.PathValue("rekey_id")
	no, ok := c.rekeyNumber(id)
	if !ok {
		return
	}
	r, err := svc.Rekey(c.r.Context(), kg.ID, no)
	if err != nil {
		c.kgAdminError(err, "kg-rekey", id)
		return
	}
	c.kgOK(c.rekeyView(r), c.rekeyMeta(r))
}

func (c *call) cancelKGRekey() {
	svc, kg, ok := c.rekeyTarget()
	if !ok {
		return
	}
	id, ok := c.actionID("rekey_action", "cancel")
	if !ok {
		return
	}
	no, ok := c.rekeyNumber(id)
	if !ok || !c.readIdempotent(&struct{}{}) {
		return
	}
	r, err := svc.CancelRekey(c.r.Context(), kg.ID, no)
	if err != nil {
		c.kgAdminError(err, "kg-rekey", id)
		return
	}
	c.audit("kg_rekey_cancel_asked", "rekey_id", id, "kg", kg.ID.String())
	c.accepted(c.rekeyView(r), c.rekeyMeta(r))
}
