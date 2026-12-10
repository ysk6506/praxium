package oidc

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/identity"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

type authRig struct {
	idp   *fakeIdP
	key   oidKey
	svc   *identity.Service
	auth  *Authenticator
	chain Chain
	clock *kernel.ManualClock
}

func newAuthRig(t *testing.T, rules string) *authRig {
	t.Helper()
	k := rsaKey(t, "rsa-1", 0)
	p := newFakeIdP(t, k)
	v, clock, _ := verifierFor(t, p, nil)
	n := 0
	svc, err := identity.New(identity.Config{
		Store: identity.NewMemoryStore(), Clock: clock, Log: slog.New(slog.DiscardHandler),
		Random: func(b int) string { n++; return strings.Repeat(string(rune('a'+n%6)), 2*b) },
	})
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseRules([]byte(rules))
	if err != nil {
		t.Fatal(err)
	}
	a := &Authenticator{Verifier: v, Rules: r, Directory: svc}
	return &authRig{idp: p, key: k, svc: svc, auth: a, chain: Chain{Builtin: svc, OIDC: a}, clock: clock}
}

const authRules = `{"rules": [
	{"group": "example-viewers", "role": "viewer", "kgs": ["prod"], "max_grade": "restricted"},
	{"group": "example-ops", "role": "operator"}
]}`

// [REQ-160] [REQ-1286] The groups of a token become the roles and the grants of the person; the same person comes back as the same subject, so the audit
// record and the limits of an account are per person.
func TestAuthenticatorMapsGroupsToRolesAndGrants(t *testing.T) {
	r := newAuthRig(t, authRules)
	ctx := context.Background()
	got, err := r.auth.AuthenticateContext(ctx, r.idp.token(r.key, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != access.SubjectPerson || !strings.HasPrefix(got.ID, "kim-") || !got.HoldsAny(access.RoleViewer) || !got.HoldsAny(access.RoleOperator) || got.HoldsAny(access.RoleAdmin) || got.DisplayName != "Kim Example" {
		t.Fatalf("subject %+v", got)
	}
	grants, err := r.svc.GrantsOf(ctx, got.ID)
	if err != nil || len(grants) != 2 {
		t.Fatalf("grants %+v, %v", grants, err)
	}
	if !access.StandingOf(grants, got.Roles, r.clock.Now()).Read("elsewhere").Any() {
		t.Fatalf("the operator rule has no KGs, so it holds on all of them")
	}
	again, err := r.auth.Authenticate(r.idp.token(r.key, nil))
	if err != nil || again.ID != got.ID {
		t.Fatalf("the same person twice: %q and %q, %v", got.ID, again.ID, err)
	}
	// the groups of the next token are the groups now: the operator rule goes
	less, err := r.auth.AuthenticateContext(ctx, r.idp.token(r.key, func(c map[string]any) { c["groups"] = []string{"example-viewers"} }))
	if err != nil || less.ID != got.ID || less.HoldsAny(access.RoleOperator) || !less.HoldsAny(access.RoleViewer) {
		t.Fatalf("after leaving the operators: %+v, %v", less, err)
	}
	grants, _ = r.svc.GrantsOf(ctx, got.ID)
	st := access.StandingOf(grants, less.Roles, r.clock.Now())
	if !st.Read("prod").Any() || st.Read("elsewhere").Any() {
		t.Fatalf("the viewer rule gives the read of prod only")
	}
	if g, _ := st.Read("prod").Grade(); g != access.GradeRestricted {
		t.Fatalf("grade %s", g)
	}
}

// [REQ-160] [REQ-1286] A person in no group of the rules is signed in with no role; every route that needs a role says so, and nothing is kept for them.
func TestAuthenticatorSignsInAPersonWithNoGroupWithNoRole(t *testing.T) {
	r := newAuthRig(t, authRules)
	got, err := r.auth.AuthenticateContext(context.Background(), r.idp.token(r.key, func(c map[string]any) { c["groups"] = []string{"somebody-elses"} }))
	if err != nil || len(got.Roles) != 0 {
		t.Fatalf("subject %+v, %v", got, err)
	}
	if list, _ := r.svc.ListPrincipals(context.Background(), access.SubjectPerson); len(list) != 0 {
		t.Fatalf("a record was made: %+v", list)
	}
}

// [REQ-160] [REQ-1286] A disabled person is refused with the code every disabled owner has; a bad token is the code of a bad token and the provider down is not a refusal.
func TestAuthenticatorCodes(t *testing.T) {
	r := newAuthRig(t, authRules)
	ctx := context.Background()
	first, _ := r.auth.AuthenticateContext(ctx, r.idp.token(r.key, nil))
	if _, err := r.svc.CreatePrincipal(ctx, access.Subject{ID: "root"}, access.PrincipalRequest{Kind: access.SubjectPerson, Name: "root", Roles: []access.Role{access.RoleAdmin}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.DisablePrincipal(ctx, access.Subject{ID: "root"}, access.SubjectPerson, first.ID); err != nil {
		t.Fatal(err)
	}
	_, err := r.auth.AuthenticateContext(ctx, r.idp.token(r.key, nil))
	oidWant(t, "disabled", err, access.CodeSubjectDisabled)
	_, err = r.auth.AuthenticateContext(ctx, r.idp.token(r.key, func(c map[string]any) { c["aud"] = "x" }))
	oidWant(t, "audience", err, access.CodeTokenInvalid)
}

// [REQ-160] [REQ-1286] A server that takes both kinds of token sends each to its own authenticator and never asks the other after a refusal.
func TestChainSendsEachTokenToItsOwnAuthenticator(t *testing.T) {
	r := newAuthRig(t, authRules)
	ctx := context.Background()
	admin := access.Subject{ID: "root"}
	if _, err := r.svc.CreatePrincipal(ctx, admin, access.PrincipalRequest{Kind: access.SubjectSystemAccount, Name: "exporter", Roles: []access.Role{access.RoleViewer}}); err != nil {
		t.Fatal(err)
	}
	issued, err := r.svc.IssueToken(ctx, admin, access.TokenRequest{Owner: "exporter"})
	if err != nil {
		t.Fatal(err)
	}
	sa, err := r.chain.AuthenticateContext(ctx, issued.Secret)
	if err != nil || sa.ID != "exporter" || sa.Kind != access.SubjectSystemAccount {
		t.Fatalf("service account: %+v, %v", sa, err)
	}
	person, err := r.chain.Authenticate(r.idp.token(r.key, nil))
	if err != nil || person.Kind != access.SubjectPerson || person.TokenID != "" {
		t.Fatalf("person: %+v, %v", person, err)
	}
	if r.idp.disc.Load() != 1 {
		t.Fatalf("the built-in token went to the provider")
	}
	for _, bad := range []string{"", "x", "pxm_a.b.c", "a.b", "Bearer x"} {
		if _, err := r.chain.AuthenticateContext(ctx, bad); err == nil || kernel.CodeOf(err) != access.CodeTokenInvalid {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// no provider configured: a token with dots is a bad built-in token
	only := Chain{Builtin: r.svc}
	if _, err := only.AuthenticateContext(ctx, r.idp.token(r.key, nil)); kernel.CodeOf(err) != access.CodeTokenInvalid {
		t.Fatalf("without a provider: %v", err)
	}
}
