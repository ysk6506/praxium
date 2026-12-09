package main

import (
	"context"
	"slices"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/lineage"
)

// [REQ-172] [REQ-186] [REQ-122]
// The lineage of a data folder: a folder with no definitions has an empty one, and after a save the columns of the source reach the
// attributes the mapping gives them, with the definition set of the head, and the trace finds the feed of an attribute.
func TestDefItemsTheLineageIsReadFromTheStoredDocuments(t *testing.T) {
	s, _, _ := diDesk(t)
	ctx := context.Background()
	g, err := s.Lineage(ctx)
	if err != nil || len(g.Nodes()) != 0 || g.SetNo != 0 {
		t.Fatalf("a folder without definitions: %d nodes, D-%d, %v", len(g.Nodes()), g.SetNo, err)
	}
	saved, err := s.Apply(ctx, diNew(impSource("src_a", "ds_a"), impMapping("m_a", impFeed("f_a", "ds_a"))), diBoth)
	if err != nil {
		t.Fatal(err)
	}
	if g, err = s.Lineage(ctx); err != nil || g.SetNo != saved.SetNo || g.SetHash != saved.SetHash {
		t.Fatalf("the set of the lineage: D-%d %s %v, want D-%d %s", g.SetNo, g.SetHash, err, saved.SetNo, saved.SetHash)
	}
	im, err := g.WhatDepends(lineage.Target{Kind: lineage.TargetColumn, Source: "src_a", Dataset: "ds_a", Column: "serial_number"}, lineage.ActionDelete)
	if err != nil {
		t.Fatal(err)
	}
	mapID := saved.Items[1].ItemID
	if len(im.Depends) != 1 || im.Depends[0].ItemID != mapID || im.Depends[0].Class != lineage.ClassWillBreak || len(im.Types) != 1 || im.Types[0].Name != "PhysicalServer" ||
		!slices.Contains(im.Types[0].Attributes, "serial_number") {
		t.Errorf("what a deleted column reaches: %+v", im)
	}
	tr, err := g.Trace(lineage.TraceQuery{SourceRef: "src_a/ds_a/a-1", ObjectType: "PhysicalServer", Attribute: "name"})
	if err != nil || len(tr.Rules) != 1 || tr.Rules[0].Feed != "f_a" || tr.Rules[0].Column != "asset_id" || tr.Rules[0].Mapping.ItemID != mapID || tr.Source == nil ||
		tr.Source.ItemID != saved.Items[0].ItemID {
		t.Errorf("the trace of a name: %+v %v", tr, err)
	}
}
