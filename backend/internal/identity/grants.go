package identity

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The grants (ADR-0194) are kept in the identity store, one record of kind "grants" for each subject, named by the subject: reading what a
// subject may do is one read, and a change is one write that expects the version it read, as the other records are.
const kindGrants = "grants"

// grantsRec is the stored form of the grants of one subject.
type grantsRec struct {
	V      int        `json:"v"`
	Grants []grantRec `json:"grants"`
}

type grantRec struct {
	ID      string          `json:"id"`
	Kind    string          `json:"subject_kind"`
	Role    string          `json:"role"`
	KGs     []string        `json:"kgs,omitempty"`
	Members []access.Member `json:"members,omitempty"`
	// Conditions are the object conditions of the scope (ADR-0204); a record without them is a grant as it was before.
	Conditions map[string][]string `json:"object_conditions,omitempty"`
	MaxGrade   string              `json:"max_grade"`
	Reason     string              `json:"reason,omitempty"`
	GrantedBy  string              `json:"granted_by"`
	GrantedAt  time.Time           `json:"granted_at"`
	ExpiresAt  time.Time           `json:"expires_at,omitzero"`
	RevokedAt  time.Time           `json:"revoked_at,omitzero"`
	RevokedBy  string              `json:"revoked_by,omitempty"`
	Delegate   []string            `json:"delegate_grantable_roles,omitempty"`
}

func (r grantRec) grant(subject string) access.Grant {
	g := access.Grant{
		ID: r.ID, SubjectID: subject, SubjectKind: access.SubjectKind(r.Kind), Role: access.Role(r.Role), Scope: access.Scope{KGs: r.KGs, Members: r.Members, Conditions: r.Conditions},
		MaxGrade: access.Grade(r.MaxGrade), Reason: r.Reason, GrantedBy: r.GrantedBy, GrantedAt: r.GrantedAt, ExpiresAt: r.ExpiresAt,
		RevokedAt: r.RevokedAt, RevokedBy: r.RevokedBy,
	}
	if len(r.Delegate) > 0 {
		g.Delegate = &access.Delegate{GrantableRoles: rolesOf(r.Delegate)}
	}
	return g
}

func decodeGrants(data []byte) (grantsRec, error) {
	var rec grantsRec
	if err := json.Unmarshal(data, &rec); err != nil {
		return rec, kernel.Wrap(kernel.CodeInternal, err, "a grants record cannot be read")
	}
	if rec.V != recordVersion {
		return rec, kernel.Errorf(kernel.CodeUnsupported, "a grants record has version %d; this praxium reads version %d", rec.V, recordVersion)
	}
	return rec, nil
}

var (
	_ access.GrantBook  = (*Service)(nil)
	_ access.GrantStore = (*Service)(nil)
)

// GrantsOf gives every grant record of a subject, in the order they were made. A subject with none has none.
func (s *Service) GrantsOf(ctx context.Context, subjectID string) ([]access.Grant, error) {
	grants, _, err := s.loadGrants(ctx, subjectID)
	return grants, err
}

func (s *Service) loadGrants(ctx context.Context, subject string) ([]access.Grant, int64, error) {
	data, version, err := s.store.Get(ctx, kindGrants, subject)
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	rec, err := decodeGrants(data)
	if err != nil {
		return nil, 0, err
	}
	out := make([]access.Grant, len(rec.Grants))
	for i, g := range rec.Grants {
		out[i] = g.grant(subject)
	}
	return out, version, nil
}

// CreateGrant records a grant. The subject has to exist, be enabled and hold the role: a grant sets the scope and the grade of a role, it does not give the role.
func (s *Service) CreateGrant(ctx context.Context, actor access.Subject, req access.GrantRequest) (access.Grant, error) {
	owner, _, err := s.loadSubject(ctx, req.SubjectID)
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			return access.Grant{}, kernel.Errorf(kernel.CodeNotFound, "no user or service account %q", req.SubjectID)
		}
		return access.Grant{}, err
	}
	if owner.Disabled {
		return access.Grant{}, kernel.Errorf(kernel.CodeConflict, "%q is disabled and takes no new grant", req.SubjectID)
	}
	now := s.clock.Now()
	req, err = access.CheckGrantRequest(access.SubjectKind(owner.Kind), req, now)
	if err != nil {
		return access.Grant{}, err
	}
	if !slices.Contains(owner.Roles, string(req.Role)) {
		return access.Grant{}, kernel.Errorf(kernel.CodeInvalidValue, "%q does not hold the role %s: a grant sets the scope of a role the subject has, it does not give the role", req.SubjectID, string(req.Role))
	}
	rec := grantRec{
		ID: "g-" + s.random(8), Kind: owner.Kind, Role: string(req.Role), KGs: req.Scope.KGs, Members: req.Scope.Members, Conditions: req.Scope.Conditions, MaxGrade: string(req.MaxGrade),
		Reason: req.Reason, GrantedBy: actor.ID, GrantedAt: now, ExpiresAt: req.ExpiresAt,
	}
	if req.Delegate != nil {
		rec.Delegate = roleNames(req.Delegate.GrantableRoles)
	}
	for try := 0; try < updateTries; try++ {
		cur, version, err := s.loadGrantsRec(ctx, req.SubjectID)
		if err != nil {
			return access.Grant{}, err
		}
		cur.Grants = append(cur.Grants, rec)
		if _, err := s.store.Put(ctx, kindGrants, req.SubjectID, encode(cur), version); err != nil {
			if kernel.CodeOf(err) == kernel.CodeConflict {
				continue
			}
			return access.Grant{}, err
		}
		s.audit(access.ActionGrantCreated, actor, "target", rec.ID, "target_kind", "grant", "subject", req.SubjectID, "role", rec.Role,
			"kgs", rec.KGs, "members", memberTexts(rec.Members), "condition_keys", conditionKeys(rec.Conditions), "max_grade", rec.MaxGrade, "expires_at", rec.ExpiresAt)
		return rec.grant(req.SubjectID), nil
	}
	return access.Grant{}, kernel.Errorf(kernel.CodeConflict, "the grants of %q were changed at the same time; try again", req.SubjectID)
}

