package access_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

var t0 = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

func grant(id string, role access.Role, scope access.Scope, max access.Grade) access.Grant {
	return access.Grant{ID: id, SubjectID: "ada", SubjectKind: access.SubjectPerson, Role: role, Scope: scope, MaxGrade: max, GrantedAt: t0}
}

func types(ids ...string) []access.Member {
	var out []access.Member
	for _, id := range ids {
		out = append(out, access.Member{Kind: access.MemberType, ID: id})
	}
	return out
}

// [REQ-161] A role with no grant record reads the whole deployment at open, as it did before grants; a record puts the role under grants.
func TestRoleWithoutGrantsKeepsTheOldBehaviour(t *testing.T) {
	st := access.StandingOf(nil, []access.Role{access.RoleViewer}, t0)
	ra := st.Read("main")
	if !ra.Whole() {
		t.Fatalf("no grants must read everything: %+v", ra)
	}
	if g, ok := ra.Grade(); !ok || g != access.GradeOpen {
		t.Fatalf("grade = %q %v, want open", g, ok)
	}
	if scopes, whole := st.ApproverScopes(); whole || scopes != nil {
		t.Fatalf("a subject without the approver role approves nothing: %v %v", scopes, whole)
	}
}

// [REQ-161] [REQ-162] A grant narrows the read to the types of its scope and sets the grade; two grants are the union and the cap of an object is the highest.
func TestGrantsAreAUnionAndTheGradeIsTheHighestOfTheMatching(t *testing.T) {
	grants := []access.Grant{
		grant("g1", access.RoleViewer, access.Scope{Members: types("VirtualMachine")}, access.GradeOpen),
		grant("g2", access.RoleViewer, access.Scope{Members: types("NetworkSwitch")}, access.GradeRestricted),
		grant("g3", access.RoleViewer, access.Scope{KGs: []string{"other"}}, access.GradeConfidential),
	}
	ra := access.StandingOf(grants, []access.Role{access.RoleViewer}, t0).Read("main")
	if len(ra.Triples) != 2 || ra.Whole() {
		t.Fatalf("two triples cover the KG main, g3 is for another KG: %+v", ra)
	}
	if _, ok := ra.Grade(); ok {
		t.Fatal("no triple covers every type, so no query grade")
	}
	whole := access.StandingOf(append(grants, grant("g4", access.RoleViewer, access.Scope{KGs: []string{"main"}}, access.GradeConfidential)), []access.Role{access.RoleViewer}, t0).Read("main")
	if g, ok := whole.Grade(); !ok || g != access.GradeConfidential || !whole.Whole() {
		t.Fatalf("a grant of the KG main with no members covers every type: %v %v", g, ok)
	}
	capped := whole.Cap(access.GradeOpen)
	if g, _ := capped.Grade(); g != access.GradeOpen {
		t.Fatalf("the cap of a channel lowers the grade: %v", g)
	}
}

// [REQ-161] A revoked or expired grant stays a record: the role does not go back to the whole deployment, it reads nothing.
func TestRevokingTheLastGrantDoesNotWidenTheScope(t *testing.T) {
	g := grant("g1", access.RoleViewer, access.Scope{Members: types("VirtualMachine")}, access.GradeOpen)
	g.RevokedAt, g.RevokedBy = t0, "root"
	st := access.StandingOf([]access.Grant{g}, []access.Role{access.RoleViewer}, t0.Add(time.Hour))
	if ra := st.Read("main"); len(ra.Triples) != 0 {
		t.Fatalf("a revoked grant gives nothing and the role stays under grants: %+v", ra)
	}
	exp := grant("g2", access.RoleViewer, access.Scope{}, access.GradeOpen)
	exp.ExpiresAt = t0.Add(time.Minute)
	if got := exp.State(t0.Add(time.Hour)); got != access.GrantExpired {
		t.Fatalf("state = %s", got)
	}
	if ra := access.StandingOf([]access.Grant{exp}, []access.Role{access.RoleViewer}, t0.Add(time.Hour)).Read("main"); len(ra.Triples) != 0 {
		t.Fatalf("an expired grant gives nothing: %+v", ra)
	}
}

// [REQ-163] The approver's scopes are what the active approver grants name; a whole grant or no record at all is the whole scope.
func TestApproverScopes(t *testing.T) {
	roles := []access.Role{access.RoleApprover}
	if _, whole := access.StandingOf(nil, roles, t0).ApproverScopes(); !whole {
		t.Fatal("no approver grant is the whole scope")
	}
	scoped := []access.Grant{grant("g1", access.RoleApprover, access.Scope{Members: []access.Member{
		{Kind: access.MemberSource, ID: "rack_sheet"}, {Kind: access.MemberLayer, ID: "network"}, {Kind: access.MemberType, ID: "Rack"}}}, access.GradeOpen)}
	scopes, whole := access.StandingOf(scoped, roles, t0).ApproverScopes()
	if whole || len(scopes) != 2 {
		t.Fatalf("the scopes are the source and the type (a layer does not scope an approval): %v %v", scopes, whole)
	}
	scoped = append(scoped, grant("g2", access.RoleApprover, access.Scope{}, access.GradeOpen))
	if _, whole := access.StandingOf(scoped, roles, t0).ApproverScopes(); !whole {
		t.Fatal("a whole grant widens to the whole scope")
	}
	revoked := scoped[0]
	revoked.RevokedAt = t0
	scopes, whole = access.StandingOf([]access.Grant{revoked}, roles, t0).ApproverScopes()
	if whole || scopes == nil || len(scopes) != 0 {
		t.Fatalf("an approver whose only grant is revoked approves nothing (an empty list, not nil): %v %v", scopes, whole)
	}
}

