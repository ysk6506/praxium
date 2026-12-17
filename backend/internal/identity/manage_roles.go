package identity

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The changes of a principal that are not its making or its stop: reading one, putting other roles on it, and turning a user on again (ADR-0256).

// maxReason is the longest reason of a change of roles, as the audit record keeps it.
const maxReason = 200

// loadPrincipal reads the principal of a kind, or a not_found error that names the kind.
func (s *Service) loadPrincipal(ctx context.Context, kind access.SubjectKind, id string) (subjectRec, int64, error) {
	rec, version, err := s.loadSubject(ctx, id)
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			return subjectRec{}, 0, kernel.Errorf(kernel.CodeNotFound, "no %s %q", kind, id)
		}
		return subjectRec{}, 0, err
	}
	if rec.Kind != string(kind) {
		return subjectRec{}, 0, kernel.Errorf(kernel.CodeNotFound, "no %s %q", kind, id)
	}
	return rec, version, nil
}

// GetPrincipal reads one user or service account.
func (s *Service) GetPrincipal(ctx context.Context, kind access.SubjectKind, id string) (access.Principal, error) {
	rec, version, err := s.loadPrincipal(ctx, kind, id)
	if err != nil {
		return access.Principal{}, err
	}
	return rec.principalAt(id, version), nil
}

