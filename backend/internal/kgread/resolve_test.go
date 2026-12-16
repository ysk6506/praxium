package kgread_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// idReader is a reader that knows the objects of a set of ids and has no old ids: the ids of any other object are not found, as the statements over the query
// schema answer them. It has no read of many objects, so batch-get asks it for each id.
type idReader struct {
	*scripted
	known map[string]bool
}

func (r *idReader) Get(ctx context.Context, who kgread.Who, in query.GetInput) (query.Answer[query.GetData], error) {
	if !r.known[in.ObjectID] {
		return query.Answer[query.GetData]{}, kernel.Errorf(query.CodeObjectNotFound, "no object")
	}
	return query.Answer[query.GetData]{Meta: answerOf(query.ResultComplete{Total: 1, Returned: 1}),
		Data: query.GetData{Object: query.ObjectRef{ObjectID: in.ObjectID, ObjectType: "Rack"}}}, nil
}

func (r *idReader) Neighbors(ctx context.Context, who kgread.Who, in query.NeighborsInput) (query.Answer[query.NeighborsData], error) {
	if !r.known[in.ObjectID] {
		return query.Answer[query.NeighborsData]{}, kernel.Errorf(query.CodeObjectNotFound, "no object")
	}
	return r.scripted.Neighbors(ctx, who, in)
}

func (r *idReader) Reach(ctx context.Context, who kgread.Who, in query.ReachInput) (query.Answer[query.ReachData], error) {
	if !r.known[in.ObjectID] {
		return query.Answer[query.ReachData]{}, kernel.Errorf(query.CodeObjectNotFound, "no object")
	}
	return r.scripted.Reach(ctx, who, in)
}

// idBatchReader is idReader with the read of many objects in one call, as the reader over the query schema has.
type idBatchReader struct {
	*idReader
	calls []query.BatchGetInput
}

func (r *idBatchReader) BatchGet(ctx context.Context, who kgread.Who, in query.BatchGetInput) (query.Answer[query.BatchGetData], error) {
	r.calls = append(r.calls, in)
	out := query.Answer[query.BatchGetData]{Meta: answerOf(query.ResultComplete{}), Data: query.BatchGetData{Items: []query.GetData{}, NotFound: []string{}}}
	for _, id := range in.ObjectIDs {
		if r.known[id] {
			out.Data.Items = append(out.Data.Items, query.GetData{Object: query.ObjectRef{ObjectID: id, ObjectType: "Rack"}})
		} else {
			out.Data.NotFound = append(out.Data.NotFound, id)
		}
	}
	return out, nil
}

// historyBook is the candidates store of the tests with the ledger of the merges of the KG, made from an identity history: what a merge of the ledger is to the server
// (a merge counts from its change number and stops counting at the split of it).
type historyBook struct {
	*duplicates.MemStore
	events []graph.IdentityEvent
}

func (b historyBook) SurvivorsOf(_ context.Context, _ graph.KGID, ids []string, at int64) (map[string]string, error) {
	var seen []graph.IdentityEvent
	for _, ev := range b.events {
		if at <= 0 || ev.Seq <= at {
			seen = append(seen, ev)
		}
	}
	out := map[string]string{}
	for _, text := range ids {
		id, err := kernel.ParseID[graph.ObjectKind](text)
		if err != nil {
			continue
		}
		if into, found := query.MergedInto(seen, id); found {
			out[text] = into.String()
		}
	}
	return out, nil
}

func objID(c string) graph.ObjectID {
	id, err := kernel.ParseID[graph.ObjectKind]("obj_" + strings.Repeat(c, 26))
	if err != nil {
		panic(err)
	}
	return id
}

// resolveWorld has a survivor (known to the reader), the old id of an object merged into it, one that was merged into an object the caller reads no more than
// it reads the survivor of the other (hidden), and an id the history knows nothing of.
type resolveWorld struct {
	*world
	survivor, old, hiddenSurvivor, hiddenOld, unknown string
}

