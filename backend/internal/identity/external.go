package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The people of an identity provider (ADR-0221). A person of the provider is the pair of its issuer and its subject; the product keeps a record
// of it of the kind "subject", like any user, so that the grants, the limits of an account and the audit record are per person, and a link
// of the kind "external" from the pair to the name of that record. The roles of the record and the grants it holds on behalf of the rules are
// brought in line with the groups of the person at every sign-in, so what a person may do follows the provider and never outlives it.

const (
	kindExternal = "external"
	// externalReasonPrefix starts the reason of a grant that a sign-in made: the rest is the key of the rule. Such a grant is made by
	// ExternalActor, and only a grant with both is taken back when the person leaves the group; a grant that an administrator made stays.
	externalReasonPrefix = "oidc:"
	// externalDescription is the description of a record that a sign-in made.
	externalDescription = "signed in through an identity provider"
	// externalNameBase is how much of the user name of the provider is kept in the name of a record.
	externalNameBase = 40
)

// ExternalActor is the actor of what a sign-in through an identity provider does by itself: the first record of a person, the change of
// its roles, the grants of the rules. Its ID is not a valid name, so no principal can be called that.
var ExternalActor = access.Subject{Kind: access.SubjectPerson, ID: "(identity provider sign-in)"}

var _ access.ExternalDirectory = (*Service)(nil)

// externalRec is the link of an identity of a provider to the name of its record.
type externalRec struct {
	V         int       `json:"v"`
	Name      string    `json:"name"`
	Issuer    string    `json:"issuer"`
	Subject   string    `json:"subject"`
	CreatedAt time.Time `json:"created_at"`
}

// externalKey is the key of an identity: the hash of the issuer and the subject, which no other use of SHA-256 here makes. It is the ID
// of the link and the mark in the record, so a name never serves two identities.
func externalKey(issuer, subject string) string {
	sum := sha256.Sum256([]byte("praxium.external.v1\x00" + issuer + "\x00" + subject))
	return hex.EncodeToString(sum[:])
}

// externalName is the name of the record of an identity: the user name of the provider in the form of a name, and the start of the key, so
// that two people of the same user name have two records, and a person whose user name changes keeps the one they have (the link has it).
func externalName(username, key string) string {
	base := strings.TrimRight(nameChars(username), ".-_@")
	if base == "" {
		return "oidc-" + key[:16]
	}
	return base + "-" + key[:8]
}

// nameChars keeps the letters and digits of a user name in lower case, a few marks inside it, and a dash for anything else, up to externalNameBase.
func nameChars(username string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(username) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case (r == '.' || r == '_' || r == '@' || r == '-') && b.Len() > 0:
			b.WriteRune(r)
		case b.Len() > 0:
			b.WriteByte('-')
		}
		if b.Len() >= externalNameBase {
			break
		}
	}
	return b.String()
}

// wantedRoles are the roles of the entitlements, once each and in the order of the design. A person cannot hold the role of a service account.
func wantedRoles(entitlements []access.Entitlement) ([]access.Role, error) {
	var roles []access.Role
	for _, e := range entitlements {
		roles = append(roles, e.Role)
	}
	if len(roles) == 0 {
		return nil, nil
	}
	return checkRoles(access.SubjectPerson, roles)
}

// SignInExternal turns a person of an identity provider into a subject (access.ExternalDirectory has the rules). The reads are the link,
// the record and the grants of the person, three in all, and a write happens only when something has changed.
func (s *Service) SignInExternal(ctx context.Context, in access.ExternalLogin) (access.Subject, error) {
	if in.Issuer == "" || in.Subject == "" {
		return access.Subject{}, kernel.Errorf(kernel.CodeInvalidValue, "a person of an identity provider needs an issuer and a subject")
	}
	roles, err := wantedRoles(in.Entitlements)
	if err != nil {
		return access.Subject{}, err
	}
	p := externalPerson{key: externalKey(in.Issuer, in.Subject), login: in, display: cleanDisplay(in.DisplayName, in.Username), roles: roles}
	for try := 0; try < updateTries; try++ {
		subject, again, err := s.signInOnce(ctx, p)
		if err != nil || !again {
			return subject, err
		}
	}
	return access.Subject{}, kernel.Errorf(kernel.CodeConflict, "the sign-in of the same person ran at the same time as another; try again")
}

// externalPerson is what one sign-in of a person knows: the key of the identity, what the provider said, and the roles the rules give.
// name and linked are filled in when the link has been read.
type externalPerson struct {
	key     string
	name    string
	linked  bool
	login   access.ExternalLogin
	display string
	roles   []access.Role
}

