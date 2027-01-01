package duplicates_test

import (
	"context"
	"slices"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

type disputes []duplicates.Dispute

func (d disputes) Disputes(context.Context) ([]duplicates.Dispute, error) { return d, nil }

func (w *world) objects() []graph.ObjectRow {
	w.t.Helper()
	snap, err := w.store.Snapshot(w.ctx, graph.ReadPoint{KG: w.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		w.t.Fatal(err)
	}
	rows, err := snap.ScanObjects(w.ctx, graph.ObjectID{}, 100)
	if err != nil {
		w.t.Fatal(err)
	}
	return rows
}

// [REQ-2057]
// The objects that claim one disputed value are a candidate for each pair. A candidate is written once, keeps what a person decided, goes stale when the dispute is gone
// and opens again when it is back. A value that more objects claim than a value may be shared by says nothing of any two of them.
func TestTheObjectsThatClaimADisputedValueAreCandidates(t *testing.T) {
	w := newWorld(t)
	w.apply(w.bySerial("SN-1", "192.0.2.10"), w.bySerial("SN-2", "192.0.2.11"), w.bySerial("SN-3", "192.0.2.12"))
	var ids []graph.ObjectID
	var typeID model.ObjectTypeID
	for _, row := range w.objects() {
		ot, ok := w.fx.Reg.ObjectTypeByNo(row.TypeNo)
		if !ok {
			t.Fatalf("no type %d", row.TypeNo)
		}
		ids, typeID = append(ids, row.ID), ot.ID
	}
	store := duplicates.NewMemStore()
	s := w.scanner(store, duplicates.Options{MaxBlock: 2})
	dispute := func(value string, objects ...graph.ObjectID) duplicates.Dispute {
		return duplicates.Dispute{Type: typeID, Key: "pr.physical_server.system_uuid", Value: value, Objects: objects}
	}
	list := func(d disputes) []duplicates.Candidate {
		t.Helper()
		if err := s.Disputed(w.ctx, w.kg.ID, d); err != nil {
			t.Fatal(err)
		}
		got, err := store.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 10)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := list(disputes{dispute("v", ids...)}); len(got) != 0 {
		t.Errorf("three objects claim one value, more than a value may be shared by: %+v", got)
	}
	one := list(disputes{dispute("v", ids[0], ids[1])})
	if len(one) != 1 || one[0].State != duplicates.StateOpen || one[0].Verdict != model.VerdictPossiblySame || len(one[0].Evidence) != 2 {
		t.Fatalf("the candidate of the two: %+v", one)
	}
	again := list(disputes{dispute("v", ids[1], ids[0])})
	if len(again) != 1 || again[0].ID != one[0].ID || !slices.Equal(again[0].Evidence, one[0].Evidence) {
		t.Errorf("the same dispute again: %+v", again)
	}
	if got := list(disputes{dispute("v", ids[0], ids[1]), dispute("v2", ids[0], ids[1])}); len(got) != 1 || len(got[0].Evidence) != 4 {
		t.Errorf("a second value of the pair: %+v", got)
	}
	if got := list(nil); len(got) != 1 || got[0].State != duplicates.StateStale {
		t.Errorf("the dispute is gone: %+v", got)
	}
	if got := list(disputes{dispute("v", ids[0], ids[1])}); len(got) != 1 || got[0].State != duplicates.StateOpen || !got[0].StaleAt.IsZero() {
		t.Errorf("the dispute is back: %+v", got)
	}
	if err := store.Decide(w.ctx, w.kg.ID, typeID.String(), ids[0], ids[1], "different"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []disputes{{dispute("v2", ids[0], ids[1])}, nil} {
		if got := list(d); len(got) != 1 || got[0].State != duplicates.StateDecided || got[0].Decision != "different" {
			t.Errorf("a decided pair: %+v", got)
		}
	}
}

// [REQ-2057]
// A pair the scan already has as a candidate, by what the two share, keeps it as it is.
func TestADisputeLeavesTheCandidateTheScanFound(t *testing.T) {
	w := newWorld(t)
	w.apply(w.bySerial("SN-1", "192.0.2.10"), w.byName("srv-1.example.test", "192.0.2.10"))
	store := duplicates.NewMemStore()
	s := w.scanner(store, duplicates.Options{})
	if _, err := s.Pass(w.ctx, w.kg.ID); err != nil {
		t.Fatal(err)
	}
	found, err := store.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 10)
	if err != nil || len(found) != 1 {
		t.Fatalf("the candidate of the scan: %+v %v", found, err)
	}
	d := duplicates.Dispute{Key: "pr.physical_server.system_uuid", Value: "v", Objects: []graph.ObjectID{found[0].A, found[0].B}}
	if d.Type, err = kernel.ParseID[model.ObjectTypeKind](found[0].Type); err != nil {
		t.Fatal(err)
	}
	if err := s.Disputed(w.ctx, w.kg.ID, disputes{d}); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 10); len(got) != 1 || !slices.Equal(got[0].Evidence, found[0].Evidence) || got[0].Score != found[0].Score {
		t.Errorf("the candidate after the dispute: %+v, was %+v", got, found)
	}
}
