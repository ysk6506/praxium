package httpapi

import (
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/alert"
)

// The alerts (ADR-0216, REQ-184, REQ-548): the rules in force, the issues the health made and how each stands, and the way alerts go. A caller reads the issues
// whose root cause it sees (kgread.Service.AlertList is the one place that judges it, over the scope of the health); the operator takes an issue, holds it
// back for a time and lets it go again. Every change is in the audit record.

// alertWriters are the roles that may take an issue and hold it back.
var alertWriters = []string{string(access.RoleOperator), string(access.RoleAdmin)}

func alertRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/alert-rules", reader, (*call).listAlertRules),
		get("/v1/alert-heartbeat", reader, (*call).alertHeartbeat),
		get("/v1/alerts", reader, (*call).listAlerts),
		get("/v1/alerts/{alert_id}", reader, (*call).getAlert),
		{method: "POST", path: "/v1/alerts/{alert_id}:acknowledge", roles: alertWriters, handle: (*call).acknowledgeAlert, mux: "/v1/alerts/{alert_action}"},
		{method: "POST", path: "/v1/alerts/{alert_id}:silence", roles: alertWriters, handle: (*call).silenceAlert, mux: "/v1/alerts/{alert_action}"},
		{method: "POST", path: "/v1/alerts/{alert_id}:unsilence", roles: alertWriters, handle: (*call).unsilenceAlert, mux: "/v1/alerts/{alert_action}"},
	}
}

// alertsReady answers server.unavailable when the server makes no alerts.
func (c *call) alertsReady() bool {
	if p := c.v().read.ReadyAlerts(); p != nil {
		c.failProblem(p)
		return false
	}
	return true
}

// listAlertRules serves GET /v1/alert-rules: the rules in force, the ones the product brings and the ones of the definitions over them.
func (c *call) listAlertRules() {
	if !c.alertsReady() {
		return
	}
	req := c.request()
	rules, p := c.v().read.AlertRules(c.r.Context(), req)
	if p != nil {
		c.failProblem(p)
		return
	}
	d := &listDef{filters: map[string][]string{"kind": opsEqIn, "severity": opsEqIn, "route": opsEqIn, "enabled": opsEqIn, "origin": opsEqIn},
		sorts: []string{"rule_id", "kind", "severity"}, defSort: []string{"rule_id"}}
	for _, r := range rules {
		enabled := "false"
		if r.Enabled {
			enabled = "true"
		}
		d.rows = append(d.rows, row{id: r.ID, out: r.View(), vals: map[string]any{"rule_id": r.ID, "kind": r.Kind, "severity": r.Severity, "route": r.Route, "enabled": enabled, "origin": r.Origin}})
	}
	d = finishFields(d, "rule_id", "kind", "severity", "route", "enabled", "origin", "match", "min_state")
	c.serveList(d, "", bodyETag, nil)
}

// listAlerts serves GET /v1/alerts?kg=: the issues of a KG whose root cause the caller sees.
func (c *call) listAlerts() {
	if !c.alertsReady() {
		return
	}
	req := c.request()
	req.KG = c.kgQuery()
	l, p := c.v().read.AlertList(c.r.Context(), req)
	if p != nil {
		c.failProblem(p)
		return
	}
	d := &listDef{filters: map[string][]string{"state": opsEqIn, "severity": opsEqIn, "rule_id": opsEqIn, "route": opsEqIn, "root_kind": opsEqIn, "root_id": opsEqIn},
		sorts: []string{"opened_at", "severity", "state"}, defSort: []string{"-opened_at"}}
	for _, v := range l.Views {
		is := v.Issue
		d.rows = append(d.rows, row{id: is.ID, out: c.alertOut(alertViewWithTag(v.JSON())), vals: map[string]any{"state": is.State, "severity": is.Severity, "rule_id": is.RuleID, "route": is.Route,
			"root_kind": is.RootKind, "root_id": is.RootID, "opened_at": stamp(is.OpenedAt)}})
	}
	d = finishFields(d, "issue_id", "kg", "kg_alias", "state", "root_kind", "root_id", "check", "recurrence", "severity", "rule_id", "route", "first_opened_at", "opened_at", "resolved_at",
		"acknowledged_by", "acknowledged_at", "silenced_until", "members", "hidden_members", "some_hidden", "etag")
	extra := c.kgRef(req.KG).Fields()
	extra["some_hidden"] = l.SomeHidden
	if l.Hidden != nil {
		extra["hidden_count"] = *l.Hidden
	}
	c.serveList(d, "", bodyETag, extra, "kg")
}

