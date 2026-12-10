package kgread_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// ADR-0213: one judgement of what a caller may see of a KG, a source, a type and an object stands in kgread (and access), and every read goes through it.

// [REQ-1230] A KG that no grant of the caller reaches is not there for the caller: every read of it, whatever the entry, answers not_found.resource and
// gives no empty answer with metadata, and the list of KGs leaves it out.
func TestAKGOutOfTheScopeOfTheCallerIsNotThere(t *testing.T) {
	w := newWorld(t)
	w.readsTheSnapshots(t)
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{KGs: []string{"other-kg"}}, access.GradeOpen)}})
	ctx := context.Background()
	req := w.req("main")
	notFound := func(what string, p *kgread.Problem) {
		t.Helper()
		if p == nil || p.Code != "not_found.resource" {
			t.Errorf("%s: %+v, want not_found.resource", what, p)
		}
	}
	_, p := w.svc.Find(ctx, req, query.FindInput{ObjectType: "Rack"})
	notFound("find", p)
	_, p = w.svc.AskFind(ctx, req, body(`{"object_type":"Rack","limit":5,"shape":"items"}`))
	notFound("ask find", p)
	_, _, p = w.svc.Versions(ctx, req)
	notFound("versions", p)
	_, p = w.svc.Diff(ctx, req, query.DiffInput{})
	notFound("diff", p)
	_, p = w.svc.Flapping(ctx, req, query.FlappingInput{Changes: 100})
	notFound("flapping", p)
	scripted := newWorld(t) // the reads of a query schema (reach) are served by the script of this world
	scripted.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{KGs: []string{"other-kg"}}, access.GradeOpen)}})
	_, p = scripted.svc.Reach(ctx, scripted.req("main"), query.ReachInput{})
	notFound("reach", p)
	_, p = w.svc.DescribeModel(ctx, req, kgread.SchemaInput{})
	notFound("schema", p)
	_, p = w.svc.ObserveScope(ctx, req)
	notFound("observe scope", p)
	notFound("check", w.svc.CheckKG(ctx, req))

	sees, p := w.svc.SeesKG(ctx, req.Subject)
	if p != nil {
		t.Fatal(p)
	}
	if sees(graph.KG{Name: "main"}) {
		t.Error("the list of KGs keeps a KG that the grants do not reach")
	}
	if !sees(graph.KG{Name: "other-kg"}) {
		t.Error("the list of KGs drops the KG that a grant reaches")
	}

	// a caller with no grant reads as before, and so does one whose grant is of the KG
	w.withGrants(book{})
	if p := w.svc.CheckKG(ctx, req); p != nil {
		t.Errorf("a caller with no grant: %+v", p)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{KGs: []string{"main"}}, access.GradeOpen)}})
	if p := w.svc.CheckKG(ctx, req); p != nil {
		t.Errorf("a grant of the KG: %+v", p)
	}
}

// [REQ-1230] [REQ-1231] A grant of sources only holds in the KG for the runs and events of it, though it reads no object: GrantedIn is the question of
// the membership, and the read of objects is another one.
func TestAGrantOfSourcesHoldsInTheKGWithoutReadingObjects(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	subject := w.req("main").Subject
	src := access.Scope{KGs: []string{"main"}, Members: []access.Member{{Kind: access.MemberSource, ID: "src_racks"}}}
	w.withGrants(book{grants: []access.Grant{viewerGrant(src, access.GradeOpen)}})
	if in, p := w.svc.GrantedIn(ctx, subject, "main"); p != nil || !in {
		t.Errorf("a grant of a source in the KG holds in it: %v %+v", in, p)
	}
	if ra, _ := w.svc.ReadAccess(ctx, subject, "main"); ra.Any() {
		t.Errorf("and yet it reads no object: %+v", ra)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{KGs: []string{"other-kg"}, Members: src.Members}, access.GradeOpen)}})
	if in, _ := w.svc.GrantedIn(ctx, subject, "main"); in {
		t.Error("a grant of another KG does not hold in this one")
	}
}

