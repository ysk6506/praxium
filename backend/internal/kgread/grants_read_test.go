package kgread_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The reads of a KG take what the caller may read from the grants (ADR-0194 6): the types a grant covers and the highest grade it lets through. A caller whose
// role has no grant reads as it did before there were grants.

type book struct {
	grants []access.Grant
	err    error
}

func (b book) GrantsOf(_ context.Context, id string) ([]access.Grant, error) {
	if b.err != nil {
		return nil, b.err
	}
	var out []access.Grant
	for _, g := range b.grants {
		if g.SubjectID == id {
			out = append(out, g)
		}
	}
	return out, nil
}

var grantsNow = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

func viewerGrant(scope access.Scope, grade access.Grade) access.Grant {
	return access.Grant{ID: "g-1", SubjectID: "ada", SubjectKind: access.SubjectPerson, Role: access.RoleViewer, Scope: scope, MaxGrade: grade,
		GrantedBy: "root", GrantedAt: grantsNow.Add(-time.Hour)}
}

// withSnapshots gives the service the engine of the snapshots, which reads for a caller whose grants cover some types only.
func (w *world) withSnapshots(t *testing.T) {
	t.Helper()
	engine, err := query.New(w.store, w.fx.Reg, w.clock)
	if err != nil {
		t.Fatal(err)
	}
	w.svc.Queries = engine
}

func (w *world) withGrants(b access.GrantBook) {
	w.svc.Grants = b
	w.svc.Now = func() time.Time { return grantsNow }
}

// [REQ-161] [REQ-162] A caller that has no grant reads as it did: every type, at open.
func TestNoGrantsMeansTheDefaultRead(t *testing.T) {
	w := newWorld(t)
	w.withGrants(book{})
	ans, p := w.svc.AskFind(context.Background(), w.req("main"), body(`{"object_type":"Rack","limit":5,"shape":"items"}`))
	if p != nil || len(ans.Data.Items) == 0 {
		t.Fatalf("a caller with no grant reads racks: %+v %+v", p, ans.Data.Items)
	}
	ra, p := w.svc.ReadAccess(context.Background(), w.req("main").Subject, "main")
	if p != nil || !ra.Whole() {
		t.Fatalf("the default read is the whole scope: %+v %+v", ra, p)
	}
}

// [REQ-161] [REQ-162] [REQ-234] A grant that names a type lets the caller read that type and no other.
func TestAGrantOfATypeReadsThatTypeOnly(t *testing.T) {
	w := newWorld(t)
	w.withSnapshots(t)
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}, access.GradeOpen)}})
	ctx := context.Background()
	ans, p := w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"Rack","limit":5,"shape":"items"}`))
	if p != nil || len(ans.Data.Items) == 0 {
		t.Fatalf("the granted type is read: %+v %+v", p, ans.Data.Items)
	}
	ans, p = w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"Site","limit":5,"shape":"items"}`))
	if p == nil && len(ans.Data.Items) != 0 {
		t.Fatalf("a type that no grant covers is not read: %+v", ans.Data.Items)
	}
	if _, ok, _ := w.svc.QueryGrade(ctx, w.req("main").Subject, "main"); ok {
		t.Error("a caller that reads one type only runs no query: a query has no type to cut by")
	}
}

// [REQ-161] A grant that is revoked or past its end gives nothing, and the role does not fall back to the default: it was put under grants.
func TestARevokedGrantReadsNothing(t *testing.T) {
	w := newWorld(t)
	g := viewerGrant(access.Scope{}, access.GradeOpen)
	g.RevokedAt, g.RevokedBy = grantsNow.Add(-time.Minute), "root"
	w.withGrants(book{grants: []access.Grant{g}})
	ra, p := w.svc.ReadAccess(context.Background(), w.req("main").Subject, "main")
	if p != nil || len(ra.Triples) != 0 {
		t.Fatalf("a revoked grant reads nothing: %+v %+v", ra, p)
	}
	ans, p := w.svc.AskFind(context.Background(), w.req("main"), body(`{"object_type":"Rack","limit":5,"shape":"items"}`))
	if p == nil && len(ans.Data.Items) != 0 {
		t.Fatalf("nothing is read: %+v", ans.Data.Items)
	}
	g.RevokedAt = time.Time{}
	g.ExpiresAt = grantsNow.Add(-time.Second)
	w.withGrants(book{grants: []access.Grant{g}})
	if ra, _ = w.svc.ReadAccess(context.Background(), w.req("main").Subject, "main"); len(ra.Triples) != 0 {
		t.Fatalf("an expired grant reads nothing: %+v", ra)
	}
}

