package access

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// More codes of this unit (ADR-0044). The first two say why an authenticator refused a token that it knew; the
// server answers all of them with the same problem, and only the audit log tells them apart.
const (
	// CodeTokenRevoked is a token that someone revoked.
	CodeTokenRevoked kernel.Code = "access_token_revoked"
	// CodeSubjectDisabled is a token whose owner is disabled.
	CodeSubjectDisabled kernel.Code = "access_subject_disabled"
)

// ContextAuthenticator is an Authenticator that reads a store and so takes the context of the request. The server
// prefers it over Authenticate when the authenticator has it.
type ContextAuthenticator interface {
	Authenticator
	AuthenticateContext(ctx context.Context, token string) (Subject, error)
}

// Principal is a user or a service account as the management API shows it. ID is its name: unique among all
// principals and never changed.
type Principal struct {
	Kind        SubjectKind
	ID          string
	DisplayName string
	Description string
	Roles       []Role
	Disabled    bool
	CreatedAt   time.Time
	CreatedBy   string
	// DisabledAt is the zero time while the principal is enabled.
	DisabledAt time.Time
	// Version is the version of the stored record: it goes up at every change of the principal, so it is what an If-Match tag of the principal follows.
	Version int64
	// External says that an identity provider decides the roles of the principal (it is made and kept by sign-in), so a change through the
	// API would be written over by the next sign-in.
	External bool
}

// PrincipalRequest asks for a new principal.
type PrincipalRequest struct {
	Kind        SubjectKind
	Name        string
	DisplayName string
	Description string
	Roles       []Role
}

// TokenState is what a token can do at a moment.
type TokenState string

// The states of a token. A revoked token stays listed.
const (
	TokenActive  TokenState = "active"
	TokenExpired TokenState = "expired"
	TokenRevoked TokenState = "revoked"
)

// TokenInfo is a token as the management API shows it. It never holds the secret or its hash.
type TokenInfo struct {
	ID          string
	Owner       string
	OwnerKind   SubjectKind
	Roles       []Role
	Description string
	State       TokenState
	CreatedAt   time.Time
	CreatedBy   string
	ExpiresAt   time.Time
	// LastUsedAt is the zero time for a token never used. It is kept to the minute.
	LastUsedAt time.Time
	RevokedAt  time.Time
	RevokedBy  string
	// ReplacedBy is the token that took the place of this one in a rotation, empty for a token that was not rotated; RotatedAt is when.
	ReplacedBy string
	RotatedAt  time.Time
}

// TokenRequest asks for a new token of an owner. No roles means the roles the owner has; the roles of a token can
// only narrow those. No lifetime means the default.
type TokenRequest struct {
	Owner       string
	Roles       []Role
	Description string
	Lifetime    time.Duration
}

// MaxRotationGrace is the longest time the old token of a rotation stays good, and DefaultRotationGrace the time when the request names none.
const (
	MaxRotationGrace     = 7 * 24 * time.Hour
	DefaultRotationGrace = 24 * time.Hour
)

// RoleChange asks to put other roles on a principal. ExpectVersion is the version of the record the caller read (Principal.Version); the change is
// refused as stale when the record has moved on. AllowSelf lets an actor change its own roles (the deployments that set solo_approval).
type RoleChange struct {
	Kind          SubjectKind
	ID            string
	Roles         []Role
	Reason        string
	ExpectVersion int64
	AllowSelf     bool
}

// RoleChanged is the principal before and after a change of its roles.
type RoleChanged struct {
	Before, After Principal
}

// RotateRequest asks to replace one token of a service account with a new one. Grace is how long the old token stays good (zero stops it at once); no
// Lifetime means the default lifetime of a token.
type RotateRequest struct {
	Account     string
	TokenID     string
	Grace       time.Duration
	Lifetime    time.Duration
	Description string
}

// RotatedToken is the new token with its secret (shown once, as IssuedToken) and the old token as it is after the rotation.
type RotatedToken struct {
	New IssuedToken
	Old TokenInfo
}

// IssuedToken is a new token. Secret is the whole token in plain text: this is the one time it exists outside the
// hands of the caller, and it is never stored.
type IssuedToken struct {
	Info   TokenInfo
	Secret string
}

// Directory is the port of the management of principals and tokens. The server's routes call it; the identity unit
// implements it. The actor is who asks, for the audit log. Errors carry kernel codes: invalid_value for a request
// that breaks a rule, not_found, and conflict for a state that does not allow it.
type Directory interface {
	CreatePrincipal(ctx context.Context, actor Subject, req PrincipalRequest) (Principal, error)
	ListPrincipals(ctx context.Context, kind SubjectKind) ([]Principal, error)
	DisablePrincipal(ctx context.Context, actor Subject, kind SubjectKind, id string) (Principal, error)
	// GetPrincipal reads one user or service account, or a not_found error.
	GetPrincipal(ctx context.Context, kind SubjectKind, id string) (Principal, error)
	// ChangeRoles replaces the roles of a principal. A conflict says the version is not the one the caller read, or the change is one that is not
	// allowed (the last administrator, a person an identity provider manages, the actor itself).
	ChangeRoles(ctx context.Context, actor Subject, req RoleChange) (RoleChanged, error)
	// EnablePrincipal turns a disabled user on again and ends every token it held, so that a token that was refused while the user was off does not
	// come back; it says how many it ended. A user that is on already is returned as it is.
	EnablePrincipal(ctx context.Context, actor Subject, kind SubjectKind, id string) (Principal, int, error)
	// RotateToken issues a token in the place of one of a service account and lets the old one run out after a grace period.
	RotateToken(ctx context.Context, actor Subject, req RotateRequest) (RotatedToken, error)
	IssueToken(ctx context.Context, actor Subject, req TokenRequest) (IssuedToken, error)
	// ListTokens lists the tokens of one owner, or all of them when owner is empty.
	ListTokens(ctx context.Context, owner string) ([]TokenInfo, error)
	GetToken(ctx context.Context, id string) (TokenInfo, error)
	RevokeToken(ctx context.Context, actor Subject, id string) (TokenInfo, error)
}

// FailureLimiter is the port that slows down a caller who keeps presenting tokens that are refused. The key is
// where the caller comes from. A good token passes from a blocked key; a refused one from a blocked key is answered 429 and not counted.
type FailureLimiter interface {
	// Blocked says whether the key may not try now, and for how long.
	Blocked(key string) (retryAfter time.Duration, blocked bool)
	// Failed records one refused token. A good token clears nothing: the failures of others on the same address
	// stay, and run out with the time window.
	Failed(key string)
}
