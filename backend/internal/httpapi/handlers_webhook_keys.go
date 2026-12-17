package httpapi

import (
	"errors"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// The keys of the receiving webhooks over REST (ADR-0256): under the source whose definition declares the webhook, because the secret store keeps a key by
// a hash of the two ids and the webhook alone cannot be found from it. Operators and administrators issue, rotate, retire and delete; an auditor reads what
// there is (never a value). Every change is one line of the audit log with the source, the webhook and the version, and never a value.

var (
	hookWriters = []string{string(access.RoleAdmin), string(access.RoleOperator)}
	hookReaders = []string{string(access.RoleAdmin), string(access.RoleOperator), string(access.RoleAuditor)}
)

const hookKeysPath = "/v1/sources/{source_id}/webhook-keys"

func webhookKeyRoutes() []routeSpec {
	one := hookKeysPath + "/{webhook_id}"
	return []routeSpec{
		get(hookKeysPath, hookReaders, (*call).listWebhookKeys),
		post(hookKeysPath, hookWriters, (*call).issueWebhookKey),
		get(one, hookReaders, (*call).getWebhookKey),
		{method: "POST", path: one + ":rotate", roles: hookWriters, handle: (*call).rotateWebhookKey, mux: hookKeysPath + "/{hook_action}"},
		{method: "POST", path: one + "/versions/{version}:retire", roles: hookWriters, handle: (*call).retireWebhookKey, mux: one + "/versions/{version_action}"},
		{method: "DELETE", path: one, roles: hookWriters, handle: (*call).deleteWebhookKey},
		webhookReceiveRoute(),
	}
}

// hookKeys is the service, or the answer of a server that was not started to read sources.
func (c *call) hookKeys() (WebhookKeys, bool) {
	if c.s.webhookKeys == nil {
		c.featureOff(featureIngest)
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.webhookKeys, true
}

// hookSource says whether the caller reads the source; a source out of its scope is not found, as if it did not exist.
func (c *call) hookSource(id string) bool {
	if !c.newSight().source(id) {
		c.notFound("source", id)
		return false
	}
	return true
}

func hookError(c *call, err error, source, webhook string) {
	var missing *WebhookSourceMissing
	if errors.As(err, &missing) {
		c.notFound("source", missing.ID)
		return
	}
	c.secretError(err, source+"/"+webhook)
}

// webhookKeyETag is the tag of a key as it is now: its newest version and which versions are retired.
func webhookKeyETag(d DeclaredWebhook, k *WebhookKeyInfo) string {
	fields := map[string]any{"webhook_id": d.ID, "proof": d.Proof, "state": "not_issued"}
	if k != nil {
		retired := []int{}
		for _, v := range k.Versions {
			if !v.RetiredAt.IsZero() {
				retired = append(retired, v.Version)
			}
		}
		fields["state"], fields["version"], fields["retired"], fields["created_at"] = webhookKeyState(k), k.Version, retired, timeText(k.CreatedAt)
	}
	return tagOfFields(fields)
}

func webhookKeyState(k *WebhookKeyInfo) string {
	switch {
	case k == nil:
		return "not_issued"
	case k.Version == 0:
		return "retired"
	}
	return "active"
}

// webhookKeyView is one webhook of a source with what its key is. It never holds a value.
func webhookKeyView(d DeclaredWebhook, k *WebhookKeyInfo) map[string]any {
	v := map[string]any{"webhook_id": d.ID, "kind": d.Kind, "proof": d.Proof, "profile": nil, "state": webhookKeyState(k),
		"version": nil, "versions": []map[string]any{}, "created_at": nil, "etag": webhookKeyETag(d, k)}
	if d.Profile != "" {
		v["profile"] = d.Profile
	}
	if k != nil {
		versions := make([]map[string]any, 0, len(k.Versions))
		for _, ver := range k.Versions {
			versions = append(versions, map[string]any{"version": ver.Version, "created_at": timeText(ver.CreatedAt), "retired_at": timeText(ver.RetiredAt)})
		}
		v["versions"], v["created_at"] = versions, timeText(k.CreatedAt)
		if k.Version > 0 {
			v["version"] = k.Version
		}
	}
	return v
}

// hookActions is what the caller may do with the key of a webhook next.
func (c *call) hookActions(k *WebhookKeyInfo) map[string]any {
	has := k != nil
	return actionsMeta(c.roleHint("issue", hookWriters, !has), c.roleHint("rotate", hookWriters, has), c.roleHint("retire", hookWriters, has && k.Version > 0), c.roleHint("delete", hookWriters, has))
}

// declaredAndKeys reads the webhooks the source declares and the keys they have.
func (c *call) declaredAndKeys(svc WebhookKeys, source string) ([]DeclaredWebhook, map[string]WebhookKeyInfo, bool) {
	declared, err := svc.Declared(c.r.Context(), source)
	if err != nil {
		hookError(c, err, source, "")
		return nil, nil, false
	}
	keys, err := svc.Keys(c.r.Context(), source)
	if err != nil {
		hookError(c, err, source, "")
		return nil, nil, false
	}
	return declared, keys, true
}

func keyOf(keys map[string]WebhookKeyInfo, id string) *WebhookKeyInfo {
	if k, ok := keys[id]; ok {
		return &k
	}
	return nil
}

func (c *call) listWebhookKeys() {
	svc, ok := c.hookKeys()
	source := c.r.PathValue("source_id")
	if !ok || !c.hookSource(source) {
		return
	}
	declared, keys, ok := c.declaredAndKeys(svc, source)
	if !ok {
		return
	}
	d := &listDef{filters: map[string][]string{"state": opsEqIn, "proof": opsEqIn, "webhook_id": opsText}, sorts: []string{"webhook_id"}, defSort: []string{"webhook_id"}}
	for _, w := range declared {
		v := webhookKeyView(w, keyOf(keys, w.ID))
		d.rows = append(d.rows, row{id: w.ID, out: v, vals: map[string]any{"state": v["state"], "proof": w.Proof, "webhook_id": w.ID}})
	}
	c.serveList(finishFields(d, "created_at", "etag", "kind", "profile", "proof", "state", "version", "versions", "webhook_id"), "webhook-keys."+source, "", nil)
}

// declaredWebhook finds one webhook of the source and answers when the source declares none by that id.
func (c *call) declaredWebhook(svc WebhookKeys, source, webhook string) (DeclaredWebhook, *WebhookKeyInfo, bool) {
	declared, keys, ok := c.declaredAndKeys(svc, source)
	if !ok {
		return DeclaredWebhook{}, nil, false
	}
	for _, w := range declared {
		if w.ID == webhook {
			return w, keyOf(keys, webhook), true
		}
	}
	c.notFound("webhook", source+"/"+webhook)
	return DeclaredWebhook{}, nil, false
}

func (c *call) getWebhookKey() {
	svc, ok := c.hookKeys()
	source, webhook := c.r.PathValue("source_id"), c.r.PathValue("webhook_id")
	if !ok || !c.hookSource(source) {
		return
	}
	w, k, ok := c.declaredWebhook(svc, source, webhook)
	if !ok {
		return
	}
	c.w.Header().Set("ETag", webhookKeyETag(w, k))
	c.ok(webhookKeyView(w, k), c.hookActions(k))
}

type webhookKeyBody struct {
	WebhookID string `json:"webhook_id"`
}

// issuedView is the key as an answer to its making: the view and, this once, the value.
func (c *call) issuedView(w DeclaredWebhook, out WebhookKeyIssued) map[string]any {
	v := webhookKeyView(w, &out.Info)
	v["secret"], v["key_file_created"] = out.Value, out.KeyFileCreated
	c.idem.secret = true
	return v
}

func (c *call) issueWebhookKey() {
	svc, ok := c.hookKeys()
	source := c.r.PathValue("source_id")
	if !ok || !c.hookSource(source) {
		return
	}
	var body webhookKeyBody
	if !c.readIdempotent(&body) {
		return
	}
	if body.WebhookID == "" {
		c.fail("invalid_input.field_required", map[string]any{"field": "webhook_id"}, field("/webhook_id", "invalid_input.field_required", map[string]any{}))
		return
	}
	w, _, ok := c.declaredWebhook(svc, source, body.WebhookID)
	if !ok {
		return
	}
	out, err := svc.Issue(c.r.Context(), source, w.ID, w.Proof)
	if err != nil {
		hookError(c, err, source, w.ID)
		return
	}
	c.audit("webhook_key_issued", "source", source, "webhook", w.ID, "proof", w.Proof, "version", out.Info.Version)
	c.w.Header().Set("ETag", webhookKeyETag(w, &out.Info))
	c.createdWith(c.issuedView(w, out), c.hookActions(&out.Info))
}

func (c *call) rotateWebhookKey() {
	svc, ok := c.hookKeys()
	source := c.r.PathValue("source_id")
	if !ok || !c.hookSource(source) {
		return
	}
	webhook, ok := c.actionID("hook_action", "rotate")
	if !ok || !c.readIdempotent(&struct{}{}) {
		return
	}
	w, _, ok := c.declaredWebhook(svc, source, webhook)
	if !ok {
		return
	}
	out, err := svc.Rotate(c.r.Context(), source, w.ID)
	if err != nil {
		hookError(c, err, source, w.ID)
		return
	}
	c.audit("webhook_key_rotated", "source", source, "webhook", w.ID, "version", out.Info.Version)
	c.w.Header().Set("ETag", webhookKeyETag(w, &out.Info))
	c.createdWith(c.issuedView(w, out), c.hookActions(&out.Info))
}

func (c *call) retireWebhookKey() {
	svc, ok := c.hookKeys()
	source, webhook := c.r.PathValue("source_id"), c.r.PathValue("webhook_id")
	if !ok || !c.hookSource(source) {
		return
	}
	text, ok := c.actionID("version_action", "retire")
	if !ok {
		return
	}
	version, err := strconv.Atoi(text)
	if err != nil || version < 1 {
		c.notFound("webhook-key-version", webhook+"/"+text)
		return
	}
	if !c.readIdempotent(&struct{}{}) {
		return
	}
	w, _, ok := c.declaredWebhook(svc, source, webhook)
	if !ok {
		return
	}
	info, err := svc.Retire(c.r.Context(), source, w.ID, version)
	if err != nil {
		hookError(c, err, source, w.ID)
		return
	}
	c.audit("webhook_key_version_retired", "source", source, "webhook", w.ID, "retired_version", version, "version", info.Version)
	c.w.Header().Set("ETag", webhookKeyETag(w, &info))
	c.ok(webhookKeyView(w, &info), c.hookActions(&info))
}

func (c *call) deleteWebhookKey() {
	svc, ok := c.hookKeys()
	source, webhook := c.r.PathValue("source_id"), c.r.PathValue("webhook_id")
	if !ok || !c.hookSource(source) {
		return
	}
	w, k, ok := c.declaredWebhook(svc, source, webhook)
	if !ok {
		return
	}
	if k == nil {
		c.notFound("webhook-key", source+"/"+webhook)
		return
	}
	if !c.ifMatch(webhookKeyETag(w, k)) {
		return
	}
	if err := svc.Delete(c.r.Context(), source, w.ID); err != nil {
		hookError(c, err, source, w.ID)
		return
	}
	c.audit("webhook_key_deleted", "source", source, "webhook", w.ID)
	c.ok(map[string]any{"webhook_id": w.ID, "deleted": true}, nil)
}