type book map[string][]access.Grant

func (b book) GrantsOf(_ context.Context, id string) ([]access.Grant, error) { return b[id], nil }

type brokenBook struct{}

func (brokenBook) GrantsOf(context.Context, string) ([]access.Grant, error) {
	return nil, errors.New("down")
}

// [REQ-161] [REQ-234] The authorizer judges the scope of a target that names a source: the role is not enough once the role is under grants.
func TestGrantAuthorizerJudgesTheScopeOfATarget(t *testing.T) {
	op := access.Subject{Kind: access.SubjectPerson, ID: "ada", Roles: []access.Role{access.RoleOperator}}
	b := book{"ada": {grant("g1", access.RoleOperator, access.Scope{Members: []access.Member{{Kind: access.MemberSource, ID: "rack_sheet"}}}, access.GradeOpen)}}
	az := access.GrantAuthorizer{Base: access.RoleTable{}, Book: b, Now: func() time.Time { return t0 }}
	in := az.Decide(op, access.AbilityRunSources, access.Target{Kind: "source", ID: "rack_sheet"})
	out := az.Decide(op, access.AbilityRunSources, access.Target{Kind: "source", ID: "server_list"})
	any := az.Decide(op, access.AbilityRunSources, access.Target{Kind: "source"})
	if !in.Allowed || out.Allowed || out.ReasonCode != access.ReasonForbiddenScope || !any.Allowed {
		t.Fatalf("in=%+v out=%+v any=%+v", in, out, any)
	}
	if d := az.Decide(access.Subject{ID: "bob", Roles: []access.Role{access.RoleViewer}}, access.AbilityRunSources, access.Target{Kind: "source", ID: "x"}); d.ReasonCode != access.ReasonForbiddenRole {
		t.Fatalf("a role that lacks the ability is refused by role first: %+v", d)
	}
	if d := az.Decide(access.Subject{ID: "cy", Roles: []access.Role{access.RoleOperator}}, access.AbilityRunSources, access.Target{Kind: "source", ID: "x"}); !d.Allowed {
		t.Fatalf("a subject with no grants keeps the role table: %+v", d)
	}
	closed := access.GrantAuthorizer{Base: access.RoleTable{}, Book: brokenBook{}}
	if d := closed.Decide(op, access.AbilityRunSources, access.Target{Kind: "source", ID: "x"}); d.Allowed || d.ReasonCode != access.ReasonDegraded {
		t.Fatalf("a store that cannot answer refuses: %+v", d)
	}
}

// [REQ-161] [REQ-234] [REQ-235] The shape rules of a request: the ingester names sources and is for service accounts, the admin is whole, delegate is only viewer and editor.
func TestCheckGrantRequest(t *testing.T) {
	src := access.Scope{Members: []access.Member{{Kind: access.MemberSource, ID: "rack_events"}}}
	cases := []struct {
		name string
		kind access.SubjectKind
		req  access.GrantRequest
		ok   bool
	}{
		{"viewer whole", access.SubjectPerson, access.GrantRequest{SubjectID: "a", Role: access.RoleViewer}, true},
		{"unknown role", access.SubjectPerson, access.GrantRequest{Role: "boss"}, false},
		{"bad grade", access.SubjectPerson, access.GrantRequest{Role: access.RoleViewer, MaxGrade: "secret"}, false},
		{"ingester on sources", access.SubjectSystemAccount, access.GrantRequest{Role: access.RoleIngester, Scope: src}, true},
		{"ingester for a person", access.SubjectPerson, access.GrantRequest{Role: access.RoleIngester, Scope: src}, false},
		{"ingester without sources", access.SubjectSystemAccount, access.GrantRequest{Role: access.RoleIngester}, false},
		{"ingester with a grade", access.SubjectSystemAccount, access.GrantRequest{Role: access.RoleIngester, Scope: src, MaxGrade: access.GradeRestricted}, false},
		{"admin with members", access.SubjectPerson, access.GrantRequest{Role: access.RoleAdmin, Scope: src}, false},
		{"admin with a grade", access.SubjectPerson, access.GrantRequest{Role: access.RoleAdmin, MaxGrade: access.GradeConfidential}, true},
		{"bad member", access.SubjectPerson, access.GrantRequest{Role: access.RoleEditor, Scope: access.Scope{Members: []access.Member{{Kind: "host", ID: "x"}}}}, false},
		{"past expiry", access.SubjectPerson, access.GrantRequest{Role: access.RoleViewer, ExpiresAt: t0.Add(-time.Hour)}, false},
		{"delegate admin", access.SubjectPerson, access.GrantRequest{Role: access.RoleEditor, Delegate: &access.Delegate{GrantableRoles: []access.Role{access.RoleAdmin}}}, false},
		{"delegate viewer", access.SubjectPerson, access.GrantRequest{Role: access.RoleEditor, Delegate: &access.Delegate{GrantableRoles: []access.Role{access.RoleViewer}}}, true},
	}
	for _, c := range cases {
		_, err := access.CheckGrantRequest(c.kind, c.req, t0)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok = %v", c.name, err, c.ok)
		}
		if err != nil && kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("%s: code = %v", c.name, kernel.CodeOf(err))
		}
	}
}