func newResolveWorld(t *testing.T, batch bool) (*resolveWorld, *idBatchReader) {
	t.Helper()
	w := newWorld(t)
	rw := &resolveWorld{world: w, survivor: objID("b").String(), old: objID("c").String(), hiddenSurvivor: objID("d").String(), hiddenOld: objID("e").String(), unknown: objID("f").String()}
	ir := &idReader{scripted: w.reads, known: map[string]bool{rw.survivor: true}}
	br := &idBatchReader{idReader: ir}
	if batch {
		w.svc.Reads = br
	} else {
		w.svc.Reads = ir
	}
	w.svc.Duplicates = historyBook{MemStore: duplicates.NewMemStore(), events: []graph.IdentityEvent{
		{Kind: graph.EventMerge, Seq: 5, Retired: objID("c"), Into: objID("b")},
		{Kind: graph.EventMerge, Seq: 6, Retired: objID("e"), Into: objID("d")},
	}}
	return rw, br
}

// [REQ-1704] [REQ-1705]
// get, neighbors and the reachable set answer the old id of a merged object with the survivor and say which id was asked; the survivor by its own id says nothing,
// and an id the history does not know, or whose survivor the caller may not read, is not found by the id that was asked.
func TestEveryReadByTheOldIDOfAMergedObjectAnswersWithTheSurvivor(t *testing.T) {
	rw, _ := newResolveWorld(t, false)
	ctx := context.Background()
	g, p := rw.svc.Get(ctx, rw.req("main"), query.GetInput{Common: query.Common{KG: "main"}, ObjectID: rw.old})
	if p != nil || g.Data.Object.ObjectID != rw.survivor || g.Data.ResolvedFrom != rw.old {
		t.Fatalf("get: %+v %+v", g.Data, p)
	}
	n, p := rw.svc.Neighbors(ctx, rw.req("main"), query.NeighborsInput{Common: query.Common{KG: "main"}, ObjectID: rw.old})
	if p != nil || n.Data.Object.ObjectID != rw.survivor || n.Data.ResolvedFrom != rw.old {
		t.Fatalf("neighbors: %+v %+v", n.Data, p)
	}
	reach := rw.req("main")
	re, p := rw.svc.Reach(ctx, reach, query.ReachInput{Common: query.Common{KG: "main"}, ObjectID: rw.old, LinkTypes: []string{"CONTAINS"}})
	if p != nil && p.Code != "permission.not_in_scope" {
		t.Fatalf("reach: %+v", p)
	}
	if p == nil && (re.Data.Object.ObjectID != rw.survivor || re.Data.ResolvedFrom != rw.old) {
		t.Fatalf("reach: %+v", re.Data)
	}
	own, p := rw.svc.Get(ctx, rw.req("main"), query.GetInput{Common: query.Common{KG: "main"}, ObjectID: rw.survivor})
	if p != nil || own.Data.ResolvedFrom != "" {
		t.Fatalf("the survivor by its own id: %+v %+v", own.Data, p)
	}
	for _, id := range []string{rw.unknown, rw.hiddenOld} {
		req := rw.req("main")
		req.Object = id
		if _, p := rw.svc.Get(ctx, req, query.GetInput{Common: query.Common{KG: "main"}, ObjectID: id}); p == nil || p.Code != "not_found.resource" || p.Params["id"] != id {
			t.Fatalf("%s is not found by the id that was asked: %+v", id, p)
		}
		if _, p := rw.svc.Neighbors(ctx, req, query.NeighborsInput{Common: query.Common{KG: "main"}, ObjectID: id}); p == nil {
			t.Fatalf("neighbors found %s", id)
		}
	}
}