// signInOnce is one try of a sign-in. again is true when another sign-in of the same person got in first and this one reads again.
func (s *Service) signInOnce(ctx context.Context, p externalPerson) (subject access.Subject, again bool, err error) {
	p.name, p.linked, err = s.externalLink(ctx, p.key)
	if err != nil {
		return access.Subject{}, false, err
	}
	if !p.linked {
		p.name = externalName(p.login.Username, p.key)
	}
	rec, version, missing, err := s.externalRecord(ctx, p.name)
	if err != nil {
		return access.Subject{}, false, err
	}
	if missing && len(p.roles) == 0 {
		// the rules give this person nothing and nothing is kept for them: they are signed in and can do nothing
		return access.Subject{Kind: access.SubjectPerson, ID: p.name, DisplayName: p.display}, false, nil
	}
	if !missing {
		if err := checkExternalRecord(rec, p); err != nil {
			return access.Subject{}, false, err
		}
	}
	if again, err := s.writeExternal(ctx, p, rec, version, missing); err != nil || again {
		return access.Subject{}, again, err
	}
	if err := s.alignExternalGrants(ctx, p.name, p.login.Entitlements); err != nil {
		return access.Subject{}, false, err
	}
	return access.Subject{Kind: access.SubjectPerson, ID: p.name, DisplayName: p.display, Roles: p.roles}, false, nil
}

// externalRecord reads the record of a person; missing is true when there is none.
func (s *Service) externalRecord(ctx context.Context, name string) (rec subjectRec, version int64, missing bool, err error) {
	rec, version, err = s.loadSubject(ctx, name)
	if err != nil && kernel.CodeOf(err) == kernel.CodeNotFound {
		return subjectRec{}, 0, true, nil
	}
	return rec, version, false, err
}

// checkExternalRecord refuses a record that was not made for this identity, and one of a person who is disabled.
func checkExternalRecord(rec subjectRec, p externalPerson) error {
	if rec.External != p.key {
		return kernel.Errorf(kernel.CodeInternal, "the record %q was not made for this identity of the identity provider", p.name)
	}
	if rec.Disabled {
		return kernel.Errorf(access.CodeSubjectDisabled, "the person %s is disabled", p.name)
	}
	return nil
}

// writeExternal makes the record of a person or brings it in line. again is true when another sign-in wrote first.
func (s *Service) writeExternal(ctx context.Context, p externalPerson, rec subjectRec, version int64, missing bool) (again bool, err error) {
	if missing {
		done, err := s.createExternal(ctx, p)
		return !done && err == nil, err
	}
	err = s.alignExternal(ctx, p.name, rec, version, p.display, p.roles)
	if kernel.CodeOf(err) == kernel.CodeConflict {
		return true, nil
	}
	return false, err
}

// externalLink reads the link of an identity: the name of its record, and false when it has none yet.
func (s *Service) externalLink(ctx context.Context, key string) (string, bool, error) {
	data, _, err := s.store.Get(ctx, kindExternal, key)
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			return "", false, nil
		}
		return "", false, err
	}
	rec, err := decodeRecord(data, func(r externalRec) int { return r.V })
	if err != nil {
		return "", false, err
	}
	return rec.Name, true, nil
}

// createExternal makes the link and then the record of a person who signs in for the first time with a role. The link comes first, so that a
// sign-in that stops between the two finds its name again. done is false when another sign-in made one of them first.
func (s *Service) createExternal(ctx context.Context, p externalPerson) (bool, error) {
	now := s.clock.Now()
	key, name := p.key, p.name
	if !p.linked {
		link := externalRec{V: recordVersion, Name: name, Issuer: p.login.Issuer, Subject: p.login.Subject, CreatedAt: now}
		if _, err := s.store.Put(ctx, kindExternal, key, encode(link), 0); err != nil {
			if kernel.CodeOf(err) == kernel.CodeConflict {
				return false, nil
			}
			return false, err
		}
	}
	rec := subjectRec{
		V: recordVersion, Kind: string(access.SubjectPerson), DisplayName: p.display, Description: externalDescription,
		Roles: roleNames(p.roles), CreatedAt: now, CreatedBy: ExternalActor.ID, External: key,
	}
	if _, err := s.store.Put(ctx, kindSubject, name, encode(rec), 0); err != nil {
		if kernel.CodeOf(err) == kernel.CodeConflict {
			return false, nil
		}
		return false, err
	}
	s.audit("principal_created", ExternalActor, "target", name, "target_kind", string(access.SubjectPerson), "roles", rec.Roles)
	return true, nil
}