// getAlert serves GET /v1/alerts/{alert_id}: one issue with its occurrences, its silences and how each was handed over.
func (c *call) getAlert() {
	d, p := c.v().read.AlertGet(c.r.Context(), c.subject, c.trace, c.r.PathValue("alert_id"))
	if p != nil {
		c.failProblem(p)
		return
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.w.Header().Set("ETag", alertTag(d.View.JSON()))
	out := d.JSON()
	out["etag"] = alertTag(out)
	c.ok(c.alertOut(out), c.alertActions(d))
}

// acknowledgeAlert serves POST /v1/alerts/{alert_id}:acknowledge: the open occurrence is taken by the caller. Taking it again says no more than the first time.
func (c *call) acknowledgeAlert() {
	id, ok := c.actionID("alert_action", "acknowledge")
	if !ok || !c.alertsReady() {
		return
	}
	if !c.readIdempotent(&struct{}{}) {
		return
	}
	if !c.alertIfMatch(id) {
		return
	}
	occ, changed, p := c.v().read.AlertAcknowledge(c.r.Context(), c.subject, c.trace, id)
	if p != nil {
		c.failProblem(p)
		return
	}
	if changed {
		c.audit(access.ActionAlertAcknowledged, "alert_id", id, "recurrence", occ.Recurrence)
	}
	c.alertTagNow(id)
	meta := c.alertActionsOf(id)
	meta["changed"] = changed
	c.ok(occ.JSON(), meta)
}

// silenceBody is the body of :silence.
type silenceBody struct {
	Until  string `json:"until"`
	Reason string `json:"reason"`
}

// silenceAlert serves POST /v1/alerts/{alert_id}:silence: the issue is held back from the hand-over until the time. The events still tell it.
func (c *call) silenceAlert() {
	id, ok := c.actionID("alert_action", "silence")
	if !ok || !c.alertsReady() {
		return
	}
	var b silenceBody
	if !c.readIdempotent(&b) {
		return
	}
	until, err := time.Parse(time.RFC3339, b.Until)
	if err != nil {
		c.fail("invalid_input.field_format", nil, field("/until", "invalid_input.field_format", map[string]any{"expected": "a time in RFC 3339"}))
		return
	}
	if len(b.Reason) > 256 {
		c.fail("invalid_input.field", nil, field("/reason", "invalid_input.field_format", map[string]any{"expected": "at most 256 characters"}))
		return
	}
	if !c.alertIfMatch(id) {
		return
	}
	sl, p := c.v().read.AlertSilence(c.r.Context(), c.subject, c.trace, id, until, b.Reason)
	if p != nil {
		c.failProblem(p)
		return
	}
	c.audit(access.ActionAlertSilenced, "alert_id", id, "until", stamp(sl.Until))
	c.alertTagNow(id)
	c.ok(sl.JSON(), c.alertActionsOf(id))
}

// unsilenceAlert serves POST /v1/alerts/{alert_id}:unsilence: the issue is handed over again.
func (c *call) unsilenceAlert() {
	id, ok := c.actionID("alert_action", "unsilence")
	if !ok || !c.alertsReady() {
		return
	}
	if !c.readIdempotent(&struct{}{}) {
		return
	}
	if !c.alertIfMatch(id) {
		return
	}
	ended, p := c.v().read.AlertEndSilence(c.r.Context(), c.subject, c.trace, id)
	if p != nil {
		c.failProblem(p)
		return
	}
	if ended {
		c.audit(access.ActionAlertSilenceEnded, "alert_id", id)
	}
	c.alertTagNow(id)
	meta := c.alertActionsOf(id)
	meta["changed"] = ended
	c.ok(map[string]any{"issue_id": id, "silenced": false}, meta)
}

// alertHeartbeat serves GET /v1/alert-heartbeat: whether the way alerts go is well, and when a heartbeat last went to each route. Someone outside who hears no
// alert reads this (or the heartbeat the route gets) to tell "nothing is wrong" from "the alerts do not go" (ADR-0013).
func (c *call) alertHeartbeat() {
	if !c.alertsReady() {
		return
	}
	h, p := c.v().read.AlertHeartbeat(c.r.Context(), c.request())
	if p != nil {
		c.failProblem(p)
		return
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(h.JSON(), nil)
}

// alertActions lists what the caller may do with an issue: taking and holding back need an open issue, and ending a silence needs a silence that holds it.
func (c *call) alertActions(d alert.Detail) map[string]any {
	open := d.Issue.State == alert.StateOpen
	held := false
	if sl := d.Silence; sl != nil && sl.EndedAt == nil && sl.Until.After(c.s.clock.Now()) {
		held = true
	}
	return actionsMeta(c.roleHint("acknowledge", alertWriters, open), c.roleHint("silence", alertWriters, open), c.roleHint("unsilence", alertWriters, held))
}

// alertActionsOf reads the issue again and lists its actions; an issue that cannot be read lists them all as refused by the state.
func (c *call) alertActionsOf(id string) map[string]any {
	d, p := c.v().read.AlertGet(c.r.Context(), c.subject, c.trace, id)
	if p != nil {
		return actionsMeta(c.roleHint("acknowledge", alertWriters, false), c.roleHint("silence", alertWriters, false), c.roleHint("unsilence", alertWriters, false))
	}
	return c.alertActions(d)
}

// alertOut gives the KG of an issue as kg and kg_alias (ADR-0253 decision 4). The tag of an issue does not cover it.
func (c *call) alertOut(m map[string]any) map[string]any {
	c.putKG(m, "kg")
	return m
}
