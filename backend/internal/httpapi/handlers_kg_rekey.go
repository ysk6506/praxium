package httpapi

import (
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The routes of the job that moves a KG to the hash key of the installation (ADR-0254 decision 3).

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
