package httpapi

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// The grants and the audit record (ADR-0194): who may do what in which scope and up to which grade, and what the server wrote down. The admin makes and
// revokes a grant; the admin and the auditor read both lists.

var (
	// grantReaders read the grants and the audit record.
	grantReaders = []string{string(access.RoleAdmin), string(access.RoleAuditor)}
)

func grantRoutes() []routeSpec {
	revoke := routeSpec{method: "POST", path: "/v1/grants/{grant_id}:revoke", roles: admins, handle: (*call).revokeGrant, mux: "/v1/grants/{grant_action}"}
	return []routeSpec{
		get("/v1/grants", grantReaders, (*call).listGrants),
		post("/v1/grants", admins, (*call).createGrant),
		get("/v1/grants/{grant_id}", grantReaders, (*call).getGrant),
		revoke,
		get("/v1/audit-records", grantReaders, (*call).listAuditRecords),
	}
}

// grantStore is the management of the grants, or the answer of a server that has none (the development authenticator).
func (c *call) grantStore() (access.GrantStore, bool) {
	if c.s.grants == nil {
		c.featureOff(featureAccess)
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.grants, true
}

func grantView(g access.Grant, now time.Time) map[string]any {
	members := make([]map[string]any, 0, len(g.Scope.Members))
	for _, m := range g.Scope.Members {
		members = append(members, map[string]any{"kind": m.Kind, "id": m.ID})
	}
	var delegate any
	if g.Delegate != nil {
		roles := make([]string, len(g.Delegate.GrantableRoles))
		for i, r := range g.Delegate.GrantableRoles {
			roles[i] = string(r)
		}
		delegate = map[string]any{"grantable_roles": roles}
	}
	conds := make(map[string]any, len(g.Scope.Conditions))
	for k, v := range g.Scope.Conditions {
		conds[k] = nonNilStrings(v)
	}
	return map[string]any{
		"id": g.ID, "subject_id": g.SubjectID, "subject_kind": string(g.SubjectKind), "role": string(g.Role),
		"scope": map[string]any{"kgs": nonNilStrings(g.Scope.KGs), "members": members, "object_conditions": conds}, "max_grade": string(g.MaxGrade),
		"state": g.State(now), "reason": g.Reason, "granted_by": g.GrantedBy, "granted_at": timeText(g.GrantedAt),
		"expires_at": timeText(g.ExpiresAt), "revoked_at": timeText(g.RevokedAt), "revoked_by": textOrNil(g.RevokedBy), "delegate": delegate,
		"etag": grantETag(g),
	}
}

// grantETag is the entity tag of a grant (ADR-0225): a grant is never edited, it is only revoked, so the tag follows who revoked it and when. The state that time
// gives it (expired) is not part of it.
func grantETag(g access.Grant) string {
	return tagOfFields(map[string]any{"id": g.ID, "revoked_at": timeText(g.RevokedAt), "revoked_by": g.RevokedBy})
}

func grantList(items []access.Grant, now time.Time) *listDef {
	d := &listDef{
		filters: map[string][]string{"subject_id": opsEqIn, "role": opsEqIn, "state": opsEqIn, "max_grade": opsEqIn},
		sorts:   []string{"granted_at", "subject_id"}, defSort: []string{"subject_id", "granted_at"},
	}
	for _, g := range items {
		d.rows = append(d.rows, row{id: g.ID, out: grantView(g, now), vals: map[string]any{
			"subject_id": g.SubjectID, "role": string(g.Role), "state": g.State(now), "max_grade": string(g.MaxGrade),
			"granted_at": g.GrantedAt.UTC().Format(time.RFC3339),
		}})
	}
	return finishFields(d, "id", "subject_id", "subject_kind", "role", "scope", "max_grade", "state", "reason", "granted_by", "granted_at", "expires_at", "revoked_at", "revoked_by", "delegate", "etag")
}

func (c *call) listGrants() {
	store, ok := c.grantStore()
	if !ok {
		return
	}
	items, err := store.ListGrants(c.r.Context(), "")
	if err != nil {
		c.idError(err)
		return
	}
	c.serveList(grantList(items, c.s.clock.Now()), "identity", "", nil)
}

// getGrant serves GET /v1/grants/{grant_id}: one grant, with the tag a revoke of it names in If-Match (ADR-0225).
func (c *call) getGrant() {
	store, ok := c.grantStore()
	if !ok {
		return
	}
	g, err := store.GetGrant(c.r.Context(), c.r.PathValue("grant_id"))
	if err != nil {
		c.idError(err)
		return
	}
	c.w.Header().Set("ETag", grantETag(g))
	c.ok(grantView(g, c.s.clock.Now()), c.grantActions(g))
}

type grantBody struct {
	SubjectID string `json:"subject_id"`
	Role      string `json:"role"`
	Scope     struct {
		KGs        []string            `json:"kgs"`
		Members    []access.Member     `json:"members"`
		Conditions map[string][]string `json:"object_conditions"`
	} `json:"scope"`
	MaxGrade  string `json:"max_grade"`
	Reason    string `json:"reason"`
	ExpiresAt string `json:"expires_at"`
	Delegate  *struct {
		GrantableRoles []string `json:"grantable_roles"`
	} `json:"delegate"`
}

func (c *call) createGrant() {
	store, ok := c.grantStore()
	if !ok {
		return
	}
	var body grantBody
	if !c.readIdempotent(&body) {
		return
	}
	role, known := access.ParseRole(body.Role)
	if !known {
		c.fail("invalid_input.field", nil, field("/role", "invalid_input.field_format", map[string]any{"reason": "The role must be one of the eight roles: " + strings.Join(allRoleNames(), ", ") + "."}))
		return
	}
	req := access.GrantRequest{SubjectID: body.SubjectID, Role: role, Scope: access.Scope{KGs: body.Scope.KGs, Members: body.Scope.Members, Conditions: body.Scope.Conditions},
		MaxGrade: access.Grade(body.MaxGrade), Reason: body.Reason}
	if body.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339, body.ExpiresAt)
		if err != nil {
			c.fail("invalid_input.field", nil, field("/expires_at", "invalid_input.field_format", map[string]any{"expected": "a time as RFC 3339"}))
			return
		}
		req.ExpiresAt = t
	}
	if body.Delegate != nil {
		d := &access.Delegate{}
		for _, r := range body.Delegate.GrantableRoles {
			gr, known := access.ParseRole(r)
			if !known {
				c.fail("invalid_input.field", nil, field("/delegate/grantable_roles", "invalid_input.field_format", map[string]any{"reason": "The role " + strconv.Quote(r) + " is not one of the eight roles: " + strings.Join(allRoleNames(), ", ") + "."}))
				return
			}
			d.GrantableRoles = append(d.GrantableRoles, gr)
		}
		req.Delegate = d
	}
	g, err := store.CreateGrant(c.r.Context(), c.subject, req)
	if err != nil {
		c.idError(err)
		return
	}
	c.w.Header().Set("ETag", grantETag(g))
	c.createdWith(grantView(g, c.s.clock.Now()), c.grantActions(g))
}

