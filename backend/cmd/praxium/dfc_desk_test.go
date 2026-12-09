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