// alignExternal brings the roles and the display name of a record in line with the sign-in. A conflict comes back for the caller to read again.
func (s *Service) alignExternal(ctx context.Context, name string, rec subjectRec, version int64, display string, roles []access.Role) error {
	want := roleNames(roles)
	have := slices.Clone(rec.Roles)
	slices.Sort(have)
	sorted := slices.Clone(want)
	slices.Sort(sorted)
	rolesChanged := !slices.Equal(have, sorted)
	if !rolesChanged && (display == "" || display == rec.DisplayName) {
		return nil
	}
	if display != "" {
		rec.DisplayName = display
	}
	rec.Roles = want
	if _, err := s.store.Put(ctx, kindSubject, name, encode(rec), version); err != nil {
		return err
	}
	if rolesChanged {
		s.audit("principal_roles_changed", ExternalActor, "target", name, "target_kind", string(access.SubjectPerson), "roles", want)
	}
	return nil
}

// alignExternalGrants makes the grants that stand for the rules the ones the person holds now: one for each entitlement, and none for a
// rule the person no longer meets. Only the grants this made are touched. Every role of such a person is under grants, so a role that comes
// back after it went reads what its rule says and never more.
func (s *Service) alignExternalGrants(ctx context.Context, name string, entitlements []access.Entitlement) error {
	want := map[string]access.Entitlement{}
	for _, e := range entitlements {
		want[e.Key] = e
	}
	if s.externalGrantsCurrent(ctx, name, want) {
		return nil
	}
	s.extMu.Lock()
	defer s.extMu.Unlock()
	grants, _, err := s.loadGrants(ctx, name)
	if err != nil {
		return err
	}
	have, err := s.revokeStaleExternal(ctx, grants, want)
	if err != nil {
		return err
	}
	for _, key := range sortedKeys(want) {
		if have[key] {
			continue
		}
		e := want[key]
		req := access.GrantRequest{SubjectID: name, Role: e.Role, Scope: access.Scope{KGs: e.KGs}, MaxGrade: e.MaxGrade, Reason: externalReasonPrefix + key}
		if _, err := s.CreateGrant(ctx, ExternalActor, req); err != nil {
			return err
		}
	}
	return nil
}

// revokeStaleExternal revokes the grants a sign-in made that no rule asks for (or that repeat one), and returns the rules that are already met.
func (s *Service) revokeStaleExternal(ctx context.Context, grants []access.Grant, want map[string]access.Entitlement) (map[string]bool, error) {
	now := s.clock.Now()
	have := map[string]bool{}
	for _, g := range grants {
		key, ok := managedKey(g)
		if !ok || !g.Active(now) {
			continue
		}
		if _, keep := want[key]; keep && !have[key] {
			have[key] = true
			continue
		}
		if _, err := s.RevokeGrant(ctx, ExternalActor, g.ID); err != nil && kernel.CodeOf(err) != kernel.CodeConflict {
			return nil, err
		}
	}
	return have, nil
}

// externalGrantsCurrent says that the grants already are what the entitlements ask for, so a sign-in takes no lock and makes no write.
func (s *Service) externalGrantsCurrent(ctx context.Context, name string, want map[string]access.Entitlement) bool {
	grants, _, err := s.loadGrants(ctx, name)
	if err != nil {
		return false
	}
	now := s.clock.Now()
	seen := map[string]bool{}
	for _, g := range grants {
		key, ok := managedKey(g)
		if !ok || !g.Active(now) {
			continue
		}
		if _, keep := want[key]; !keep || seen[key] {
			return false
		}
		seen[key] = true
	}
	return len(seen) == len(want)
}

// managedKey is the key of the rule a grant stands for, and false for a grant that no sign-in made.
func managedKey(g access.Grant) (string, bool) {
	if g.GrantedBy != ExternalActor.ID || !strings.HasPrefix(g.Reason, externalReasonPrefix) {
		return "", false
	}
	return strings.TrimPrefix(g.Reason, externalReasonPrefix), true
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// cleanDisplay is the display name of a person: what the provider says, without control characters and no longer than the record allows, and
// the user name when it says nothing.
func cleanDisplay(display, username string) string {
	text := strings.TrimSpace(display)
	if text == "" {
		text = strings.TrimSpace(username)
	}
	var b strings.Builder
	n := 0
	for _, r := range text {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			continue
		}
		if n++; n > maxDisplayName {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}