func (c *call) revokeGrant() {
	store, ok := c.grantStore()
	if !ok {
		return
	}
	id, ok := c.actionID("grant_action", "revoke")
	if !ok || !c.readIdempotent(&struct{}{}) {
		return
	}
	have, err := store.GetGrant(c.r.Context(), id)
	if err != nil {
		c.idError(err)
		return
	}
	if !c.ifMatch(grantETag(have)) {
		return
	}
	g, err := store.RevokeGrant(c.r.Context(), c.subject, id)
	if err != nil {
		c.idError(err)
		return
	}
	c.w.Header().Set("ETag", grantETag(g))
	c.ok(grantView(g, c.s.clock.Now()), c.grantActions(g))
}

// auditReadCap is how many of the newest lines one list reads from the record before the list filters and pages them.
const auditReadCap = 5000

func (c *call) auditView(e access.AuditEntry) map[string]any {
	detail := e.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	out := map[string]any{
		"id": strconv.FormatInt(e.Seq, 10), "at": timeText(e.At), "actor": e.Actor, "actor_kind": textOrNil(e.ActorKind), "action": e.Action,
		"target_kind": textOrNil(e.TargetKind), "target_id": textOrNil(e.TargetID), "kg": textOrNil(e.KG), "kg_alias": nil, "outcome": e.Outcome,
		"trace_id": textOrNil(e.TraceID), "detail": detail,
	}
	c.putKG(out, "kg") // lines written before the record held ids name the KG by its alias; the answer gives the id and the alias either way
	return out
}

func (c *call) auditList(items []access.AuditEntry) *listDef {
	d := &listDef{
		filters: map[string][]string{"action": {"equals", "in", "prefix"}, "actor": opsEqIn, "target_kind": opsEqIn, "target_id": opsEqIn, "outcome": opsEqIn, "at": {"prefix", "range"}},
		sorts:   []string{"at", "seq", "action", "actor", "target_kind", "outcome"}, defSort: []string{"-seq"}, times: []string{"at"},
	}
	for _, e := range items {
		d.rows = append(d.rows, row{id: strconv.FormatInt(e.Seq, 10), out: c.auditView(e), vals: map[string]any{
			"action": e.Action, "actor": e.Actor, "target_kind": e.TargetKind, "target_id": e.TargetID, "outcome": e.Outcome, "at": e.At.UTC().Format(time.RFC3339),
			"seq": fmt.Sprintf("%020d", e.Seq),
		}})
	}
	return finishFields(d, "id", "at", "actor", "actor_kind", "action", "target_kind", "target_id", "kg", "kg_alias", "outcome", "trace_id", "detail")
}

// listAuditRecords serves GET /v1/audit-records. Every filter the record can judge is given to the record (auditPick), so a question about one secret, one
// person, one action or one period reads that part of the record, by an index, and not the newest few thousand lines; the list then applies the filters again
// to what it read, so that what the record did not judge is judged here. A read that reached auditReadCap says it is truncated (ADR-0225).
func (c *call) listAuditRecords() {
	if c.s.audits == nil {
		c.featureOff(featureAccess)
		return
	}
	c.w.Header().Set("Cache-Control", "no-store")
	pick := auditPick(c.r.URL.Query())
	items, err := c.s.audits.Query(c.r.Context(), pick)
	if err != nil {
		c.s.log.Error("the audit record could not be read", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
		return
	}
	def := c.auditList(items)
	if len(items) >= auditReadCap {
		def.cut = "read_cap"
	}
	c.serveList(def, "audit", "", nil)
}

// grantActions lists what the caller may do with a grant: revoking needs the ability to manage grants and a grant that is still in force.
func (c *call) grantActions(g access.Grant) map[string]any {
	return actionsMeta(c.abilityHint("revoke", access.AbilityManageGrants, "grant", g.ID, g.Active(c.s.clock.Now())))
}

// allRoleNames are the eight roles, as a grant names them.
func allRoleNames() []string { return roleNames(access.Roles()) }
