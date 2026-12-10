package access_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// [REQ-1230] The read of a KG that no grant reaches has no triple, so Any is false: that is the one question every read of a KG asks first.
func TestAnyIsFalseForAKGNoGrantReaches(t *testing.T) {
	grants := []access.Grant{grant("g1", access.RoleViewer, access.Scope{KGs: []string{"other"}}, access.GradeOpen)}
	st := access.StandingOf(grants, []access.Role{access.RoleViewer}, t0)
	if st.Read("main").Any() {
		t.Error("a grant of another KG reads nothing of main")
	}
	if !st.Read("other").Any() {
		t.Error("a grant of the KG reads it")
	}
	if !access.StandingOf(nil, []access.Role{access.RoleViewer}, t0).Read("main").Any() {
		t.Error("a role with no grants reads every KG")
	}
}

// [REQ-1231] A grant of sources only holds in the KG (the runs and the events of its sources are of the KG) and reads no object there; a grant of
// another KG holds in no other.
func TestInKGHoldsForAGrantWhateverItCovers(t *testing.T) {
	src := access.Scope{KGs: []string{"main"}, Members: []access.Member{{Kind: access.MemberSource, ID: "src_a"}}}
	st := access.StandingOf([]access.Grant{grant("g1", access.RoleViewer, src, access.GradeOpen)}, []access.Role{access.RoleViewer}, t0)
	if !st.InKG("main") || st.Read("main").Any() {
		t.Errorf("a grant of a source holds in main and reads no object there: %v %+v", st.InKG("main"), st.Read("main"))
	}
	if st.InKG("other") {
		t.Error("it does not hold in another KG")
	}
	whole := access.StandingOf([]access.Grant{grant("g2", access.RoleViewer, access.Scope{}, access.GradeOpen)}, []access.Role{access.RoleViewer}, t0)
	if !whole.InKG("anything") {
		t.Error("a grant of the whole deployment holds in every KG")
	}
	if !access.StandingOf(nil, []access.Role{access.RoleViewer}, t0).InKG("main") {
		t.Error("a role with no grants holds everywhere")
	}
	revoked := grant("g3", access.RoleViewer, access.Scope{}, access.GradeOpen)
	revoked.RevokedAt, revoked.RevokedBy = t0.Add(-1), "root"
	if access.StandingOf([]access.Grant{revoked}, []access.Role{access.RoleViewer}, t0).InKG("main") {
		t.Error("a revoked grant holds nowhere, and the role does not fall back")
	}
}

// [REQ-1235] The grade of an object is one judgement on every path: a subject whose grants are all of one cap, or whose whole grant has the highest cap,
// is read in one grade (the query schema); one whose types have a cap above the whole grade is read object by object.
func TestUniformSaysWhetherOneGradeIsTheGradeOfEveryObject(t *testing.T) {
	read := func(gs ...access.Grant) access.ReadAccess {
		return access.StandingOf(gs, []access.Role{access.RoleViewer}, t0).Read("main")
	}
	if !read(grant("g1", access.RoleViewer, access.Scope{}, access.GradeRestricted)).Uniform() {
		t.Error("one whole grant")
	}
	if !read(grant("g1", access.RoleViewer, access.Scope{}, access.GradeConfidential),
		grant("g2", access.RoleViewer, access.Scope{Members: types("Rack")}, access.GradeOpen)).Uniform() {
		t.Error("a type below the whole grade changes no object's cap")
	}
	if read(grant("g1", access.RoleViewer, access.Scope{}, access.GradeOpen),
		grant("g2", access.RoleViewer, access.Scope{Members: types("Rack")}, access.GradeConfidential)).Uniform() {
		t.Error("a type above the whole grade is read at its own grade")
	}
	if !read(grant("g1", access.RoleViewer, access.Scope{Members: types("Rack")}, access.GradeRestricted),
		grant("g2", access.RoleViewer, access.Scope{Members: types("Site")}, access.GradeRestricted)).Uniform() {
		t.Error("types of one cap")
	}
	if read(grant("g1", access.RoleViewer, access.Scope{Members: types("Rack")}, access.GradeOpen),
		grant("g2", access.RoleViewer, access.Scope{Members: types("Site")}, access.GradeRestricted)).Uniform() {
		t.Error("types of two caps")
	}
}
