package kgread_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// duplicateWorld is a world with candidates: one between two servers, and one between a server and a rack (a pair no scan makes, which stands for a pair where
// the caller reads one object and not the other).
func duplicateWorld(t *testing.T) (*world, *duplicates.MemStore, string, string) {
	t.Helper()
	w := newWorld(t)
	w.svc.Reads = nil
	w.withSnapshots(t)
	kg, err := w.store.GetKG(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	mem := duplicates.NewMemStore()
	w.svc.Duplicates = mem
	server, _ := w.fx.Reg.ObjectTypeByName("PhysicalServer")
	mk := func(a, b graph.ObjectID, score float64) duplicates.Candidate {
		if a.String() > b.String() {
			a, b = b, a
		}
		return duplicates.Candidate{ID: duplicates.CandidateID(server.ID.String(), a, b), Type: server.ID.String(), A: a, B: b, Verdict: model.VerdictPossiblySame,
			Score: score, Evidence: []duplicates.Evidence{{Name: "management_address", ValueHash: "h1"}}, State: duplicates.StateOpen, FirstSeq: 1, LastSeq: 1}
	}
	two := mk(w.fx.ServerID("SN-000000"), w.fx.ServerID("SN-000001"), 0.9)
	mixed := mk(w.fx.ServerID("SN-000002"), w.fx.RackID(w.fx.SiteID("S00"), "R00"), 0.5)
	for _, c := range []duplicates.Candidate{two, mixed} {
		if err := mem.Upsert(context.Background(), kg.ID, c); err != nil {
			t.Fatal(err)
		}
	}
	return w, mem, two.ID, mixed.ID
}

// [REQ-1702]
// A caller who reads the whole KG sees every candidate and the count of them; one who reads the servers only sees the pair of servers, and a pair with a rack is
// not in its list, not in its count and not found by its id.
func TestACandidateIsSeenByACallerWhoReadsBothOfItsObjects(t *testing.T) {
	w, _, two, mixed := duplicateWorld(t)
	ctx := context.Background()
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{}, access.GradeOpen)}})
	all, p := w.svc.DuplicateList(ctx, w.req("main"), kgread.DuplicateListInput{Limit: 10})
	if p != nil || len(all.Data.Items) != 2 || all.Data.Total != 2 || all.Data.TotalRelation != "eq" || all.Data.Items[0].Candidate.ID != two {
		t.Fatalf("the whole read sees both, the likeliest first: %+v %+v", all.Data, p)
	}
	if it := all.Data.Items[0]; it.TypeName != "PhysicalServer" || it.Objects[0] == nil || it.Objects[1] == nil {
		t.Fatalf("the item has the name of the type and the objects: %+v", it)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "PhysicalServer"}}}, access.GradeOpen)}})
	some, p := w.svc.DuplicateList(ctx, w.req("main"), kgread.DuplicateListInput{Limit: 10})
	if p != nil || len(some.Data.Items) != 1 || some.Data.Items[0].Candidate.ID != two || some.Data.Total != 1 || some.Data.TotalRelation != "eq" {
		t.Fatalf("a caller who reads the servers sees the pair of servers alone: %+v %+v", some.Data, p)
	}
	if _, p := w.svc.DuplicateGet(ctx, w.req("main"), mixed); p == nil || p.Code != "not_found.resource" {
		t.Fatalf("a pair with an object the caller cannot read is not found: %+v", p)
	}
	one, p := w.svc.DuplicateGet(ctx, w.req("main"), two)
	if p != nil || one.Data.Objects[0] == nil || len(one.Data.Objects[0].Attributes) == 0 {
		t.Fatalf("one candidate has its objects with their attributes: %+v %+v", one.Data, p)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Site"}}}, access.GradeOpen)}})
	none, p := w.svc.DuplicateList(ctx, w.req("main"), kgread.DuplicateListInput{Limit: 10})
	if p != nil || len(none.Data.Items) != 0 || none.Data.Total != 0 || none.Data.Next != nil {
		t.Fatalf("a caller who reads no server sees no candidate and no count of them: %+v %+v", none.Data, p)
	}
}