func (s *Service) loadGrantsRec(ctx context.Context, subject string) (grantsRec, int64, error) {
	data, version, err := s.store.Get(ctx, kindGrants, subject)
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			return grantsRec{V: recordVersion}, 0, nil
		}
		return grantsRec{}, 0, err
	}
	rec, err := decodeGrants(data)
	return rec, version, err
}

func memberTexts(ms []access.Member) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Kind + ":" + m.ID
	}
	return out
}

// find looks for a grant by its id among all subjects.
func (s *Service) find(ctx context.Context, id string) (subject string, g grantRec, err error) {
	found := false
	err = s.store.Scan(ctx, kindGrants, func(sub string, data []byte, _ int64) error {
		rec, err := decodeGrants(data)
		if err != nil {
			return err
		}
		for _, r := range rec.Grants {
			if r.ID == id {
				subject, g, found = sub, r, true
			}
		}
		return nil
	})
	if err == nil && !found {
		err = kernel.Errorf(kernel.CodeNotFound, "no grant %q", id)
	}
	return subject, g, err
}

// GetGrant reads one grant.
func (s *Service) GetGrant(ctx context.Context, id string) (access.Grant, error) {
	subject, g, err := s.find(ctx, id)
	if err != nil {
		return access.Grant{}, err
	}
	return g.grant(subject), nil
}

// RevokeGrant ends a grant. It stays in the records, revoked, and the role stays under grants. Revoking a grant twice says it is revoked.
func (s *Service) RevokeGrant(ctx context.Context, actor access.Subject, id string) (access.Grant, error) {
	subject, _, err := s.find(ctx, id)
	if err != nil {
		return access.Grant{}, err
	}
	for try := 0; try < updateTries; try++ {
		cur, version, err := s.loadGrantsRec(ctx, subject)
		if err != nil {
			return access.Grant{}, err
		}
		i := slices.IndexFunc(cur.Grants, func(r grantRec) bool { return r.ID == id })
		if i < 0 {
			return access.Grant{}, kernel.Errorf(kernel.CodeNotFound, "no grant %q", id)
		}
		if !cur.Grants[i].RevokedAt.IsZero() {
			return access.Grant{}, kernel.Errorf(kernel.CodeConflict, "the grant %q is revoked already", id)
		}
		cur.Grants[i].RevokedAt, cur.Grants[i].RevokedBy = s.clock.Now(), actor.ID
		if _, err := s.store.Put(ctx, kindGrants, subject, encode(cur), version); err != nil {
			if kernel.CodeOf(err) == kernel.CodeConflict {
				continue
			}
			return access.Grant{}, err
		}
		s.audit(access.ActionGrantRevoked, actor, "target", id, "target_kind", "grant", "subject", subject, "role", cur.Grants[i].Role)
		return cur.Grants[i].grant(subject), nil
	}
	return access.Grant{}, kernel.Errorf(kernel.CodeConflict, "the grants of %q were changed at the same time; try again", subject)
}

// ListGrants lists the grants of one subject, or of everyone, in the order of the ids.
func (s *Service) ListGrants(ctx context.Context, subjectID string) ([]access.Grant, error) {
	out := []access.Grant{}
	if subjectID != "" {
		gs, _, err := s.loadGrants(ctx, subjectID)
		out = append(out, gs...)
		sortGrants(out)
		return out, err
	}
	err := s.store.Scan(ctx, kindGrants, func(sub string, data []byte, _ int64) error {
		rec, err := decodeGrants(data)
		if err != nil {
			return err
		}
		for _, r := range rec.Grants {
			out = append(out, r.grant(sub))
		}
		return nil
	})
	sortGrants(out)
	return out, err
}

func sortGrants(gs []access.Grant) {
	sort.Slice(gs, func(i, j int) bool { return gs[i].ID < gs[j].ID })
}

// conditionKeys are the names of the properties an object condition names, sorted: the record of the audit says which scope keys a grant cuts by and never the
// values, which may name people or places.
func conditionKeys(conds map[string][]string) []string {
	keys := make([]string, 0, len(conds))
	for k := range conds {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
