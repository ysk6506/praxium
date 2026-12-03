package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// [REQ-811]
// When in doubt a property was used: a mapping revision that cannot be read, and an identity component of a context
// parent that names it, keep a property from going; an overlay listed without properties leaves when every property of
// it goes.
func TestRvtWhenInDoubtAPropertyWasUsed(t *testing.T) {
	d := modelWiring(t)
	onlyDept := rvtOrgFile(t, rvtDept)
	unreadable, _ := appliedFolder(t, d)
	impPut(t, d, unreadable, definitions.Change{Kind: ingest.ItemKindMapping, Name: "m_odd", SchemaVersion: 1, Body: json.RawMessage(`{"feeds":[],"a_field_of_another_build":1}`)})
	if code, out, _ := modelCmd(t, d, "apply", "-file", onlyDept, "-data-dir", unreadable); code != exitFailure || !strings.Contains(out, "org.introduced_year is gone") {
		t.Errorf("a mapping that cannot be read might use anything: %d %s", code, out)
	}
	parent, _ := appliedFolder(t, d)
	byParent := `{"feeds":[{"id":"f_rack","dataset":"d","object_type":"Rack","basis":"declared","attributes":[],"identity":[{"components":[
	  {"context":"MOUNTED_IN","parent":{"object_type":"PhysicalServer","identity":{"components":[{"property":"org.introduced_year","column":"c"}]}}}]}]}]}`
	impPut(t, d, parent, definitions.Change{Kind: ingest.ItemKindMapping, Name: "m_parent", SchemaVersion: 1, Body: json.RawMessage(byParent)})
	if code, out, _ := modelCmd(t, d, "apply", "-file", onlyDept, "-data-dir", parent); code != exitFailure || !strings.Contains(out, "org.introduced_year is gone") {
		t.Errorf("a component of a context parent names a property: %d %s", code, out)
	}
	empty, _ := appliedFolder(t, d)
	if out := rvtApply(t, d, empty, writeModelFile(t, `{"format":"praxium-org-model","version":1,"overlays":[{"type":"PhysicalServer","properties":[]}]}`)); !strings.Contains(out, "2 removed") {
		t.Fatalf("an overlay without properties: %s", out)
	}
	if _, items := impItems(t, d, empty); len(items) != 0 {
		t.Errorf("the overlay item leaves the set: %v", items)
	}
}

// [REQ-798]
// The ways a revert does not get to a merge: a folder another process holds, a folder that is not there, a proposal left
// in review, and a set whose overlay this build cannot read.
func TestRvtTheWaysARevertStopsShort(t *testing.T) {
	d := modelWiring(t)
	dir, _ := appliedFolder(t, d)
	rvtApply(t, d, dir, rvtOrgFile(t, rvtDept, rvtYear, rvtOwner))
	disk, err := openDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := disk.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := rvtDefs(t, d, "revert", "-to", "D-1", "-data-dir", dir); code != exitFailure || !strings.Contains(errOut, "in use by another praxium") {
		t.Errorf("a folder in use: %d %s", code, errOut)
	}
	if code, out, _ := rvtDefs(t, d, "revert", "-to", "D-1", "-data-dir", dir, "-dry-run"); code != exitOK || !strings.Contains(out, "removed     PhysicalServer org.rack_owner") {
		t.Errorf("a dry run takes no lock: %d %s", code, out)
	}
	_ = unlock()
	missing := filepath.Join(t.TempDir(), "nothing")
	for _, args := range [][]string{{"revert", "-to", "D-1", "-data-dir", missing, "-dry-run"}, {"history", "-data-dir", missing}} {
		if code, _, errOut := rvtDefs(t, d, args...); code != exitFailure || !strings.Contains(errOut, "does not exist") {
			t.Errorf("%v: %d %s", args, code, errOut)
		}
	}
	code, rep, errOut := rvtRevert(t, d, "-to", "D-1", "-data-dir", dir, "-solo-approval=false")
	if code != exitFailure || rep.ProposalState != string(definitions.ProposalInReview) || rep.Reverted || !strings.Contains(errOut, "waits in review") {
		t.Fatalf("a proposal left in review: %d %+v %s", code, rep, errOut)
	}
	if head, _ := impItems(t, d, dir); head != 2 {
		t.Errorf("nothing was merged: D-%d", head)
	}
	odd := filepath.Join(t.TempDir(), "data")
	impPut(t, d, odd, definitions.Change{ItemID: "ov.ot.physical_server", Kind: model.OverlayKind, Name: "PhysicalServer", SchemaVersion: 1,
		Body: json.RawMessage(`{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.physical_server"},"properties":[],"extra":1}`)})
	impPut(t, d, odd, definitions.Change{ItemID: "ov.ot.physical_server", SchemaVersion: 1,
		Body: json.RawMessage(`{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.physical_server"},"properties":[]}`)})
	if code, _, errOut := rvtDefs(t, d, "revert", "-to", "D-1", "-data-dir", odd); code != exitFailure || !strings.Contains(errOut, "ov.ot.physical_server") {
		t.Errorf("an overlay of the set that cannot be read: %d %s", code, errOut)
	}
}

