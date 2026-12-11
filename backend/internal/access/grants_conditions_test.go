package access_test

import (
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

func cond(kv ...any) access.Scope {
	c := map[string][]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		c[kv[i].(string)] = kv[i+1].([]string)
	}
	return access.Scope{Conditions: c}
}

// [REQ-165] The object conditions of a grant are checked for their size and their shape, and the roles that read nothing or everything take none.
func TestCheckGrantConditions(t *testing.T) {
	long := strings.Repeat("x", access.MaxConditionValueLength+1)
	many := make([]string, access.MaxConditionValues+1)
	for i := range many {
		many[i] = "v" + strings.Repeat("a", i%5) + string(rune('a'+i%26)) + string(rune('a'+i/26%26))
	}
	cases := []struct {
		name string
		kind access.SubjectKind
		req  access.GrantRequest
		ok   bool
	}{
		{"one key", access.SubjectPerson, access.GrantRequest{Role: access.RoleViewer, Scope: cond("org.team", []string{"a"})}, true},
		{"four keys", access.SubjectPerson, access.GrantRequest{Role: access.RoleViewer, Scope: cond("a", []string{"x"}, "b", []string{"x"}, "c", []string{"x"}, "d", []string{"x"})}, true},
		{"five keys", access.SubjectPerson, access.GrantRequest{Role: access.RoleViewer, Scope: cond("a", []string{"x"}, "b", []string{"x"}, "c", []string{"x"}, "d", []string{"x"}, "e", []string{"x"})}, false},
		{"a key with no value", access.SubjectPerson, access.GrantRequest{Role: access.RoleViewer, Scope: cond("a", []string{})}, false},
		{"an empty value", access.SubjectPerson, access.GrantRequest{Role: access.RoleViewer, Scope: cond("a", []string{""})}, false},
		{"a long value", access.SubjectPerson, access.GrantRequest{Role: access.RoleViewer, Scope: cond("a", []string{long})}, false},
		{"a control character", access.SubjectPerson, access.GrantRequest{Role: access.RoleViewer, Scope: cond("a", []string{"x\ny"})}, false},
		{"too many values", access.SubjectPerson, access.GrantRequest{Role: access.RoleViewer, Scope: cond("a", many)}, false},
		{"a key that is no name", access.SubjectPerson, access.GrantRequest{Role: access.RoleViewer, Scope: cond("A b; drop", []string{"x"})}, false},
		{"an admin is whole", access.SubjectPerson, access.GrantRequest{Role: access.RoleAdmin, Scope: cond("a", []string{"x"})}, false},
		{"an auditor is whole", access.SubjectPerson, access.GrantRequest{Role: access.RoleAuditor, Scope: cond("a", []string{"x"})}, false},
	}
	for _, c := range cases {
		_, err := access.CheckGrantRequest(c.kind, c.req, t0)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok = %v", c.name, err, c.ok)
		}
	}
	ing := access.GrantRequest{Role: access.RoleIngester, Scope: access.Scope{Members: []access.Member{{Kind: access.MemberSource, ID: "s1"}}, Conditions: map[string][]string{"a": {"x"}}}}
	if _, err := access.CheckGrantRequest(access.SubjectSystemAccount, ing, t0); err == nil {
		t.Error("an ingester reads nothing and takes no object condition")
	}
}

// [REQ-165] A grant with conditions is a triple of its own: the read of the subject is cut by it, and a triple of another grant that has none still reads whole.
func TestReadAccessCarriesTheConditions(t *testing.T) {
	g1 := grant("g1", access.RoleViewer, cond("org.team", []string{"b", "a", "a"}), access.GradeRestricted)
	st := access.StandingOf([]access.Grant{g1}, []access.Role{access.RoleViewer}, t0)
	ra := st.Read("main")
	if len(ra.Triples) != 1 || !ra.Conditioned() || ra.Whole() {
		t.Fatalf("one conditioned triple: %+v", ra)
	}
	if _, ok := ra.Grade(); ok {
		t.Error("a conditioned triple covers no object whole: there is no grade of the whole KG")
	}
	if got := ra.RowGrade(); got != access.GradeRestricted {
		t.Errorf("RowGrade = %v", got)
	}
	if got := ra.Cap(access.GradeOpen); got.RowGrade() != access.GradeOpen || !got.Conditioned() {
		t.Errorf("a cap keeps the conditions and lowers the grade: %+v", got)
	}
	g2 := grant("g2", access.RoleViewer, access.Scope{KGs: []string{"main"}}, access.GradeOpen)
	both := access.StandingOf([]access.Grant{g1, g2}, []access.Role{access.RoleViewer}, t0).Read("main")
	if !both.Whole() || !both.Conditioned() {
		t.Errorf("a grant with no condition reads whole beside one that has: %+v", both)
	}
	if got := both.RowGrade(); got != access.GradeOpen {
		t.Errorf("RowGrade is the lowest cap: %v", got)
	}
}

// [REQ-1343] The grants that name a property as an object condition are counted when they hold: a revoked or expired one is not, one that names two of the
// properties is counted once, and one that names none is not.
func TestCountNamingCondition(t *testing.T) {
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	keys := func(names ...string) access.Scope {
		s := access.Scope{Conditions: map[string][]string{}}
		for _, k := range names {
			s.Conditions[k] = []string{"v"}
		}
		return s
	}
	grants := []access.Grant{
		{ID: "g1", Scope: keys("org.a")},
		{ID: "g2", Scope: keys("org.a", "org.b")},
		{ID: "g3", Scope: keys("org.b")},
		{ID: "g4", Scope: keys("org.a"), RevokedAt: now.Add(-time.Hour)},
		{ID: "g5", Scope: keys("org.a"), ExpiresAt: now.Add(-time.Minute)},
		{ID: "g6", Scope: access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "org.a"}}}},
		{ID: "g7", Scope: keys("org.a"), ExpiresAt: now.Add(time.Hour)},
	}
	if got := access.CountNamingCondition(grants, now, []string{"org.a"}); got != 3 {
		t.Errorf("org.a: %d, want 3 (g1, g2, g7)", got)
	}
	if got := access.CountNamingCondition(grants, now, []string{"org.a", "org.b"}); got != 4 {
		t.Errorf("org.a and org.b: %d, want 4 (g2 once)", got)
	}
	if got := access.CountNamingCondition(grants, now, []string{"org.zzz"}); got != 0 {
		t.Errorf("no such property: %d", got)
	}
}
