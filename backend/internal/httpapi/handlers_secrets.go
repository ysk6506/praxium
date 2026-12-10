package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// The routes of the secrets (REQ-475, secrets-and-encryption.md 9): the meta information is read like any other list, and the changes are
// the roles operator and admin's (until grants have a scope, a secret is not bound to "its" sources, so every secret is theirs). No route
// gives a value, and none keeps its body for an Idempotency-Key: the body holds the value, and a key would keep its hash. A repeated
// creation is told by the id (conflict), and a change, a new version and the retiring of one by the tag the caller read (If-Match, ADR-0225). Every change is one
// line of the audit log that names the secret and the version and never a value (REQ-497).

// secretWriters are the roles that may put in, replace, retire, bind and delete a secret.
var secretWriters = []string{string(access.RoleOperator), string(access.RoleAdmin)}

func secretRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/secrets", reader, (*call).listSecrets),
		post("/v1/secrets", secretWriters, (*call).createSecret),
		get("/v1/secrets/{secret_id}", reader, (*call).getSecret),
		{method: "PATCH", path: "/v1/secrets/{secret_id}", roles: secretWriters, handle: (*call).changeSecret},
		{method: "DELETE", path: "/v1/secrets/{secret_id}", roles: secretWriters, handle: (*call).deleteSecret},
		post("/v1/secrets/{secret_id}/versions", secretWriters, (*call).addSecretVersion),
		{method: "POST", path: "/v1/secrets/{secret_id}/versions/{version}:retire", roles: secretWriters, handle: (*call).retireSecretVersion,
			mux: "/v1/secrets/{secret_id}/versions/{version_action}"},
	}
}

