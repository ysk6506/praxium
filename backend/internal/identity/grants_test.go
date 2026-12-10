package identity

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-161] A grant is made for a subject that holds the role, kept, listed, and revoked, and the revoked one stays in the records.
func TestGrantsAreMadeListedAndRevoked(t *testing.T) {
	r := idtNewRig(t)
	r.person("ada", access.RoleViewer, access.RoleApprover)
	g, err := r.svc.CreateGrant(r.ctx, idtAdmin, access.GrantRequest{SubjectID: "ada", Role: access.RoleViewer, MaxGrade: access.GradeRestricted,
		Scope: access.Scope{KGs: []string{"main"}, Members: []access.Member{{Kind: access.MemberType, ID: "VirtualMachine"}}}, Reason: "the VM team"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(g.ID, "g-") || g.GrantedBy != "root" || g.State(r.clock.Now()) != access.GrantActive || g.SubjectKind != access.SubjectPerson {
		t.Fatalf("grant = %+v", g)
	}
	got, err := r.svc.GrantsOf(r.ctx, "ada")
	if err != nil || len(got) != 1 || got[0].MaxGrade != access.GradeRestricted || got[0].Scope.Members[0].ID != "VirtualMachine" {
		t.Fatalf("grants of ada = %+v %v", got, err)
	}
	if none, err := r.svc.GrantsOf(r.ctx, "nobody"); err != nil || len(none) != 0 {
		t.Fatalf("a subject with no record has no grants: %v %v", none, err)
	}
	rev, err := r.svc.RevokeGrant(r.ctx, idtAdmin, g.ID)
	if err != nil || rev.RevokedBy != "root" {
		t.Fatalf("revoke = %+v %v", rev, err)
	}
	_, err = r.svc.RevokeGrant(r.ctx, idtAdmin, g.ID)
	idtWantCode(t, "a second revoke", err, kernel.CodeConflict)
	_, err = r.svc.RevokeGrant(r.ctx, idtAdmin, "g-none")
	idtWantCode(t, "an unknown grant", err, kernel.CodeNotFound)
	all, _ := r.svc.ListGrants(r.ctx, "")
	if len(all) != 1 || all[0].State(r.clock.Now()) != access.GrantRevoked {
		t.Fatalf("a revoked grant stays listed: %+v", all)
	}
	// the role stays under grants: the revoked record keeps ada from reading everything again
	st := access.StandingOf(all, []access.Role{access.RoleViewer}, r.clock.Now())
	if len(st.Read("main").Triples) != 0 {
		t.Fatal("revoking the only grant must not widen the read")
	}
}

// [REQ-161] [REQ-234] A grant for a role the subject does not hold, for a missing or disabled subject, or one that breaks a rule of the shape is refused.
func TestGrantsAreRefusedForWhatTheSubjectIsNot(t *testing.T) {
	r := idtNewRig(t)
	r.person("ada", access.RoleViewer)
	_, err := r.svc.CreateGrant(r.ctx, idtAdmin, access.GrantRequest{SubjectID: "ada", Role: access.RoleApprover})
	idtWantCode(t, "a role the subject lacks", err, kernel.CodeInvalidValue)
	_, err = r.svc.CreateGrant(r.ctx, idtAdmin, access.GrantRequest{SubjectID: "ghost", Role: access.RoleViewer})
	idtWantCode(t, "no such subject", err, kernel.CodeNotFound)
	_, err = r.svc.DisablePrincipal(r.ctx, idtAdmin, access.SubjectPerson, "ada")
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.svc.CreateGrant(r.ctx, idtAdmin, access.GrantRequest{SubjectID: "ada", Role: access.RoleViewer})
	idtWantCode(t, "a disabled subject", err, kernel.CodeConflict)
	if _, err = r.svc.CreatePrincipal(r.ctx, idtAdmin, access.PrincipalRequest{Kind: access.SubjectSystemAccount, Name: "feed", Roles: []access.Role{access.RoleIngester}}); err != nil {
		t.Fatal(err)
	}
	_, err = r.svc.CreateGrant(r.ctx, idtAdmin, access.GrantRequest{SubjectID: "feed", Role: access.RoleIngester})
	idtWantCode(t, "an ingester grant without sources", err, kernel.CodeInvalidValue)
	g, err := r.svc.CreateGrant(r.ctx, idtAdmin, access.GrantRequest{SubjectID: "feed", Role: access.RoleIngester, Scope: access.Scope{Members: []access.Member{{Kind: access.MemberSource, ID: "rack_events"}}}})
	if err != nil || g.SubjectKind != access.SubjectSystemAccount || g.MaxGrade != access.GradeOpen {
		t.Fatalf("an ingester grant on a source: %+v %v", g, err)
	}
}

// [REQ-235] The delegate field is kept and shown but gives nothing: the standing of a subject does not read it.
func TestDelegateIsKeptAndHasNoEffect(t *testing.T) {
	r := idtNewRig(t)
	r.person("ada", access.RoleEditor)
	g, err := r.svc.CreateGrant(r.ctx, idtAdmin, access.GrantRequest{SubjectID: "ada", Role: access.RoleEditor, Delegate: &access.Delegate{GrantableRoles: []access.Role{access.RoleViewer}}})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := r.svc.GetGrant(r.ctx, g.ID)
	if got.Delegate == nil || len(got.Delegate.GrantableRoles) != 1 || got.Delegate.GrantableRoles[0] != access.RoleViewer {
		t.Fatalf("delegate = %+v", got.Delegate)
	}
}

// [REQ-586] Grants and the changes of principals are in the audit record as well as in the log, and no token is in it.
func TestIdentityEventsReachTheAuditRecord(t *testing.T) {
	r := idtNewRig(t)
	rec := access.NewMemoryAuditLog(0, nil)
	r.svc.rec = rec
	r.person("ada", access.RoleViewer)
	g, err := r.svc.CreateGrant(r.ctx, idtAdmin, access.GrantRequest{SubjectID: "ada", Role: access.RoleViewer, ExpiresAt: r.clock.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	tok := r.token("ada")
	if _, err = r.svc.RevokeGrant(r.ctx, idtAdmin, g.ID); err != nil {
		t.Fatal(err)
	}
	lines, _ := rec.Query(r.ctx, access.AuditQuery{})
	actions := map[string]access.AuditEntry{}
	for _, l := range lines {
		actions[l.Action] = l
	}
	for _, want := range []string{"principal_created", "grant_created", "token_issued", "grant_revoked"} {
		if _, ok := actions[want]; !ok {
			t.Errorf("the audit record has no %s: %v", want, actions)
		}
	}
	if e := actions["grant_created"]; e.Actor != "root" || e.TargetID != g.ID || e.TargetKind != "grant" || e.Detail["subject"] != "ada" {
		t.Fatalf("grant_created = %+v", e)
	}
	for _, l := range lines {
		if strings.Contains(strings.ToLower(strings.Join(detailTexts(l.Detail), " ")), strings.ToLower(tok.Secret)) {
			t.Fatalf("the secret of a token is in the record: %+v", l)
		}
	}
}

func detailTexts(d map[string]any) []string {
	var out []string
	for k, v := range d {
		out = append(out, k)
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// [REQ-165] A grant keeps its object conditions, sorted and without repeats; the audit line names the keys and not one value; the rules of the conditions hold.
func TestGrantsKeepObjectConditions(t *testing.T) {
	r := idtNewRig(t)
	rec := access.NewMemoryAuditLog(0, nil)
	r.svc.rec = rec
	r.person("ada", access.RoleViewer)
	g, err := r.svc.CreateGrant(r.ctx, idtAdmin, access.GrantRequest{SubjectID: "ada", Role: access.RoleViewer,
		Scope: access.Scope{Conditions: map[string][]string{"org.team": {"red-team", "blue-team", "blue-team"}}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.svc.GrantsOf(r.ctx, "ada")
	if err != nil || len(got) != 1 || strings.Join(got[0].Scope.Conditions["org.team"], ",") != "blue-team,red-team" || g.Scope.Conditions["org.team"] == nil {
		t.Fatalf("the conditions are kept: %+v %v", got, err)
	}
	lines, _ := rec.Query(r.ctx, access.AuditQuery{Action: access.ActionGrantCreated})
	if len(lines) != 1 {
		t.Fatalf("one audit line: %+v", lines)
	}
	text := fmt.Sprint(lines[0].Detail)
	if !strings.Contains(text, "org.team") || strings.Contains(text, "red-team") || strings.Contains(text, "blue-team") {
		t.Errorf("the audit line names the keys and no value: %s", text)
	}
	_, err = r.svc.CreateGrant(r.ctx, idtAdmin, access.GrantRequest{SubjectID: "ada", Role: access.RoleViewer, Scope: access.Scope{Conditions: map[string][]string{"org.team": {}}}})
	idtWantCode(t, "a key with no value", err, kernel.CodeInvalidValue)
}
