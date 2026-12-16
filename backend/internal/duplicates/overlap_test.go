package duplicates_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// snapExisting is the objects of a snapshot as the overlaps ask for them.
type snapExisting struct {
	*duplicates.SnapshotIndex
	snap graph.Snapshot
}

func (e snapExisting) Rows(ctx context.Context, ids []graph.ObjectID) (map[graph.ObjectID]graph.ObjectRow, error) {
	out := map[graph.ObjectID]graph.ObjectRow{}
	for _, id := range ids {
		if row, ok, err := e.snap.Object(ctx, id); err != nil {
			return nil, err
		} else if ok && row.SeqTo == 0 {
			out[id] = row
		}
	}
	return out, nil
}

func (e snapExisting) Identifiers(ctx context.Context, ids []graph.ObjectID) (map[graph.ObjectID][]graph.IdentifierRecord, error) {
	out := map[graph.ObjectID][]graph.IdentifierRecord{}
	l, ok := e.snap.(graph.IdentifierLister)
	if !ok {
		return out, nil
	}
	for _, id := range ids {
		list, err := l.IdentifiersOf(ctx, id)
		if err != nil {
			return nil, err
		}
		out[id] = list
	}
	return out, nil
}

// [REQ-1708]
// An object a trial would make is judged against the objects the KG has: one with the same management address is an overlap with its evidence and its sources, an object that
// only the trial's own source made is left out, and the same trial gives the same list.
func TestAnObjectATrialWouldMakeOverlapsAnObjectAnotherSourceMade(t *testing.T) {
	w := newWorld(t)
	other, mine, far := w.bySerial("SN-1", "192.0.2.10"), w.bySerial("SN-2", "192.0.2.10"), w.bySerial("SN-3", "192.0.2.99")
	other.SourceRefs, mine.SourceRefs, far.SourceRefs = []string{"src-a/servers/SN-1"}, []string{"src-trial/hosts/SN-2"}, []string{"src-a/servers/SN-3"}
	w.apply(other, mine, far)
	snap, err := w.store.Snapshot(w.ctx, graph.ReadPoint{KG: w.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	ix, err := duplicates.BuildSnapshotIndex(w.ctx, w.fx.Reg, snap)
	if err != nil {
		t.Fatal(err)
	}
	server, _ := w.fx.Reg.ObjectTypeByName("PhysicalServer")
	id, _ := kernel.ParseID[graph.ObjectKind]("obj_made_by_trial")
	news := []duplicates.NewObject{{Row: graph.ObjectRow{ID: id, TypeNo: server.TypeNo, Name: "new.example.test",
		Attrs: map[int]graph.Attr{attrAddress: w.str("192.0.2.10"), attrUUID: w.str("uuid-new")}}}}
	got, err := duplicates.Overlaps(w.ctx, w.fx.Reg, snapExisting{ix, snap}, "src-trial", news, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].TrialRef != id.String() || got[0].Verdict != model.VerdictPossiblySame || got[0].Name == "" || len(got[0].Evidence) != 1 || got[0].Evidence[0] != "management_address" ||
		len(got[0].SourceIDs) != 1 || got[0].SourceIDs[0] != "src-a" {
		t.Fatalf("overlaps: %+v (the server of another source with the address, and not the one the trial's source made)", got)
	}
	again, _ := duplicates.Overlaps(w.ctx, w.fx.Reg, snapExisting{ix, snap}, "src-trial", news, 5)
	if len(again) != 1 || again[0].Existing != got[0].Existing || again[0].Score != got[0].Score {
		t.Fatalf("the same trial gives another list: %+v", again)
	}
	if none, _ := duplicates.Overlaps(w.ctx, w.fx.Reg, snapExisting{ix, snap}, "src-trial", news[:0], 5); len(none) != 0 {
		t.Fatalf("no new object, no overlap: %+v", none)
	}
}
