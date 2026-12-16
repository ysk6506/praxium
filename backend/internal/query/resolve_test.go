package query

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// mergedPair makes two servers and merges the first into the second, as the application of a decision of same does.
func (r *rig) mergedPair() (gone, kept graph.ObjectID) {
	r.t.Helper()
	gone, kept = r.fx.ServerID("SN-DUP-1"), r.fx.ServerID("SN-DUP-2")
	r.apply(graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-DUP-1", "M1"), r.fx.Server("SN-DUP-2", "M1")}})
	r.apply(graph.Batch{RetireObjects: []graph.ObjectID{gone}, Events: []graph.IdentityEvent{{Kind: graph.EventMerge, Retired: gone, Into: kept}}})
	return gone, kept
}

// [REQ-1704] [REQ-1705]
// batch-get answers the old id of a merged object with the survivor, as get does: an item for each id asked, in the order asked, and the item of the old id says
// which id was asked. An id the history knows nothing of is not found, and a split gives the old id back to its own object.
func TestBatchGetByTheOldIDOfAMergedObjectAnswersWithTheSurvivor(t *testing.T) {
	r := newRig(t, false)
	r.world()
	gone, kept := r.mergedPair()
	other := r.fx.ServerID("SN-000199").String()
	a, err := r.eng.BatchGet(r.ctx, BatchGetInput{Common: r.common(), ObjectIDs: []string{gone.String(), other, kept.String()}}, AllowAll())
	if err != nil {
		t.Fatal(err)
	}
	items := a.Data.Items
	if len(items) != 2 || items[0].Object.ObjectID != kept.String() || items[0].ResolvedFrom != gone.String() || items[1].Object.ObjectID != kept.String() || items[1].ResolvedFrom != "" {
		t.Fatalf("the old id and the survivor, each as asked: %+v", items)
	}
	if len(a.Data.NotFound) != 1 || a.Data.NotFound[0] != other || a.Meta.ResultComplete.Returned != 2 {
		t.Fatalf("the id the history does not know is not found: %+v", a.Data.NotFound)
	}
	r.apply(graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-DUP-1", "M1")}, Events: []graph.IdentityEvent{{Kind: graph.EventSplit, Retired: gone, Into: kept}}})
	back, err := r.eng.BatchGet(r.ctx, BatchGetInput{Common: r.common(), ObjectIDs: []string{gone.String()}}, AllowAll())
	if err != nil || len(back.Data.Items) != 1 || back.Data.Items[0].Object.ObjectID != gone.String() || back.Data.Items[0].ResolvedFrom != "" {
		t.Fatalf("a split gives the id its own object back: %+v %v", back.Data, err)
	}
}

// [REQ-1704] [REQ-1705]
// A caller who may not read the survivor is told nothing of it by the old id: the id is not found, as one that never was.
func TestTheOldIDOfAMergedObjectNeverShowsASurvivorTheCallerCannotRead(t *testing.T) {
	r := newRig(t, false)
	r.world()
	gone, _ := r.mergedPair()
	racksOnly := NewGrants(r.reg, false, Grant{Types: []Selector{{Kind: "type", Ref: "Rack"}}, Max: model.SensitivityConfidential})
	a, err := r.eng.BatchGet(r.ctx, BatchGetInput{Common: r.common(), ObjectIDs: []string{gone.String()}}, racksOnly)
	if err != nil || len(a.Data.Items) != 0 || len(a.Data.NotFound) != 1 || a.Data.NotFound[0] != gone.String() {
		t.Fatalf("batch-get: %+v %v", a.Data, err)
	}
	if _, err := r.get(GetInput{ObjectID: gone.String()}, racksOnly); err == nil {
		t.Fatal("get gave the survivor to a caller who may not read it")
	}
	if _, err := r.neighbors(NeighborsInput{ObjectID: gone.String()}, racksOnly); err == nil {
		t.Fatal("neighbors started from a survivor the caller may not read")
	}
	if _, err := r.expect(ExpectInput{ObjectID: gone.String(), Expected: map[string]any{"model": "M1"}}); err != nil {
		t.Fatalf("a caller who reads the survivor: %v", err)
	}
}

// [REQ-1704]
// neighbors and expect start from the survivor when the id asked is the old id of a merged object, and say which id was asked.
func TestNeighborsAndExpectByTheOldIDOfAMergedObjectStartFromTheSurvivor(t *testing.T) {
	r := newRig(t, false)
	r.world()
	gone, kept := r.mergedPair()
	n := r.must(NeighborsInput{ObjectID: gone.String()}, AllowAll())
	if n.Data.Object.ObjectID != kept.String() || n.Data.ResolvedFrom != gone.String() {
		t.Fatalf("neighbors: %+v", n.Data)
	}
	if own := r.must(NeighborsInput{ObjectID: kept.String()}, AllowAll()); own.Data.ResolvedFrom != "" {
		t.Fatalf("the survivor by its own id: %+v", own.Data)
	}
	e, err := r.expect(ExpectInput{ObjectID: gone.String(), Expected: map[string]any{"model": "M1"}})
	if err != nil || e.Data.Object.ObjectID != kept.String() || e.Data.ResolvedFrom != gone.String() {
		t.Fatalf("expect: %+v %v", e.Data, err)
	}
}

// [REQ-1704]
// An old id is followed through the merges one after another, and MergedInto follows the history in the order it was made.
func TestMergedIntoFollowsTheMergesAndLetsASplitGiveTheIDBack(t *testing.T) {
	r := newRig(t, false)
	a, b, c := r.fx.ServerID("SN-A"), r.fx.ServerID("SN-B"), r.fx.ServerID("SN-C")
	events := []graph.IdentityEvent{{Kind: graph.EventMerge, Retired: a, Into: b}, {Kind: graph.EventMerge, Retired: b, Into: c}}
	if into, ok := MergedInto(events, a); !ok || into != c {
		t.Fatalf("two merges: %v %v", into, ok)
	}
	events = append(events, graph.IdentityEvent{Kind: graph.EventSplit, Retired: a, Into: b})
	if into, ok := MergedInto(events, a); ok || into != a {
		t.Fatalf("a split gives the id back: %v %v", into, ok)
	}
	if into, ok := MergedInto(events, c); ok || into != c {
		t.Fatalf("an id no merge retired: %v %v", into, ok)
	}
}