// [REQ-1702]
// A page goes on from where it ended, by the score and the id, and the filters by type, verdict and object cut the list.
func TestTheListOfCandidatesGoesOnFromWhereAPageEnded(t *testing.T) {
	w, _, two, mixed := duplicateWorld(t)
	ctx := context.Background()
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{}, access.GradeOpen)}})
	first, p := w.svc.DuplicateList(ctx, w.req("main"), kgread.DuplicateListInput{Limit: 1})
	if p != nil || len(first.Data.Items) != 1 || first.Data.Next == nil || first.Data.Total != 2 {
		t.Fatalf("first page %+v %+v", first.Data, p)
	}
	next, p := w.svc.DuplicateList(ctx, w.req("main"), kgread.DuplicateListInput{Limit: 1, AfterID: first.Data.Next.ID, AfterScore: &first.Data.Next.Score})
	if p != nil || len(next.Data.Items) != 1 || next.Data.Items[0].Candidate.ID != mixed || next.Data.Next != nil {
		t.Fatalf("second page %+v %+v", next.Data, p)
	}
	for in, want := range map[kgread.DuplicateListInput]int{
		{ObjectType: "PhysicalServer", Limit: 10}:   2,
		{ObjectType: "Rack", Limit: 10}:             0,
		{MinScore: 0.8, Limit: 10}:                  1,
		{State: duplicates.StateStale, Limit: 10}:   0,
		{Evidence: "management_address", Limit: 10}: 2,
	} {
		got, p := w.svc.DuplicateList(ctx, w.req("main"), in)
		if p != nil || len(got.Data.Items) != want {
			t.Fatalf("filter %+v: %d candidates, want %d (%+v)", in, len(got.Data.Items), want, p)
		}
	}
	if _, p := w.svc.DuplicateList(ctx, w.req("main"), kgread.DuplicateListInput{ObjectType: "Nope"}); p == nil || p.Code != "invalid_input.field" {
		t.Fatalf("an unknown type is refused: %+v", p)
	}
	if _, p := w.svc.DuplicateGet(ctx, w.req("main"), "dc-none"); p == nil || p.Code != "not_found.resource" {
		t.Fatalf("a candidate that is not there: %+v", p)
	}
	_ = two
}

// [REQ-1702]
// The scan state tells a caller who reads the whole KG what the scan found, and the others only how far it is.
func TestTheStateOfTheScanIsToldByTheScopeOfTheCaller(t *testing.T) {
	w, mem, _, _ := duplicateWorld(t)
	ctx := context.Background()
	kg, _ := w.store.GetKG(ctx, "main")
	if err := mem.SetState(ctx, kg.ID, duplicates.ScanState{Watermark: 1, Passes: 4, Shared: 3, CapReached: []string{"ot.x"}}); err != nil {
		t.Fatal(err)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{}, access.GradeOpen)}})
	whole, p := w.svc.DuplicateScan(ctx, w.req("main"))
	if p != nil || !whole.Data.Detail || whole.Data.State.Shared != 3 || len(whole.Data.CapReached) != 1 || whole.Data.Passes != 4 {
		t.Fatalf("whole %+v %+v", whole.Data, p)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}, access.GradeOpen)}})
	cut, p := w.svc.DuplicateScan(ctx, w.req("main"))
	if p != nil || cut.Data.Detail || cut.Data.State.Shared != 0 || len(cut.Data.CapReached) != 0 || cut.Data.Passes != 4 {
		t.Fatalf("cut %+v %+v", cut.Data, p)
	}
	if p := w.svc.DuplicateRescan(ctx, w.req("main"), "Rack"); p != nil {
		t.Fatalf("rescan: %+v", p)
	}
	if st, _ := mem.State(ctx, kg.ID); len(st.Rescans) != 1 {
		t.Fatalf("the rescan was not asked: %+v", st)
	}
	if p := w.svc.DuplicateRescan(ctx, w.req("main"), "Nope"); p == nil {
		t.Fatal("an unknown type is refused")
	}
	w.svc.Duplicates = nil
	if _, p := w.svc.DuplicateScan(ctx, w.req("main")); p == nil || p.Code != "server.unavailable" {
		t.Fatalf("a server that keeps no candidates: %+v", p)
	}
}