// [REQ-799]
// A property brought back whose name the type now has from a trait, through another overlay, is refused by the check of
// the set the revert would make, and nothing is stored.
func TestRvtARevivedNameThatATraitNowHasIsRefused(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	rackX := `{"format":"praxium-org-model","version":1,"overlays":[{"type":"Rack","properties":[{"name":"org.x","value_type":"string"}]}]}`
	traitX := `{"format":"praxium-org-model","version":1,"overlays":[{"trait":"Locatable","properties":[{"name":"org.x","value_type":"string"}]}]}`
	rvtApply(t, d, dir, writeModelFile(t, rackX))
	rvtApply(t, d, dir, writeModelFile(t, traitX))
	rvtUseThenDrop(t, d, dir, "Site", "org.x")
	code, rep, errOut := rvtRevert(t, d, "-to", "D-1", "-data-dir", dir)
	notes := map[string]bool{}
	for _, n := range rep.Properties {
		notes[n.Target+" "+n.What] = true
	}
	if code != exitFailure || rep.Reverted || !notes["Rack revived"] || !notes["Locatable deprecated"] || !strings.Contains(rep.Refused, "org.x") || errOut == "" {
		t.Errorf("the clash of a name: %d %+v %s", code, rep, errOut)
	}
	if head, _ := impItems(t, d, dir); head != 4 {
		t.Errorf("nothing was stored: D-%d", head)
	}
}

// [REQ-798] [REQ-811]
// More of the commands' ways: a folder that cannot be opened or read, a dry run of a set that is not there, the history of
// sets made without a proposal, an overlay with a revision this build cannot read (none of its properties goes), -scope
// org that leaves out a mapping D-N had and takes out an overlay nobody used, and the note about a branch left in review.
func TestRvtMoreWaysOfTheDefinitionsCommands(t *testing.T) {
	d := modelWiring(t)
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(t.TempDir(), "broken")
	if err := os.MkdirAll(broken, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, definitionsfile.FileName), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{file, broken} {
		if code, _, errOut := rvtDefs(t, d, "revert", "-to", "D-1", "-data-dir", dir); code != exitFailure || errOut == "" {
			t.Errorf("%s: %d %s", dir, code, errOut)
		}
	}
	// An overlay whose first revision this build cannot read: its properties are judged used.
	src, _ := appliedFolder(t, d)
	_, srcItems := impItems(t, d, src)
	odd := filepath.Join(t.TempDir(), "odd")
	impPut(t, d, odd, definitions.Change{ItemID: "ov.ot.physical_server", Kind: model.OverlayKind, Name: "PhysicalServer", SchemaVersion: 1,
		Body: json.RawMessage(`{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.physical_server"},"properties":[],"extra":1}`)})
	impPut(t, d, odd, definitions.Change{ItemID: "ov.ot.physical_server", SchemaVersion: 1, Body: srcItems["type_overlay/PhysicalServer"].Body})
	if code, out, _ := modelCmd(t, d, "apply", "-file", rvtOrgFile(t, rvtDept), "-data-dir", odd); code != exitFailure || !strings.Contains(out, "org.introduced_year is gone") {
		t.Errorf("an overlay with a revision that cannot be read: %d %s", code, out)
	}
	if code, out, _ := rvtDefs(t, d, "history", "-data-dir", odd, "-limit", "0"); code != exitOK || !strings.Contains(out, "D-2") || !strings.Contains(out, " - ") {
		t.Errorf("sets made without a proposal: %d %s", code, out)
	}
	if code, _, errOut := rvtDefs(t, d, "revert", "-to", "D-9", "-data-dir", odd, "-dry-run"); code != exitFailure || !strings.Contains(errOut, "no definition set D-9") {
		t.Errorf("a dry run of a set that is not there: %d %s", code, errOut)
	}
	// -scope org: the mapping of D-1 does not come back, and an overlay nobody used leaves.
	dir := filepath.Join(t.TempDir(), "data")
	if code, out, errOut := impImport(t, d, dir, impSource("src_rvt", "ds_rvt"), impMapping("", impFeed("f_one", "ds_rvt"))); code != exitOK {
		t.Fatalf("the import: %d %s%s", code, out, errOut)
	}
	rvtApply(t, d, dir, rvtOrgFile(t, rvtOwner))
	_, items := impItems(t, d, dir)
	impPut(t, d, dir, definitions.Change{ItemID: items["mapping/src_rvt"].ItemID, Remove: true}, definitions.Change{ItemID: items["source/src_rvt"].ItemID, Remove: true})
	if _, rep, _ := rvtRevert(t, d, "-to", "D-1", "-data-dir", dir, "-solo-approval=false", "-scope", "org"); rep.ProposalState != string(definitions.ProposalInReview) {
		t.Fatalf("left in review: %+v", rep)
	}
	code, out, errOut := rvtDefs(t, d, "revert", "-to", "D-1", "-data-dir", dir, "-scope", "org")
	if code != exitOK || !strings.Contains(out, "open branches: 1") || !strings.Contains(out, "remove  type_overlay") || strings.Contains(out, "add     mapping") {
		t.Fatalf("-scope org: %d %s%s", code, out, errOut)
	}
	if head, items := impItems(t, d, dir); head != 4 || len(items) != 0 {
		t.Errorf("no overlay and no mapping: D-%d %v", head, items)
	}
}