// [REQ-502] [REQ-235] The grade of a grant is the highest the caller reads, and the cap of an interface lowers it further.
func TestTheGradeIsTheGrantsAndTheCapLowersIt(t *testing.T) {
	w := newWorld(t)
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{}, access.GradeConfidential)}})
	ctx := context.Background()
	subject := w.req("main").Subject
	grade, ok, p := w.svc.QueryGrade(ctx, subject, "main")
	if p != nil || !ok || grade != "confidential" {
		t.Fatalf("the grant gives its grade: %q %v %+v", grade, ok, p)
	}
	capped := w.svc.Capped(access.GradeRestricted)
	if grade, ok, _ = capped.QueryGrade(ctx, subject, "main"); !ok || grade != "restricted" {
		t.Fatalf("the cap lowers it: %q %v", grade, ok)
	}
	if grade, _, _ = capped.Capped(access.GradeConfidential).QueryGrade(ctx, subject, "main"); grade != "restricted" {
		t.Fatalf("a cap is never raised again: %q", grade)
	}
	if grade, _, _ = w.svc.Capped(access.GradeOpen).QueryGrade(ctx, subject, "main"); grade != "open" {
		t.Fatalf("the lowest cap: %q", grade)
	}
}

// [REQ-161] A grant of another KG gives nothing in this one, and a grant of this KG does.
func TestAGrantOfAKGReadsThatKG(t *testing.T) {
	w := newWorld(t)
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{KGs: []string{"other-kg"}}, access.GradeOpen)}})
	ra, _ := w.svc.ReadAccess(context.Background(), w.req("main").Subject, "main")
	if len(ra.Triples) != 0 {
		t.Fatalf("a grant of another KG: %+v", ra)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{KGs: []string{"main-kg"}}, access.GradeOpen)}})
	if ra, _ = w.svc.ReadAccess(context.Background(), w.req("main").Subject, "main"); len(ra.Triples) != 1 {
		t.Fatalf("a grant of the KG by its name: %+v", ra)
	}
}

// [REQ-161] When the grants cannot be read nobody reads: the answer is server.unavailable, and no read falls back to the default.
func TestUnreadableGrantsReadNothing(t *testing.T) {
	w := newWorld(t)
	w.withGrants(book{err: errors.New("store down")})
	_, p := w.svc.AskFind(context.Background(), w.req("main"), body(`{"object_type":"Rack","limit":5,"shape":"items"}`))
	if p == nil || p.Code != "server.unavailable" {
		t.Fatalf("problem %+v", p)
	}
	if _, _, p = w.svc.QueryGrade(context.Background(), w.req("main").Subject, "main"); p == nil || p.Code != "server.unavailable" {
		t.Fatalf("the grade of a query too: %+v", p)
	}
}

// [REQ-161] [REQ-589] [REQ-140]
// The reader over the query schema runs in the grade a caller's grants give, for a caller who reads every type; a caller whose grants cover some types only
// is read for by the engine of the snapshots, which cuts by type, and is refused the reachable set, which only the executor makes (a query schema has no type
// to cut by).
func TestTheReaderOfTheQuerySchemaIsGivenTheGradeOfTheGrantsAndAScopedCallerIsReadForBySnapshots(t *testing.T) {
	w := newWorld(t)
	w.withSnapshots(t)
	ctx := context.Background()
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{}, access.GradeConfidential)}})
	if _, p := w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"Rack","limit":2}`)); p != nil {
		t.Fatalf("a whole read: %+v", p)
	}
	if len(w.reads.who) != 1 || w.reads.who[0].Grade != "confidential" || w.reads.who[0].Filter != nil || w.reads.who[0].Account != "ada" {
		t.Fatalf("what the reader was told of the caller: %+v", w.reads.who)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}, access.GradeOpen)}})
	if _, p := w.svc.AskReach(ctx, w.req("main"), body(`{"object_id":"`+w.rackID()+`","link_types":["LOCATED_IN"]}`)); p == nil || p.Code != "permission.not_in_scope" {
		t.Fatalf("the reachable set of a scoped caller: %+v", p)
	}
	if len(w.reads.who) != 1 {
		t.Errorf("the reader of the query schema read for a scoped caller: %+v", w.reads.who)
	}
}