func (c *call) secretService() (SecretAdmin, bool) {
	if c.s.secrets == nil {
		c.featureOff(featureIngest)
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.secrets, true
}

func secretView(m SecretInfo) map[string]any {
	versions := make([]map[string]any, 0, len(m.Versions))
	for _, v := range m.Versions {
		versions = append(versions, map[string]any{"version": v.Version, "created_at": timeText(v.CreatedAt), "retired_at": timeText(v.RetiredAt)})
	}
	hosts := make([]map[string]any, 0, len(m.AllowedHosts))
	for _, h := range m.AllowedHosts {
		hosts = append(hosts, map[string]any{"host": h.Host, "port": h.Port})
	}
	var current any
	if m.Version > 0 {
		current = m.Version
	}
	return map[string]any{"id": m.ID, "kind": m.Kind, "field_names": nonNilStrings(m.FieldNames), "version": current, "versions": versions,
		"created_at": timeText(m.CreatedAt), "scope": nonNilStrings(m.Scope), "allowed_hosts": hosts}
}

// secretETag is the tag of a secret as it is now: what a change of its scope or addresses is held to.
func secretETag(m SecretInfo) string {
	raw, _ := json.Marshal(secretView(m))
	return digestETag(raw)
}

func (c *call) listSecrets() {
	svc, ok := c.secretService()
	if !ok {
		return
	}
	all, err := svc.List(c.r.Context())
	if err != nil {
		c.secretError(err, "")
		return
	}
	d := &listDef{filters: map[string][]string{"kind": opsEqIn}, sorts: []string{"id"}, defSort: []string{"id"},
		outFields: []string{"allowed_hosts", "created_at", "etag", "field_names", "id", "kind", "rotation", "scope", "version", "versions"}}
	for _, m := range all {
		view := secretView(m)
		view["rotation"] = rotationOf(m, c.s.rotationDays, c.s.clock.Now())
		view["etag"] = secretETag(m)
		d.rows = append(d.rows, row{id: m.ID, out: view, vals: map[string]any{"id": m.ID, "kind": m.Kind}})
	}
	c.serveList(d, "secrets", "", nil)
}

func (c *call) getSecret() {
	svc, ok := c.secretService()
	if !ok {
		return
	}
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	id := c.r.PathValue("secret_id")
	m, err := svc.Get(c.r.Context(), id)
	if err != nil {
		c.secretError(err, id)
		return
	}
	c.w.Header().Set("ETag", secretETag(m))
	view := secretView(m)
	view["rotation"] = rotationOf(m, c.s.rotationDays, c.s.clock.Now())
	view["etag"] = secretETag(m)
	c.ok(view, c.secretActions())
}

type hostBody struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

func hostsOf(in []hostBody) []SecretHost {
	out := make([]SecretHost, 0, len(in))
	for _, h := range in {
		out = append(out, SecretHost{Host: h.Host, Port: h.Port})
	}
	return out
}

type secretCreateBody struct {
	ID           string            `json:"id"`
	Kind         string            `json:"kind"`
	Fields       map[string]string `json:"fields"`
	Scope        []string          `json:"scope"`
	AllowedHosts []hostBody        `json:"allowed_hosts"`
}

func (c *call) createSecret() {
	svc, ok := c.secretService()
	if !ok {
		return
	}
	var body secretCreateBody
	if !c.readBody(&body) {
		return
	}
	m, err := svc.Create(c.r.Context(), SecretCreate{ID: body.ID, Kind: body.Kind, Fields: body.Fields, Scope: body.Scope, AllowedHosts: hostsOf(body.AllowedHosts)})
	if err != nil {
		c.secretError(err, body.ID)
		return
	}
	c.audit("secret_created", "secret_id", m.ID, "kind", m.Kind, "version", m.Version, "scope", m.Scope, "allowed_hosts", len(m.AllowedHosts))
	c.w.Header().Set("Location", "/v1/secrets/"+m.ID)
	c.w.Header().Set("ETag", secretETag(m))
	c.createdWith(secretWithETag(m), c.secretActions())
}

type secretVersionBody struct {
	Fields map[string]string `json:"fields"`
}

func (c *call) addSecretVersion() {
	svc, ok := c.secretService()
	if !ok {
		return
	}
	id := c.r.PathValue("secret_id")
	var body secretVersionBody
	if !c.readBody(&body) {
		return
	}
	have, ok := c.secretMatches(svc, id)
	if !ok {
		return
	}
	// the version the caller read, which the tag names, is the one the new version follows: the store judges it again at the write
	m, err := svc.AddVersion(c.r.Context(), id, body.Fields, have.Version)
	if err != nil {
		c.secretError(err, id)
		return
	}
	c.audit("secret_version_added", "secret_id", m.ID, "version", m.Version)
	c.w.Header().Set("ETag", secretETag(m))
	c.createdWith(secretWithETag(m), c.secretActions())
}

func (c *call) retireSecretVersion() {
	svc, ok := c.secretService()
	if !ok {
		return
	}
	id := c.r.PathValue("secret_id")
	text, ok := c.actionID("version_action", "retire")
	if !ok {
		return
	}
	version, err := strconv.Atoi(text)
	if err != nil || version < 1 {
		c.notFound("secret-version", text)
		return
	}
	if !c.readBody(&struct{}{}) {
		return
	}
	if _, ok := c.secretMatches(svc, id); !ok {
		return
	}
	m, err := svc.RetireVersion(c.r.Context(), id, version)
	if err != nil {
		c.secretError(err, id)
		return
	}
	c.audit("secret_version_retired", "secret_id", m.ID, "retired_version", version, "version", m.Version)
	c.w.Header().Set("ETag", secretETag(m))
	c.ok(secretWithETag(m), c.secretActions())
}

type secretChangeBody struct {
	Scope        *[]string   `json:"scope"`
	AllowedHosts *[]hostBody `json:"allowed_hosts"`
}

func (c *call) changeSecret() {
	svc, ok := c.secretService()
	if !ok {
		return
	}
	id := c.r.PathValue("secret_id")
	var body secretChangeBody
	if !c.readBody(&body) {
		return
	}
	if body.Scope == nil && body.AllowedHosts == nil {
		c.fail("invalid_input.field_required", map[string]any{"field": "scope"}, field("/scope", "invalid_input.field_required", map[string]any{}))
		return
	}
	if _, ok := c.secretMatches(svc, id); !ok {
		return
	}
	change := SecretChange{Scope: body.Scope}
	if body.AllowedHosts != nil {
		hosts := hostsOf(*body.AllowedHosts)
		change.AllowedHosts = &hosts
	}
	m, err := svc.Change(c.r.Context(), id, change)
	if err != nil {
		c.secretError(err, id)
		return
	}
	c.audit("secret_binding_changed", "secret_id", m.ID, "scope_changed", body.Scope != nil, "allowed_hosts_changed", body.AllowedHosts != nil,
		"scope", m.Scope, "allowed_hosts", len(m.AllowedHosts))
	c.w.Header().Set("ETag", secretETag(m))
	c.ok(secretWithETag(m), c.secretActions())
}

// secretMatches holds a change of a secret to the tag the caller read it with (ifMatch: none is 428, another is 412 with the tag it has now) and gives the secret
// as it is now.
func (c *call) secretMatches(svc SecretAdmin, id string) (SecretInfo, bool) {
	have, err := svc.Get(c.r.Context(), id)
	if err != nil {
		c.secretError(err, id)
		return SecretInfo{}, false
	}
	return have, c.ifMatch(secretETag(have))
}

// secretWithETag is the answer about a secret that has changed or is new: the view and the tag to change it by.
func secretWithETag(m SecretInfo) map[string]any {
	view := secretView(m)
	view["etag"] = secretETag(m)
	return view
}

func (c *call) deleteSecret() {
	svc, ok := c.secretService()
	if !ok {
		return
	}
	id := c.r.PathValue("secret_id")
	if _, ok := c.secretMatches(svc, id); !ok {
		return
	}
	if err := svc.Delete(c.r.Context(), id); err != nil {
		c.secretError(err, id)
		return
	}
	c.audit("secret_deleted", "secret_id", id)
	c.ok(map[string]any{"id": id, "deleted": true}, nil)
}

// secretError answers a refusal of the secret service. The words of an error are never in an answer (they could name a path); the code,
// the id and the closed reasons are.
func (c *call) secretError(err error, id string) {
	var missing *SecretMissing
	var exists *SecretExists
	var referenced *SecretReferenced
	var stale *SecretStale
	var retired *SecretRetired
	var invalid *SecretInvalid
	var unavailable *SecretUnavailable
	switch {
	case errors.As(err, &missing):
		params := map[string]any{"resource": "secret", "id": missing.ID}
		if missing.Version > 0 {
			params = map[string]any{"resource": "secret-version", "id": missing.ID + "/" + strconv.Itoa(missing.Version)}
		}
		c.fail("not_found.resource", params)
	case errors.As(err, &exists):
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "secret", "id": exists.ID, "reason": "exists"})
	case errors.As(err, &referenced):
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "secret", "id": referenced.ID, "reason": "referenced_by_source", "sources": referenced.Sources})
	case errors.As(err, &stale):
		c.fail("conflict.version_mismatch", map[string]any{"resource": "secret", "id": stale.ID, "current_version": stale.Current})
	case errors.As(err, &retired):
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "secret", "id": retired.ID, "reason": "already_retired", "version": retired.Version})
	case errors.As(err, &invalid):
		c.fail("invalid_input.field", map[string]any{"reason": invalid.Reason}, field(invalid.Pointer, "invalid_input.field_format", map[string]any{"reason": invalid.Reason}))
	case errors.As(err, &unavailable):
		c.s.log.Warn("the secret store cannot be used", "reason", unavailable.Reason, "trace_id", c.trace)
		c.fail("server.unavailable", map[string]any{"reason": unavailable.Reason})
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		c.fail("server.unavailable", map[string]any{"reason": "timeout"})
	default:
		c.s.log.Error("a request about the secrets failed", "secret_id", id, "trace_id", c.trace) // the words of the error are left out: they are the store's
		c.fail("server.internal", nil)
	}
}

// secretActions lists what the caller may do with a secret: the roles of the routes that change it. No action reads the value.
func (c *call) secretActions() map[string]any {
	return actionsMeta(c.roleHint("edit", secretWriters, true), c.roleHint("add_version", secretWriters, true), c.roleHint("delete", secretWriters, true))
}
