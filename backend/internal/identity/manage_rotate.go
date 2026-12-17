package identity

import (
	"context"
	"slices"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// RotateToken replaces one token of a service account with a new one (ADR-0256). The new token is issued first, with the roles the old one still
// holds and its description unless the request gives another; only when it exists is the old one given its end: its expiry is brought to the end of
// the grace period (never later than it was), so it stops by the same road as any token that runs out (access_token_expired) and a token of the
// grace period is checked as any other. A failure after the new token was issued leaves the old one as it was, and the new one unused.
func (s *Service) RotateToken(ctx context.Context, actor access.Subject, req access.RotateRequest) (access.RotatedToken, error) {
	old, roles, err := s.rotationPlan(ctx, req)
	if err != nil {
		return access.RotatedToken{}, err
	}
	description := req.Description
	if description == "" {
		description = old.Description
	}
	issued, err := s.IssueToken(ctx, actor, access.TokenRequest{Owner: req.Account, Roles: roles, Description: description, Lifetime: req.Lifetime})
	if err != nil {
		return access.RotatedToken{}, err
	}
	end, err := s.endOldToken(ctx, req.TokenID, issued.Info.ID, req.Grace)
	if err != nil {
		return access.RotatedToken{}, err
	}
	s.audit("token_rotated", actor, "token_id", req.TokenID, "new_token_id", issued.Info.ID, "owner", req.Account,
		"grace_seconds", int(req.Grace/time.Second), "valid_until", end)
	oldInfo, err := s.GetToken(ctx, req.TokenID)
	if err != nil {
		return access.RotatedToken{}, err
	}
	return access.RotatedToken{New: issued, Old: oldInfo}, nil
}

// rotatable says why a token cannot be rotated: it is over (revoked or expired) or was rotated already.
func (s *Service) rotatable(rec tokenRec, id string) error {
	switch {
	case rec.ReplacedBy != "":
		return kernel.Errorf(kernel.CodeConflict, "token %q was rotated already; its replacement is %s", id, rec.ReplacedBy)
	case rec.state(s.clock.Now()) != access.TokenActive:
		return kernel.Errorf(kernel.CodeConflict, "token %q is %s, and only a token that is in use is rotated", id, rec.state(s.clock.Now()))
	}
	return nil
}

// endOldToken writes the end of the old token of a rotation and says when it stops. A token whose last use was written in between is read again.
func (s *Service) endOldToken(ctx context.Context, id, replacement string, grace time.Duration) (time.Time, error) {
	for try := 0; try < updateTries; try++ {
		rec, version, err := s.loadToken(ctx, id)
		if err != nil {
			return time.Time{}, err
		}
		if err := s.rotatable(rec, id); err != nil {
			return time.Time{}, err
		}
		now := s.clock.Now()
		end := now.Add(grace)
		if rec.ExpiresAt.Before(end) {
			end = rec.ExpiresAt
		}
		rec.ReplacedBy, rec.RotatedAt, rec.ExpiresAt = replacement, now, end
		if _, err := s.store.Put(ctx, kindToken, id, encode(rec), version); err != nil {
			if kernel.CodeOf(err) == kernel.CodeConflict {
				continue
			}
			return time.Time{}, err
		}
		return end, nil
	}
	return time.Time{}, kernel.Errorf(kernel.CodeConflict, "token %q was changed at the same time; try again", id)
}

// rotationPlan checks that a token can be rotated and says which token it replaces and which roles the new one holds: the roles the old one holds that the
// account still has.
func (s *Service) rotationPlan(ctx context.Context, req access.RotateRequest) (tokenRec, []access.Role, error) {
	if req.Grace < 0 || req.Grace > access.MaxRotationGrace {
		return tokenRec{}, nil, kernel.Errorf(kernel.CodeInvalidValue, "the grace period of a rotation is from 0 to %d seconds", int(access.MaxRotationGrace/time.Second))
	}
	owner, _, err := s.loadPrincipal(ctx, access.SubjectSystemAccount, req.Account)
	if err != nil {
		return tokenRec{}, nil, err
	}
	if owner.Disabled {
		return tokenRec{}, nil, kernel.Errorf(kernel.CodeConflict, "%q is disabled and can hold no new token", req.Account)
	}
	old, _, err := s.loadToken(ctx, req.TokenID)
	if err == nil && old.Owner != req.Account || kernel.CodeOf(err) == kernel.CodeNotFound {
		return tokenRec{}, nil, kernel.Errorf(kernel.CodeNotFound, "the service account %q has no token %q", req.Account, req.TokenID)
	}
	if err != nil {
		return tokenRec{}, nil, err
	}
	if err := s.rotatable(old, req.TokenID); err != nil {
		return tokenRec{}, nil, err
	}
	roles := heldRoles(old, owner)
	if len(roles) == 0 {
		return tokenRec{}, nil, kernel.Errorf(kernel.CodeConflict, "token %q holds no role its account has now, so it has nothing to hand on", req.TokenID)
	}
	return old, roles, nil
}

// heldRoles are the roles a token holds that its owner has now.
func heldRoles(tok tokenRec, owner subjectRec) []access.Role {
	var roles []access.Role
	for _, r := range rolesOf(tok.Roles) {
		if slices.Contains(owner.Roles, string(r)) {
			roles = append(roles, r)
		}
	}
	return roles
}