// sameRoles says whether two lists hold the same roles, whatever their order.
func sameRoles(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// ChangeRoles puts the roles of the request on a principal. The roles of the tokens it owns follow at once: a token holds the roles it was made with
// that its owner still has, so a role taken away is taken from every token, and a role added is not on a token made before. The change is refused for
// the last administrator losing the role, for a person an identity provider manages (the next sign-in would write the roles over), and for the actor
// changing its own roles unless the request allows it (the deployments that set solo_approval, access-control.md 9-4).
func (s *Service) ChangeRoles(ctx context.Context, actor access.Subject, req access.RoleChange) (access.RoleChanged, error) {
	reason, err := changeReason(req.Reason)
	if err != nil {
		return access.RoleChanged{}, err
	}
	var out access.RoleChanged
	for try := 0; try < updateTries; try++ {
		rec, version, err := s.loadPrincipal(ctx, req.Kind, req.ID)
		if err != nil {
			return out, err
		}
		roles, same, err := s.checkRoleChange(ctx, actor, req, rec, version)
		if err != nil {
			return out, err
		}
		before := rec.principalAt(req.ID, version)
		if same {
			return access.RoleChanged{Before: before, After: before}, nil
		}
		rec.Roles = roleNames(roles)
		next, err := s.store.Put(ctx, kindSubject, req.ID, encode(rec), version)
		if err != nil {
			if kernel.CodeOf(err) != kernel.CodeConflict {
				return out, err
			}
			if req.ExpectVersion != 0 {
				return out, kernel.Errorf(kernel.CodeConflict, "%q was changed since it was read; read it again", req.ID)
			}
			continue
		}
		attrs := []any{"target", req.ID, "target_kind", string(req.Kind), "before", roleNames(before.Roles), "after", rec.Roles, "reason", reason}
		if actor.ID == req.ID {
			attrs = append(attrs, "solo_approval", true)
		}
		s.audit("principal_roles_changed", actor, attrs...)
		return access.RoleChanged{Before: before, After: rec.principalAt(req.ID, next)}, nil
	}
	return out, kernel.Errorf(kernel.CodeConflict, "%q was changed at the same time; try again", req.ID)
}

// changeReason is the reason of a change of roles, trimmed, or the refusal of one that is missing or too long.
func changeReason(text string) (string, error) {
	reason := strings.TrimSpace(text)
	if reason == "" {
		return "", kernel.Errorf(kernel.CodeInvalidValue, "the reason of a change of roles is needed")
	}
	return reason, checkText("the reason", reason, maxReason)
}

// checkRoleChange judges a change of roles against the principal as it was read: the roles asked for, whether they are the roles it has already, or the
// refusal.
func (s *Service) checkRoleChange(ctx context.Context, actor access.Subject, req access.RoleChange, rec subjectRec, version int64) ([]access.Role, bool, error) {
	roles, err := checkRoles(req.Kind, req.Roles)
	if err != nil {
		return nil, false, err
	}
	switch {
	case req.ExpectVersion != 0 && version != req.ExpectVersion:
		return nil, false, kernel.Errorf(kernel.CodeConflict, "%q was changed since it was read; read it again", req.ID)
	case rec.External != "":
		return nil, false, kernel.Errorf(kernel.CodeConflict, "%q signs in through an identity provider, which decides its roles", req.ID)
	case actor.ID == req.ID && !req.AllowSelf:
		return nil, false, kernel.Errorf(kernel.CodeConflict, "an actor does not change its own roles; ask another administrator")
	case sameRoles(rec.Roles, roleNames(roles)):
		return roles, true, nil
	case rec.isAdmin() && !slices.Contains(roles, access.RoleAdmin):
		others, err := s.otherAdmins(ctx, req.ID)
		if err != nil {
			return nil, false, err
		}
		if !others {
			return nil, false, kernel.Errorf(kernel.CodeConflict, "%q is the last administrator; make another one first", req.ID)
		}
	}
	return roles, false, nil
}

// EnablePrincipal turns a disabled user on again. It first ends every token the user holds (still disabled, so nothing changes for anyone yet), then
// turns the user on: a failure between the two leaves the user off with no live token, never on with a token that was refused. A service account is
// turned on the same way. A principal that is on is returned as it is, and the audit says nothing.
func (s *Service) EnablePrincipal(ctx context.Context, actor access.Subject, kind access.SubjectKind, id string) (access.Principal, int, error) {
	for try := 0; try < updateTries; try++ {
		rec, version, err := s.loadPrincipal(ctx, kind, id)
		if err != nil {
			return access.Principal{}, 0, err
		}
		if !rec.Disabled {
			return rec.principalAt(id, version), 0, nil
		}
		ended, err := s.endTokensOf(ctx, actor, id)
		if err != nil {
			return access.Principal{}, ended, err
		}
		rec.Disabled, rec.DisabledAt, rec.DisabledBy = false, time.Time{}, ""
		next, err := s.store.Put(ctx, kindSubject, id, encode(rec), version)
		if err != nil {
			if kernel.CodeOf(err) == kernel.CodeConflict {
				continue
			}
			return access.Principal{}, ended, err
		}
		s.audit("principal_enabled", actor, "target", id, "target_kind", string(kind), "tokens_ended", ended)
		return rec.principalAt(id, next), ended, nil
	}
	return access.Principal{}, 0, kernel.Errorf(kernel.CodeConflict, "%q was changed at the same time; try again", id)
}

// endTokensOf revokes the tokens of an owner that are not revoked yet and says how many it ended. Each is written under the version it was read at, and a token
// that another request wrote in between (its last use) is read again.
func (s *Service) endTokensOf(ctx context.Context, actor access.Subject, owner string) (int, error) {
	var ids []string
	if err := s.store.Scan(ctx, kindToken, func(id string, data []byte, _ int64) error {
		rec, err := decodeToken(data)
		if err != nil {
			return err
		}
		if rec.Owner == owner && rec.RevokedAt.IsZero() {
			ids = append(ids, id)
		}
		return nil
	}); err != nil {
		return 0, err
	}
	ended := 0
	for _, id := range ids {
		for try := 0; try < updateTries; try++ {
			rec, version, err := s.loadToken(ctx, id)
			if err != nil || !rec.RevokedAt.IsZero() {
				break
			}
			rec.RevokedAt, rec.RevokedBy = s.clock.Now(), actor.ID
			if _, err := s.store.Put(ctx, kindToken, id, encode(rec), version); err != nil {
				if kernel.CodeOf(err) == kernel.CodeConflict {
					continue
				}
				return ended, err
			}
			ended++
			s.audit("token_revoked", actor, "token_id", id, "owner", owner, "cause", "principal_enabled")
			break
		}
	}
	return ended, nil
}
