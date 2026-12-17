package httpapi

import (
	"fmt"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The reads and changes of one user, and the rotation of a token of a service account (ADR-0256).

// principalETag is the tag of a user or an account as it is now: the id and the version the store holds, which every change of it moves on.
func principalETag(p access.Principal) string {
	return tagOfFields(map[string]any{"id": p.ID, "version": p.Version})
}

// userActions is what the caller may do with one user next. The routes are for administrators, so the hint is the role of the caller and the state of the
// user: an external user's roles come from the identity provider, a disabled user is turned on again, an active one turned off.
func (c *call) userActions(p access.Principal) map[string]any {
	return actionsMeta(
		c.roleHint("change_roles", admins, !p.External),
		c.roleHint("disable", admins, !p.Disabled),
		c.roleHint("enable", admins, p.Disabled),
	)
}

// getUser serves GET /v1/users/{user_id}.
func (c *call) getUser() {
	dir, ok := c.directory()
	if !ok {
		return
	}
	p, err := dir.GetPrincipal(c.r.Context(), access.SubjectPerson, c.r.PathValue("user_id"))
	if err != nil {
		c.idError(err)
		return
	}
	c.w.Header().Set("ETag", principalETag(p))
	c.ok(principalView(p), c.userActions(p))
}

type rolesBody struct {
	Roles  []string `json:"roles"`
	Reason string   `json:"reason"`
}

// changeUserRoles serves PATCH /v1/users/{user_id}: the roles of the user become the roles of the body, if the caller read the user as it still is.
func (c *call) changeUserRoles() {
	dir, ok := c.directory()
	if !ok {
		return
	}
	id := c.r.PathValue("user_id")
	cur, err := dir.GetPrincipal(c.r.Context(), access.SubjectPerson, id)
	if err != nil {
		c.idError(err)
		return
	}
	if !c.ifMatch(principalETag(cur)) {
		return
	}
	var body rolesBody
	if !c.readBody(&body) {
		return
	}
	req := access.RoleChange{Kind: access.SubjectPerson, ID: id, Reason: body.Reason, ExpectVersion: cur.Version, AllowSelf: c.s.soloApproval}
	if body.Roles == nil {
		c.fail("invalid_input.field_required", map[string]any{"field": "roles"}, field("/roles", "invalid_input.field_required", map[string]any{}))
		return
	}
	for _, r := range body.Roles {
		role, known := access.ParseRole(r)
		if !known {
			c.fail("invalid_input.field", nil, field("/roles", "invalid_input.field_format", map[string]any{"reason": "unknown role " + r}))
			return
		}
		req.Roles = append(req.Roles, role)
	}
	changed, err := dir.ChangeRoles(c.r.Context(), c.subject, req)
	if err != nil {
		c.idError(err)
		return
	}
	c.w.Header().Set("ETag", principalETag(changed.After))
	meta := c.userActions(changed.After)
	meta["roles_before"] = roleNames(changed.Before.Roles)
	c.ok(principalView(changed.After), meta)
}

// enablePrincipal serves POST /v1/users/{user_id}:enable.
func enablePrincipal(kind access.SubjectKind, wild string) func(*call) {
	return func(c *call) {
		dir, ok := c.directory()
		if !ok {
			return
		}
		id, ok := c.actionID(wild, "enable")
		if !ok || !c.readIdempotent(&struct{}{}) {
			return
		}
		p, ended, err := dir.EnablePrincipal(c.r.Context(), c.subject, kind, id)
		if err != nil {
			c.idError(err)
			return
		}
		c.w.Header().Set("ETag", principalETag(p))
		meta := c.userActions(p)
		meta["tokens_ended"] = ended
		c.ok(principalView(p), meta)
	}
}

type rotateBody struct {
	TokenID       string `json:"token_id"`
	GraceSeconds  *int   `json:"grace_seconds"`
	ExpiresInDays int    `json:"expires_in_days"`
	Description   string `json:"description"`
}

// rotateToken serves POST /v1/system-accounts/{account_id}:rotate-token: a new token in the place of one, and the old one good for the grace period.
func (c *call) rotateToken() {
	dir, ok := c.directory()
	if !ok {
		return
	}
	account, ok := c.actionID("account_action", "rotate-token")
	if !ok {
		return
	}
	var body rotateBody
	if !c.readIdempotent(&body) {
		return
	}
	grace := access.DefaultRotationGrace
	if body.GraceSeconds != nil {
		grace = time.Duration(*body.GraceSeconds) * time.Second
		if *body.GraceSeconds < 0 || grace > access.MaxRotationGrace {
			c.fail("invalid_input.field", nil, field("/grace_seconds", "invalid_input.field_format", map[string]any{"expected": fmt.Sprintf("seconds from 0 to %d", int(access.MaxRotationGrace/time.Second))}))
			return
		}
	}
	if body.ExpiresInDays < 0 || body.ExpiresInDays > 36500 {
		c.fail("invalid_input.field", nil, field("/expires_in_days", "invalid_input.field_format", map[string]any{"expected": "a number of days"}))
		return
	}
	if body.TokenID == "" {
		c.fail("invalid_input.field_required", map[string]any{"field": "token_id"}, field("/token_id", "invalid_input.field_required", map[string]any{}))
		return
	}
	out, ok := c.rotated(dir, access.RotateRequest{
		Account: account, TokenID: body.TokenID, Grace: grace, Lifetime: time.Duration(body.ExpiresInDays) * 24 * time.Hour, Description: body.Description,
	})
	if !ok {
		return
	}
	view := tokenView(out.New.Info)
	view["token"] = out.New.Secret
	c.idem.secret = true
	c.createdWith(view, map[string]any{"replaced": tokenView(out.Old), "grace_seconds": int(grace / time.Second)})
}

// rotated rotates the token and answers what stops it, naming what is not found: the account or the token (a token of another account is not found for this one).
func (c *call) rotated(dir access.Directory, req access.RotateRequest) (access.RotatedToken, bool) {
	if _, err := dir.GetPrincipal(c.r.Context(), access.SubjectSystemAccount, req.Account); err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			c.notFound("system_account", req.Account)
		} else {
			c.idError(err)
		}
		return access.RotatedToken{}, false
	}
	out, err := dir.RotateToken(c.r.Context(), c.subject, req)
	switch {
	case kernel.CodeOf(err) == kernel.CodeNotFound:
		c.notFound("token", req.TokenID)
	case err != nil:
		c.idError(err)
	default:
		return out, true
	}
	return access.RotatedToken{}, false
}