// [REQ-1234] The flapping of a caller leaves out the types that it may not read and the attributes above its grade: a state of an object it cannot see
// is not counted, and the count says how many it sees.
func TestFlappingOfACallerReadsOnlyTheTypesItMayRead(t *testing.T) {
	w := newWorld(t)
	w.readsTheSnapshots(t)
	ctx := context.Background()
	found, p := w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"PhysicalServer","shape":"items","limit":3}`))
	if p != nil || len(found.Data.Items) < 1 {
		t.Fatalf("servers: %+v", p)
	}
	id, err := kernel.ParseID[graph.ObjectKind](found.Data.Items[0].ObjectID)
	if err != nil {
		t.Fatal(err)
	}
	var lines []graph.LightChange
	for n, m := range []string{"on", "off", "on", "off", "on"} {
		lines = append(lines, graph.LightChange{Seq: int64(n + 1), Object: id, AttrNo: graph.AttrServerPower, ValueMark: m})
	}
	w.svc.KGs = flapStore{w.svc.KGs.(*graph.ScratchStore), lines}
	in := query.FlappingInput{Changes: 100000, MinFlips: 2}

	if res, p := w.svc.Flapping(ctx, w.req("main"), in); p != nil || res.Data.Flapping != 1 {
		t.Fatalf("a caller of the whole KG sees the state flap: %+v %+v", p, res.Data)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}, access.GradeOpen)}})
	res, p := w.svc.Flapping(ctx, w.req("main"), in)
	if p != nil {
		t.Fatal(p)
	}
	if res.Data.Flapping != 0 || len(res.Data.Groups) != 0 {
		t.Errorf("a caller of racks only sees no flap of a server: %+v", res.Data)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "PhysicalServer"}}}, access.GradeOpen)}})
	if res, p = w.svc.Flapping(ctx, w.req("main"), in); p != nil || res.Data.Flapping != 1 {
		t.Errorf("a caller of servers sees it: %+v %+v", p, res.Data)
	}
}

// [REQ-1237] The budget of objects an account may read in an hour is one count for every entry: Budget refuses with the wait of the window once the reads
// of the hour have used it, it takes no slot of the concurrency or of the minute, and a nil set of limits is no limit.
func TestTheHourlyBudgetOfObjectsIsOneCountForEveryEntry(t *testing.T) {
	clock := kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	l := kgread.NewAccountLimits(kgread.LimitSettings{Concurrent: 1, PerMinute: 1, ObjectsPerHour: 10}, clock)
	if p := l.Budget("ada"); p != nil {
		t.Fatalf("a fresh account: %+v", p)
	}
	l.Read("ada", 10)
	p := l.Budget("ada")
	if p == nil || p.Code != "rate_limited.compute_budget" || p.RetryAfter < 1 {
		t.Fatalf("the budget is used: %+v", p)
	}
	if p := l.Budget("bob"); p != nil {
		t.Errorf("another account: %+v", p)
	}
	clock.Advance(time.Hour + time.Second)
	if p := l.Budget("ada"); p != nil {
		t.Errorf("the window has passed: %+v", p)
	}
	// Budget is no call: the one slot and the one request of the minute are still there
	if rel, p := l.Enter("ada"); p != nil {
		t.Errorf("Budget used a slot: %+v", p)
	} else {
		rel()
	}
	var none *kgread.AccountLimits
	if p := none.Budget("ada"); p != nil {
		t.Errorf("no limits: %+v", p)
	}
}

// [REQ-1235] kg_schema and the schema route describe the model for the grade of the caller: a property above the grade is left out (and counted as hidden),
// a caller of a higher grade reads it, as it reads the value in the reads.
func TestTheSchemaIsDescribedForTheGradeOfTheCaller(t *testing.T) {
	w := newWorld(t)
	defs := w.fx.Reg.Definitions().Clone()
	restrict := func(props []model.Property) {
		for i := range props {
			if props[i].AttrNo == graph.AttrServerModel {
				props[i].Sensitivity = model.SensitivityRestricted
			}
		}
	}
	for i := range defs.ObjectTypes {
		restrict(defs.ObjectTypes[i].Properties)
	}
	for i := range defs.Traits {
		restrict(defs.Traits[i].Properties)
	}
	reg, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	w.svc.Registry = reg
	ctx := context.Background()
	has := func(d *kgread.SchemaDetail, name string) bool {
		for _, p := range d.Properties {
			if p.Name == name {
				return true
			}
		}
		return false
	}
	describe := func(grade access.Grade) *kgread.SchemaDetail {
		w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{}, grade)}})
		res, p := w.svc.DescribeModel(ctx, w.req("main"), kgread.SchemaInput{Name: "PhysicalServer"})
		if p != nil || res.Data.Detail == nil {
			t.Fatalf("%s: %+v %+v", grade, p, res.Data.Detail)
		}
		return res.Data.Detail
	}
	open, restricted := describe(access.GradeOpen), describe(access.GradeRestricted)
	if has(open, "model") || open.HiddenProperties == 0 {
		t.Errorf("a caller of the open grade reads a restricted property: %+v", open)
	}
	if !has(restricted, "model") || restricted.HiddenProperties != 0 {
		t.Errorf("a caller of the restricted grade does not: %+v", restricted)
	}
}
