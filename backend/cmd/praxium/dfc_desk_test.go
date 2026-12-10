package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/filejournal"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-119] A request that changes the definitions holds the lock of the data folder, so a second one waits out as locked; one that reads
// sees what was written, and a folder that was never written reads as empty.
func TestDfcDeskLocksAChangeAndReadsWhatWasWritten(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "defs")
	desk := changesDesk{dir: dir, d: deps{clock: kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)), ids: kernel.NewSequentialIDs()}}
	empty, release, err := desk.Open(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := empty.Svc.Branches(ctx); err != nil || len(list) != 0 {
		t.Fatalf("an empty folder reads as empty: %v %v", list, err)
	}
	release()
	ch, release, err := desk.Open(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := desk.Open(ctx, true); kernel.CodeOf(err) != filejournal.CodeLocked {
		t.Fatalf("a second change waits out as locked: %v", err)
	}
	if _, _, err := ch.Svc.CreateBranch(ctx, definitions.CreateBranchInput{Name: "b", Actor: definitions.Actor{ID: "ada"}}); err != nil {
		t.Fatal(err)
	}
	release()
	read, release, err := desk.Open(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if list, err := read.Svc.Branches(ctx); err != nil || len(list) != 1 {
		t.Fatalf("a read sees the branch: %v %v", list, err)
	}
}

// [REQ-163] [REQ-107] An organization property belongs to its type and is of the organization standard; a source belongs to itself.
func TestDfcBelongingOfTheItemsOfAnApproval(t *testing.T) {
	ov := belongingOf(definitions.BranchEntry{ItemID: "ov.ot.server", Kind: model.OverlayKind, Name: "ot.server"})
	if !ov.OrgStandard || len(ov.Scopes) != 1 || ov.Scopes[0] != (definitions.ScopeRef{Kind: "type", ID: "ot.server"}) {
		t.Fatalf("overlay: %+v", ov)
	}
	src := belongingOf(definitions.BranchEntry{ItemID: "src.1", Kind: "source", Name: "inventory"})
	if src.OrgStandard || src.Scopes[0] != (definitions.ScopeRef{Kind: "source", ID: "inventory"}) {
		t.Fatalf("source: %+v", src)
	}
}

// [REQ-173] A mapping that lets an attribute be less sensitive than its column is marked for the admin's approval; one that does not is not.
func TestDfcBelongingOfAMappingThatLowersASensitivity(t *testing.T) {
	plain := belongingOf(definitions.BranchEntry{ItemID: "map.1", Kind: "mapping", Name: "m", Body: []byte(`{"feeds":[{"id":"f","attributes":[{"attribute":"name","column":"c"}]}]}`)})
	lowered := belongingOf(definitions.BranchEntry{ItemID: "map.2", Kind: "mapping", Name: "m",
		Body: []byte(`{"feeds":[{"id":"f","attributes":[{"attribute":"name","column":"c","lower_sensitivity":"a label"}]}]}`)})
	if plain.LowersSensitivity || !lowered.LowersSensitivity {
		t.Fatalf("plain %+v, lowered %+v", plain, lowered)
	}
}

// [REQ-163] [REQ-592] [REQ-600] [ADR-0208]
// A saved query and an edge definition belong to the object types their text reads, so an approver who holds the scope of those types approves them; a removal
// belongs to what the item of the head read; one that reads no type of the model belongs to the whole scope alone.
func TestDfcBelongingOfAQueryIsTheTypesItReads(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	q := &queryReads{reg: reg, head: map[string]definitions.ResolvedItem{
		"sq.old": {ItemID: "sq.old", Kind: definitions.KindSavedQuery, Name: "old", Body: []byte(`{"id":"old","sql":"SELECT r.id FROM rack r JOIN site s ON s.id = r.id"}`)}}}
	put := q.belonging(definitions.BranchEntry{ItemID: "sq.by-rack", Op: definitions.OpAdd, Kind: definitions.KindSavedQuery, Name: "by-rack", Body: []byte(`{"id":"by-rack","sql":"SELECT id FROM rack"}`)})
	if len(put.Scopes) != 1 || put.Scopes[0] != (definitions.ScopeRef{Kind: "type", ID: "Rack"}) || put.WholeScopeOnly {
		t.Fatalf("a saved query that reads a rack: %+v", put)
	}
	edge := q.belonging(definitions.BranchEntry{ItemID: "ed.next", Op: definitions.OpAdd, Kind: definitions.KindEdgeDefinition, Name: "next", Body: []byte(`{"id":"next","sql":"SELECT a.id AS src, b.id AS dst FROM site a JOIN site b ON b.id = a.id"}`)})
	if len(edge.Scopes) != 1 || edge.Scopes[0].ID != "Site" {
		t.Fatalf("an edge definition: %+v", edge)
	}
	gone := q.belonging(definitions.BranchEntry{ItemID: "sq.old", Op: definitions.OpRemove, Kind: definitions.KindSavedQuery, Name: "old"})
	if len(gone.Scopes) != 2 {
		t.Fatalf("a removal belongs to what the item read: %+v", gone)
	}
	none := q.belonging(definitions.BranchEntry{ItemID: "sq.one", Op: definitions.OpAdd, Kind: definitions.KindSavedQuery, Name: "one", Body: []byte(`{"id":"one","sql":"SELECT 1"}`)})
	if !none.WholeScopeOnly || len(none.Scopes) != 0 {
		t.Fatalf("a query that reads no type belongs to the whole scope: %+v", none)
	}
	if bare := belongingOf(definitions.BranchEntry{ItemID: "sq.x", Kind: definitions.KindSavedQuery, Name: "x"}); !bare.WholeScopeOnly {
		t.Fatalf("what the entry alone says: %+v", bare)
	}
}
