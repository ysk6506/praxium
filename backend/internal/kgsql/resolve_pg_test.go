package kgsql

import (
	"context"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// histories is the ledger of the merges of the tests: it reads the identity history of the KG in the store (the server keeps the ledger of its own, which the test of
// adapter.pgduplicates reads by a point lookup).
type histories struct {
	kgread.DuplicateBook
	r *rig
}

func (h histories) SurvivorsOf(ctx context.Context, kg graph.KGID, ids []string, at int64) (map[string]string, error) {
	snap, err := h.r.store.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadLatest})
	if err != nil {
		return nil, err
	}
	events, err := snap.IdentityEvents(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, text := range ids {
		id, err := kernel.ParseID[graph.ObjectKind](text)
		if err != nil {
			continue
		}
		if into, found := query.MergedInto(events, id); found {
			out[text] = into.String()
		}
	}
	return out, nil
}

// merge retires the first object into the second, with the event of the merge, as the application of a decision of same does.
func (r *rig) merge(gone, kept graph.ObjectID, links []graph.LinkID) {
	r.t.Helper()
	ctx := context.Background()
	app, err := graph.NewApplier(r.store, r.reg, graph.NewTestKeyProvider("res"), r.clock, kernel.NewRandomIDs(kernel.NewSeededRng(4)), graph.Options{Semantic: 1})
	if err != nil {
		r.t.Fatal(err)
	}
	lease, err := app.Acquire(ctx, r.kg.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = app.Release(ctx, lease) }()
	b := graph.Batch{RetireObjects: []graph.ObjectID{gone}, RetireLinks: links, Events: []graph.IdentityEvent{{Kind: graph.EventMerge, Retired: gone, Into: kept}}}
	if _, err := app.Apply(ctx, r.kg.ID, lease, b); err != nil {
		r.t.Fatalf("the merge: %v", err)
	}
}

// [REQ-1704] [REQ-1705]
// Over the query schema of PostgreSQL, where the old id of a merged object is no row of any view, get, batch-get, neighbors and the reachable set still answer the
// old id with the survivor, and say which id was asked; the survivor by its own id says nothing.
func TestTheOldIDOfAMergedObjectIsReadAsTheSurvivorOverTheQuerySchema(t *testing.T) {
	pgconn.TestInParallel(t) // its own database; the tests that time a wait stay alone (ADR-0247)
	r := newRig(t, 9, 500)
	ctx := context.Background()
	found, err := r.old.Find(ctx, query.FindInput{Common: query.Common{KG: graph.MainAlias, Shape: query.ShapeItems, Limit: 3}, ObjectType: "PhysicalServer"}, query.AllowAll())
	if err != nil || len(found.Data.Items) < 2 {
		t.Fatalf("servers: %v %d", err, len(found.Data.Items))
	}
	goneText, keptText := found.Data.Items[0].ObjectID, found.Data.Items[1].ObjectID
	gone, _ := kernel.ParseID[graph.ObjectKind](goneText)
	kept, _ := kernel.ParseID[graph.ObjectKind](keptText)
	var links []graph.LinkID
	near, err := r.old.Neighbors(ctx, query.NeighborsInput{Common: query.Common{KG: graph.MainAlias, Shape: query.ShapeItems}, ObjectID: goneText, MaxSteps: 1}, query.AllowAll())
	if err != nil {
		t.Fatal(err)
	}
	if len(near.Data.Items) == 0 {
		t.Fatal("the object has no link to reach by")
	}
	linkType := near.Data.Items[0].LinkType
	for _, it := range near.Data.Items {
		id, err := kernel.ParseID[graph.LinkKind](it.LinkID)
		if err != nil {
			t.Fatal(err)
		}
		links = append(links, id)
	}
	r.merge(gone, kept, links)
	svc := &kgread.Service{Registry: r.reg, Reads: r.rd, KGs: r.store, Duplicates: histories{r: r}}
	req := kgread.Request{Subject: access.Subject{ID: "ada", Roles: []access.Role{access.RoleViewer}}, Trace: "t", KG: graph.MainAlias}
	common := query.Common{KG: graph.MainAlias}
	g, p := svc.Get(ctx, req, query.GetInput{Common: common, ObjectID: goneText})
	if p != nil || g.Data.Object.ObjectID != keptText || g.Data.ResolvedFrom != goneText {
		t.Fatalf("get: %+v %+v", g.Data, p)
	}
	own, p := svc.Get(ctx, req, query.GetInput{Common: common, ObjectID: keptText})
	if p != nil || own.Data.ResolvedFrom != "" {
		t.Fatalf("get by the survivor's own id: %+v %+v", own.Data, p)
	}
	missing := "obj_" + strings.Repeat("0", 26)
	b, p := svc.BatchGet(ctx, req, query.BatchGetInput{Common: common, ObjectIDs: []string{goneText, missing, keptText}})
	if p != nil || len(b.Data.Items) != 2 || b.Data.Items[0].ResolvedFrom != goneText || b.Data.Items[1].ResolvedFrom != "" || len(b.Data.NotFound) != 1 || b.Data.NotFound[0] != missing {
		t.Fatalf("batch-get: %+v %+v", b.Data, p)
	}
	n, p := svc.Neighbors(ctx, req, query.NeighborsInput{Common: common, ObjectID: goneText, MaxSteps: 1})
	if p != nil || n.Data.Object.ObjectID != keptText || n.Data.ResolvedFrom != goneText {
		t.Fatalf("neighbors: %+v %+v", n.Data, p)
	}
	re, p := svc.Reach(ctx, req, query.ReachInput{Common: common, ObjectID: goneText, LinkTypes: []string{linkType}, Direction: "both"})
	if p != nil || re.Data.Object.ObjectID != keptText || re.Data.ResolvedFrom != goneText {
		t.Fatalf("reach: %+v %+v", re.Data, p)
	}
	if _, p := svc.Get(ctx, req, query.GetInput{Common: common, ObjectID: missing}); p == nil {
		t.Fatal("an id the history does not know is found")
	}
}