// [REQ-1708]
// The objects a trial overlaps are read as the caller reads them: a caller who reads the servers only gets the server with its name now, and the rack, an object that is
// not in the KG and a malformed id are all left out the same way.
func TestTheObjectsOfAnOverlapAreReadAsTheCallerReadsThem(t *testing.T) {
	w, _, _, _ := duplicateWorld(t)
	ctx := context.Background()
	server, rack := w.fx.ServerID("SN-000001").String(), w.fx.RackID(w.fx.SiteID("S00"), "R00").String()
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{}, access.GradeOpen)}})
	all, p := w.svc.ReadableObjects(ctx, w.req("main"), []string{server, rack})
	if p != nil || len(all) != 2 || all[server] == "" || all[rack] == "" {
		t.Fatalf("a caller who reads the whole KG: %v %+v", all, p)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "PhysicalServer"}}}, access.GradeOpen)}})
	some, p := w.svc.ReadableObjects(ctx, w.req("main"), []string{server, rack, "obj_00000000000000000000000000000000"})
	if p != nil || len(some) != 1 || some[server] != all[server] {
		t.Fatalf("a caller who reads the servers only: %v %+v", some, p)
	}
}

// [REQ-1707]
// A merge is approved by one who reads both objects of the pair: one who reads the servers alone is refused for the pair with a rack, and the refusal never says which of the two
// it could not read; the type whose rows are cut by scope keys is refused for the scope that would widen.
func TestAnApproverOfAMergeReadsBothObjectsOfThePair(t *testing.T) {
	w, _, two, mixed := duplicateWorld(t)
	ctx := context.Background()
	pairOf := func(id string) []string {
		got, p := w.svc.DuplicateGet(ctx, w.req("main"), id)
		if p != nil {
			t.Fatalf("%s: %+v", id, p)
		}
		return []string{got.Data.Candidate.A.String(), got.Data.Candidate.B.String()}
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{}, access.GradeOpen)}})
	servers, rackPair := pairOf(two), pairOf(mixed)
	if why, p := w.svc.DuplicateApprovalGate(ctx, w.req("main"), "PhysicalServer", servers); p != nil || why != "" {
		t.Fatalf("an approver of the whole KG: %q %+v", why, p)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "PhysicalServer"}}}, access.GradeOpen)}})
	if why, p := w.svc.DuplicateApprovalGate(ctx, w.req("main"), "PhysicalServer", servers); p != nil || why != "" {
		t.Fatalf("an approver who reads both servers: %q %+v", why, p)
	}
	why, p := w.svc.DuplicateApprovalGate(ctx, w.req("main"), "PhysicalServer", rackPair)
	if p != nil || why != kgread.BlockerCannotReadBoth {
		t.Fatalf("an approver who reads one object of the pair: %q %+v", why, p)
	}
	if why, _ := w.svc.DuplicateApprovalGate(ctx, w.req("main"), "PhysicalServer", servers[:1]); why != kgread.BlockerCannotReadBoth {
		t.Fatalf("a pair that is not two objects: %q", why)
	}
	// a type whose rows are cut by a scope key: what an approver who reads one side of the pair cannot read is the scope that would widen
	w.svc.Registry = scopedRegistry(t, w)
	if why, _ := w.svc.DuplicateApprovalGate(ctx, w.req("main"), "Rack", rackPair); why != kgread.BlockerScopeWidens {
		t.Fatalf("a type with a scope key: %q", why)
	}
}