// [REQ-1704] [REQ-1705]
// batch-get gives an item for each id asked in the order asked, the item of an old id is the survivor's and says so, and the ids whose survivor is hidden or that are
// none stay in not_found. It is the same over a reader that reads many objects in one call and over one that is asked for each id, and the survivors are read at
// the change number of the first answer.
func TestBatchGetByTheOldIDsOfMergedObjectsAnswersWithTheSurvivors(t *testing.T) {
	for _, batch := range []bool{true, false} {
		rw, br := newResolveWorld(t, batch)
		ans, p := rw.svc.AskBatchGet(context.Background(), rw.req("main"),
			body(`{"object_ids":["`+rw.old+`","`+rw.unknown+`","`+rw.survivor+`","`+rw.hiddenOld+`"],"include":["attributes"]}`))
		if p != nil {
			t.Fatalf("batch %v: %+v", batch, p)
		}
		items := ans.Data.Items
		if len(items) != 2 || items[0].Object.ObjectID != rw.survivor || items[0].ResolvedFrom != rw.old || items[1].Object.ObjectID != rw.survivor || items[1].ResolvedFrom != "" {
			t.Fatalf("batch %v: the items are asked in order, the old id says so: %+v", batch, items)
		}
		if got := strings.Join(ans.Data.NotFound, ","); got != rw.unknown+","+rw.hiddenOld {
			t.Fatalf("batch %v: not found %s", batch, got)
		}
		if ans.Count != 2 || len(ans.Reads) == 0 {
			t.Fatalf("batch %v: both items count as read: %d %v", batch, ans.Count, ans.Reads)
		}
		if batch {
			if len(br.calls) != 2 || br.calls[1].ChangeSeq == nil || *br.calls[1].ChangeSeq != 9 || len(br.calls[1].ObjectIDs) != 2 {
				t.Fatalf("the survivors are read once, at the change number of the first answer: %+v", br.calls)
			}
		}
	}
}

// [REQ-1704] [REQ-1705]
// An old id is followed through merges one after another, a split gives the old id back to its own object (the reader finds it, nothing is looked up), and a merge
// that came after the change number a read is pinned to is not known to that read.
func TestAnOldIDIsFollowedThroughMergesAndByTheChangeNumberOfTheRead(t *testing.T) {
	rw, _ := newResolveWorld(t, false)
	ctx := context.Background()
	chain := objID("a").String()
	rw.svc.Duplicates = historyBook{MemStore: duplicates.NewMemStore(), events: []graph.IdentityEvent{
		{Kind: graph.EventMerge, Seq: 3, Retired: objID("a"), Into: objID("c")},
		{Kind: graph.EventMerge, Seq: 5, Retired: objID("c"), Into: objID("b")},
	}}
	g, p := rw.svc.Get(ctx, rw.req("main"), query.GetInput{Common: query.Common{KG: "main"}, ObjectID: chain})
	if p != nil || g.Data.Object.ObjectID != rw.survivor || g.Data.ResolvedFrom != chain {
		t.Fatalf("two merges: %+v %+v", g.Data, p)
	}
	before := int64(4)
	if _, p := rw.svc.Get(ctx, rw.req("main"), query.GetInput{Common: query.Common{KG: "main", ChangeSeq: &before}, ObjectID: chain}); p == nil {
		t.Fatal("at change 4 the id stands for the object of the first merge, which the reader does not know; the second merge is not known yet")
	}
	early := int64(2)
	if _, p := rw.svc.Get(ctx, rw.req("main"), query.GetInput{Common: query.Common{KG: "main", ChangeSeq: &early}, ObjectID: chain}); p == nil {
		t.Fatal("a read at change 2 knows no merge")
	}
	rw.svc.Duplicates = historyBook{MemStore: duplicates.NewMemStore(), events: []graph.IdentityEvent{
		{Kind: graph.EventMerge, Seq: 5, Retired: objID("c"), Into: objID("b")},
		{Kind: graph.EventSplit, Seq: 8, Retired: objID("c"), Into: objID("b")},
	}}
	if _, p := rw.svc.Get(ctx, rw.req("main"), query.GetInput{Common: query.Common{KG: "main"}, ObjectID: rw.old}); p == nil {
		t.Fatal("a split ended the merge: the id is its own object's again, which this reader does not know")
	}
}

// [REQ-1704]
// A server that keeps no identity history, and a read of a sealed version, resolve nothing: the id is not found as it was.
func TestWithoutAHistoryOrByAVersionAnOldIDIsNotFound(t *testing.T) {
	rw, _ := newResolveWorld(t, false)
	ctx := context.Background()
	if _, p := rw.svc.Get(ctx, rw.req("main"), query.GetInput{Common: query.Common{KG: "main", KGVersionID: "kgv_1"}, ObjectID: rw.old}); p == nil {
		t.Fatal("a sealed version has no change number to cut the history at")
	}
	rw.svc.Duplicates = nil
	if _, p := rw.svc.Get(ctx, rw.req("main"), query.GetInput{Common: query.Common{KG: "main"}, ObjectID: rw.old}); p == nil {
		t.Fatal("a server without a history resolves nothing")
	}
}
