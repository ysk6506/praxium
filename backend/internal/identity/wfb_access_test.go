package identity

import (
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The changes of ADR-0256 on the identity service: reading one principal, putting other roles on a user, turning a user on again and rotating the token
// of a service account. The names are made up. Every helper here starts with wfb.

func wfbAsk(roles ...access.Role) access.RoleChange {
	return access.RoleChange{Kind: access.SubjectPerson, ID: "ann", Roles: roles, Reason: "moved to the night shift"}
}

// [REQ-1910] [REQ-1911]
func TestWfbAUserIsReadAndItsRolesAreChangedUnderTheVersionTheCallerRead(t *testing.T) {
	r := idtNewRig(t)
	r.person("root", access.RoleAdmin)
	ann := r.person("ann", access.RoleViewer)
	got, err := r.svc.GetPrincipal(r.ctx, access.SubjectPerson, "ann")
	if err != nil || got.ID != "ann" || got.Version != ann.Version || got.Version == 0 {
		t.Fatalf("the read: %+v %v", got, err)
	}
	_, err = r.svc.GetPrincipal(r.ctx, access.SubjectSystemAccount, "ann")
	idtWantCode(t, "a user read as a service account", err, kernel.CodeNotFound)
	_, err = r.svc.GetPrincipal(r.ctx, access.SubjectPerson, "nobody")
	idtWantCode(t, "no user", err, kernel.CodeNotFound)

	req := wfbAsk(access.RoleViewer, access.RoleOperator)
	req.ExpectVersion = got.Version
	done, err := r.svc.ChangeRoles(r.ctx, idtAdmin, req)
	if err != nil || len(done.After.Roles) != 2 || done.After.Version <= got.Version || len(done.Before.Roles) != 1 {
		t.Fatalf("the change: %+v %v", done, err)
	}
	// the version the caller read is old now
	_, err = r.svc.ChangeRoles(r.ctx, idtAdmin, req)
	idtWantCode(t, "a change under an old version", err, kernel.CodeConflict)
	// no reason, an unknown role and a role that does not fit the kind
	bad := wfbAsk(access.RoleViewer)
	bad.Reason = "  "
	_, err = r.svc.ChangeRoles(r.ctx, idtAdmin, bad)
	idtWantCode(t, "no reason", err, kernel.CodeInvalidValue)
	_, err = r.svc.ChangeRoles(r.ctx, idtAdmin, wfbAsk("root"))
	idtWantCode(t, "an unknown role", err, kernel.CodeInvalidValue)
	_, err = r.svc.ChangeRoles(r.ctx, idtAdmin, wfbAsk(access.RoleIngester))
	idtWantCode(t, "ingester for a person", err, kernel.CodeInvalidValue)
	// the same roles change nothing and write nothing
	puts := r.store.writes(kindSubject)
	same, err := r.svc.ChangeRoles(r.ctx, idtAdmin, wfbAsk(access.RoleOperator, access.RoleViewer))
	if err != nil || same.After.Version != same.Before.Version || r.store.writes(kindSubject) != puts {
		t.Fatalf("the same roles: %+v %v (%d writes more)", same, err, r.store.writes(kindSubject)-puts)
	}
}

// [REQ-1911]
func TestWfbRolesAreKeptFromTheChangesThatWouldLockTheServerOrBeWrittenOver(t *testing.T) {
	r := idtNewRig(t)
	root := r.person("root", access.RoleAdmin)
	r.person("ann", access.RoleViewer)
	self := access.RoleChange{Kind: access.SubjectPerson, ID: "root", Roles: []access.Role{access.RoleAdmin, access.RoleApprover}, Reason: "a second role"}
	_, err := r.svc.ChangeRoles(r.ctx, access.Subject{Kind: access.SubjectPerson, ID: "root", Roles: root.Roles}, self)
	idtWantCode(t, "an actor changing itself", err, kernel.CodeConflict)
	self.AllowSelf = true
	done, err := r.svc.ChangeRoles(r.ctx, access.Subject{Kind: access.SubjectPerson, ID: "root", Roles: root.Roles}, self)
	if err != nil || len(done.After.Roles) != 2 {
		t.Fatalf("the allowed change of oneself: %+v %v", done, err)
	}
	// the last administrator cannot lose the role; with a second one it can
	last := access.RoleChange{Kind: access.SubjectPerson, ID: "root", Roles: []access.Role{access.RoleViewer}, Reason: "leaves", AllowSelf: true}
	_, err = r.svc.ChangeRoles(r.ctx, idtAdmin, last)
	idtWantCode(t, "the last administrator", err, kernel.CodeConflict)
	r.person("deputy", access.RoleAdmin)
	if _, err = r.svc.ChangeRoles(r.ctx, idtAdmin, last); err != nil {
		t.Fatalf("with another administrator: %v", err)
	}
	// a person an identity provider manages is not changed here
	rec, version, err := r.svc.loadSubject(r.ctx, "ann")
	if err != nil {
		t.Fatal(err)
	}
	rec.External = "idp:ann"
	if _, err = r.svc.store.Put(r.ctx, kindSubject, "ann", encode(rec), version); err != nil {
		t.Fatal(err)
	}
	_, err = r.svc.ChangeRoles(r.ctx, idtAdmin, wfbAsk(access.RoleEditor))
	idtWantCode(t, "a person of an identity provider", err, kernel.CodeConflict)
	if p, err := r.svc.GetPrincipal(r.ctx, access.SubjectPerson, "ann"); err != nil || !p.External {
		t.Fatalf("the read says the identity provider decides: %+v %v", p, err)
	}
}

// [REQ-1911]
func TestWfbATokenFollowsTheRolesOfItsOwnerWhenTheyChange(t *testing.T) {
	r := idtNewRig(t)
	r.person("ann", access.RoleViewer, access.RoleOperator)
	tok := r.token("ann")
	if _, err := r.svc.ChangeRoles(r.ctx, idtAdmin, wfbAsk(access.RoleViewer)); err != nil {
		t.Fatal(err)
	}
	subject, err := r.svc.Authenticate(tok.Secret)
	if err != nil || len(subject.Roles) != 1 || subject.Roles[0] != access.RoleViewer {
		t.Fatalf("the token after a role was taken: %+v %v", subject, err)
	}
	// a role added later is not on a token made before it
	if _, err = r.svc.ChangeRoles(r.ctx, idtAdmin, wfbAsk(access.RoleViewer, access.RoleOperator)); err != nil {
		t.Fatal(err)
	}
	if subject, err = r.svc.Authenticate(tok.Secret); err != nil || len(subject.Roles) != 2 {
		t.Fatalf("the token holds the roles it was made with that its owner has: %+v %v", subject, err)
	}
}

// [REQ-1912]
func TestWfbEnablingAUserEndsEveryTokenItHeldAndTheNewOnesWork(t *testing.T) {
	r := idtNewRig(t)
	r.person("root", access.RoleAdmin)
	r.person("ann", access.RoleViewer)
	old := r.token("ann")
	if _, err := r.svc.DisablePrincipal(r.ctx, idtAdmin, access.SubjectPerson, "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Authenticate(old.Secret); err == nil {
		t.Fatal("a token of a disabled user works")
	}
	p, ended, err := r.svc.EnablePrincipal(r.ctx, idtAdmin, access.SubjectPerson, "ann")
	if err != nil || p.Disabled || !p.DisabledAt.IsZero() || ended != 1 {
		t.Fatalf("enable: %+v ended %d %v", p, ended, err)
	}
	_, err = r.svc.Authenticate(old.Secret)
	idtWantCode(t, "the token of before the stop", err, access.CodeTokenRevoked)
	if _, err = r.svc.Authenticate(r.token("ann").Secret); err != nil {
		t.Fatalf("a new token of the user: %v", err)
	}
	// a user that is on is returned as it is
	again, ended, err := r.svc.EnablePrincipal(r.ctx, idtAdmin, access.SubjectPerson, "ann")
	if err != nil || again.Disabled || ended != 0 {
		t.Fatalf("enable of a user that is on: %+v %d %v", again, ended, err)
	}
	_, _, err = r.svc.EnablePrincipal(r.ctx, idtAdmin, access.SubjectPerson, "nobody")
	idtWantCode(t, "no user", err, kernel.CodeNotFound)
	if strings.Contains(r.logs.String(), old.Secret) {
		t.Fatal("the log holds a token")
	}
}

func wfbAccount(r *idtRig) access.IssuedToken {
	r.t.Helper()
	if _, err := r.svc.CreatePrincipal(r.ctx, idtAdmin, access.PrincipalRequest{Kind: access.SubjectSystemAccount, Name: "rack-feed", Roles: []access.Role{access.RoleIngester}}); err != nil {
		r.t.Fatal(err)
	}
	return r.token("rack-feed")
}

// [REQ-1913]
func TestWfbRotatingATokenKeepsTheOldOneForTheGraceAndThenStopsIt(t *testing.T) {
	r := idtNewRig(t)
	old := wfbAccount(r)
	done, err := r.svc.RotateToken(r.ctx, idtAdmin, access.RotateRequest{Account: "rack-feed", TokenID: old.Info.ID, Grace: time.Hour})
	if err != nil || done.New.Secret == "" || done.New.Secret == old.Secret || done.Old.ReplacedBy != done.New.Info.ID || done.Old.RotatedAt.IsZero() {
		t.Fatalf("rotate: %+v %v", done, err)
	}
	if got := done.Old.ExpiresAt.Sub(r.clock.Now()); got != time.Hour {
		t.Fatalf("the old token ends in %v, want the grace", got)
	}
	if len(done.New.Info.Roles) != 1 || done.New.Info.Roles[0] != access.RoleIngester {
		t.Fatalf("the new token holds %v", done.New.Info.Roles)
	}
	for _, tok := range []string{old.Secret, done.New.Secret} {
		if _, err := r.svc.Authenticate(tok); err != nil {
			t.Fatalf("within the grace a token is refused: %v", err)
		}
	}
	r.advance(time.Hour)
	_, err = r.svc.Authenticate(old.Secret)
	idtWantCode(t, "the old token after the grace", err, access.CodeTokenExpired)
	if _, err = r.svc.Authenticate(done.New.Secret); err != nil {
		t.Fatalf("the new token after the grace: %v", err)
	}
	// it cannot be rotated again, and the lines of the audit hold ids and no secret
	_, err = r.svc.RotateToken(r.ctx, idtAdmin, access.RotateRequest{Account: "rack-feed", TokenID: old.Info.ID})
	idtWantCode(t, "a token that was rotated", err, kernel.CodeConflict)
	if strings.Contains(r.logs.String(), old.Secret) || strings.Contains(r.logs.String(), done.New.Secret) || !strings.Contains(r.logs.String(), "token_rotated") {
		t.Fatal("the audit holds a secret, or says nothing of the rotation")
	}
}

// [REQ-1913]
func TestWfbAGraceOfZeroStopsTheOldTokenAtOnceAndNeverLengthensItsLife(t *testing.T) {
	r := idtNewRig(t)
	old := wfbAccount(r)
	done, err := r.svc.RotateToken(r.ctx, idtAdmin, access.RotateRequest{Account: "rack-feed", TokenID: old.Info.ID, Grace: access.DefaultRotationGrace})
	if err != nil || done.Old.ExpiresAt.Sub(r.clock.Now()) != access.DefaultRotationGrace {
		t.Fatalf("the default grace: %+v %v", done.Old, err)
	}
	// a token whose life ends sooner than the grace keeps its end
	short, err := r.svc.IssueToken(r.ctx, idtAdmin, access.TokenRequest{Owner: "rack-feed", Lifetime: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	k, err := r.svc.RotateToken(r.ctx, idtAdmin, access.RotateRequest{Account: "rack-feed", TokenID: short.Info.ID, Grace: access.MaxRotationGrace})
	if err != nil || k.Old.ExpiresAt.Sub(r.clock.Now()) != 2*time.Hour {
		t.Fatalf("the grace lengthened the life: %+v %v", k.Old, err)
	}
	// zero: the old token is refused in the same moment
	now, err := r.svc.RotateToken(r.ctx, idtAdmin, access.RotateRequest{Account: "rack-feed", TokenID: done.New.Info.ID, Grace: 0, Description: "second"})
	if err != nil || now.New.Info.Description != "second" {
		t.Fatalf("rotate with no grace: %+v %v", now, err)
	}
	_, err = r.svc.Authenticate(done.New.Secret)
	idtWantCode(t, "the old token with no grace", err, access.CodeTokenExpired)
}

// [REQ-1913]
func TestWfbATokenIsRotatedOnlyBySomeoneWhoHasItAndWhenItIsInUse(t *testing.T) {
	r := idtNewRig(t)
	old := wfbAccount(r)
	r.person("ann", access.RoleViewer)
	annTok := r.token("ann")
	_, err := r.svc.RotateToken(r.ctx, idtAdmin, access.RotateRequest{Account: "rack-feed", TokenID: annTok.Info.ID})
	idtWantCode(t, "a token of another owner", err, kernel.CodeNotFound)
	_, err = r.svc.RotateToken(r.ctx, idtAdmin, access.RotateRequest{Account: "ann", TokenID: annTok.Info.ID})
	idtWantCode(t, "a user as a service account", err, kernel.CodeNotFound)
	_, err = r.svc.RotateToken(r.ctx, idtAdmin, access.RotateRequest{Account: "rack-feed", TokenID: old.Info.ID, Grace: -time.Second})
	idtWantCode(t, "a negative grace", err, kernel.CodeInvalidValue)
	_, err = r.svc.RotateToken(r.ctx, idtAdmin, access.RotateRequest{Account: "rack-feed", TokenID: old.Info.ID, Grace: access.MaxRotationGrace + time.Second})
	idtWantCode(t, "a grace that is too long", err, kernel.CodeInvalidValue)
	if _, err = r.svc.RevokeToken(r.ctx, idtAdmin, old.Info.ID); err != nil {
		t.Fatal(err)
	}
	_, err = r.svc.RotateToken(r.ctx, idtAdmin, access.RotateRequest{Account: "rack-feed", TokenID: old.Info.ID})
	idtWantCode(t, "a revoked token", err, kernel.CodeConflict)
	other := r.token("rack-feed")
	if _, err = r.svc.DisablePrincipal(r.ctx, idtAdmin, access.SubjectSystemAccount, "rack-feed"); err != nil {
		t.Fatal(err)
	}
	_, err = r.svc.RotateToken(r.ctx, idtAdmin, access.RotateRequest{Account: "rack-feed", TokenID: other.Info.ID})
	idtWantCode(t, "a disabled account", err, kernel.CodeConflict)
}
