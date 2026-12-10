package oidc

import (
	"context"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// Authenticator turns a token of the provider into a subject: it verifies the token, applies the rules of the operator to its groups, and asks
// the directory of the product for the person (access.ExternalDirectory has what that does).
type Authenticator struct {
	Verifier  *Verifier
	Rules     *Rules
	Directory access.ExternalDirectory
}

var _ access.ContextAuthenticator = (*Authenticator)(nil)

// authenticateTimeout bounds one authentication for a caller that has no context.
const authenticateTimeout = 15 * time.Second

// Authenticate is AuthenticateContext with a time limit.
func (a *Authenticator) Authenticate(token string) (access.Subject, error) {
	ctx, cancel := context.WithTimeout(context.Background(), authenticateTimeout)
	defer cancel()
	return a.AuthenticateContext(ctx, token)
}

// AuthenticateContext implements access.ContextAuthenticator.
func (a *Authenticator) AuthenticateContext(ctx context.Context, token string) (access.Subject, error) {
	claims, err := a.Verifier.Verify(ctx, token)
	if err != nil {
		return access.Subject{}, err
	}
	return a.Directory.SignInExternal(ctx, access.ExternalLogin{
		Issuer: claims.Issuer, Subject: claims.Subject, Username: claims.Username, DisplayName: claims.DisplayName,
		Entitlements: a.Rules.Entitlements(claims.Groups),
	})
}

// Chain is the authenticator of a server that takes both the access tokens it makes itself (of its service accounts and its users) and the
// tokens of the provider: a token of the form of the first goes to the first, a signed token of three parts to the provider's, and
// anything else to the first, which refuses it. A token goes to one of them and never to the other after a refusal, so the refusal of
// one is not a way to learn what the other would say.
type Chain struct {
	Builtin access.Authenticator
	OIDC    *Authenticator
}

var _ access.ContextAuthenticator = Chain{}

// Authenticate is AuthenticateContext with a time limit.
func (c Chain) Authenticate(token string) (access.Subject, error) {
	ctx, cancel := context.WithTimeout(context.Background(), authenticateTimeout)
	defer cancel()
	return c.AuthenticateContext(ctx, token)
}

// AuthenticateContext implements access.ContextAuthenticator.
func (c Chain) AuthenticateContext(ctx context.Context, token string) (access.Subject, error) {
	if c.OIDC != nil && !strings.HasPrefix(token, builtinPrefix) && strings.Count(token, ".") == 2 {
		return c.OIDC.AuthenticateContext(ctx, token)
	}
	if ca, ok := c.Builtin.(access.ContextAuthenticator); ok {
		return ca.AuthenticateContext(ctx, token)
	}
	return c.Builtin.Authenticate(token)
}

// builtinPrefix starts every access token the product makes (identity.TokenPrefix, which this package does not import).
const builtinPrefix = "pxm_"
