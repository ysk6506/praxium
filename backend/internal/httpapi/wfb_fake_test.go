package httpapi_test

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The methods of the small directory for the reads and changes of ADR-0256. As for the rest of it, what is tested here is the routes (the status, the
// tag, the body); the rules of the directory are tested in the identity unit.

func (d *idhDirectory) GetPrincipal(_ context.Context, kind access.SubjectKind, id string) (access.Principal, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.people[id]
	if !ok || p.Kind != kind {
		return access.Principal{}, kernel.Errorf(kernel.CodeNotFound, "no such principal")
	}
	return p, nil
}

func (d *idhDirectory) ChangeRoles(_ context.Context, actor access.Subject, req access.RoleChange) (access.RoleChanged, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.people[req.ID]
	if !ok || p.Kind != req.Kind {
		return access.RoleChanged{}, kernel.Errorf(kernel.CodeNotFound, "no such principal")
	}
	if p.Version != req.ExpectVersion {
		return access.RoleChanged{}, kernel.Errorf(kernel.CodeConflict, "the user changed since it was read")
	}
	if actor.ID == req.ID && !req.AllowSelf {
		return access.RoleChanged{}, kernel.Errorf(kernel.CodeConflict, "no one changes its own roles")
	}
	before := p
	p.Roles = req.Roles
	p.Version++
	d.people[req.ID] = p
	return access.RoleChanged{Before: before, After: p}, nil
}

func (d *idhDirectory) EnablePrincipal(_ context.Context, _ access.Subject, kind access.SubjectKind, id string) (access.Principal, int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, ok := d.people[id]
	if !ok || p.Kind != kind {
		return access.Principal{}, 0, kernel.Errorf(kernel.CodeNotFound, "no such principal")
	}
	ended := 0
	if p.Disabled {
		p.Disabled = false
		p.Version++
		d.people[id] = p
		for tid, t := range d.tokens {
			if t.Owner == id && t.State == access.TokenActive {
				t.State = access.TokenRevoked
				d.tokens[tid] = t
				ended++
			}
		}
	}
	return p, ended, nil
}

func (d *idhDirectory) RotateToken(ctx context.Context, actor access.Subject, req access.RotateRequest) (access.RotatedToken, error) {
	d.mu.Lock()
	old, ok := d.tokens[req.TokenID]
	if !ok || old.Owner != req.Account {
		d.mu.Unlock()
		return access.RotatedToken{}, kernel.Errorf(kernel.CodeNotFound, "no such token")
	}
	d.mu.Unlock()
	issued, err := d.IssueToken(ctx, actor, access.TokenRequest{Owner: req.Account, Roles: old.Roles})
	if err != nil {
		return access.RotatedToken{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	old.ReplacedBy, old.RotatedAt = issued.Info.ID, time.Date(2030, 1, 3, 0, 0, 0, 0, time.UTC)
	old.ExpiresAt = old.RotatedAt.Add(req.Grace)
	d.tokens[req.TokenID] = old
	return access.RotatedToken{New: issued, Old: old}, nil
}
