package lineage_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/lineage"
)

// The tests of the lineage of the definitions over a made-up set: a source of two datasets, a mapping with one refinement, two feeds and
// a link definition. The names and the values are invented.

func cols(names ...string) []ingest.Column {
	out := make([]ingest.Column, 0, len(names))
	for _, n := range names {
		out = append(out, ingest.Column{Name: n})
	}
	return out
}

func testGraph() *lineage.Graph {
	src := ingest.Source{ID: "src_inventory", Adapter: "file", Datasets: []ingest.Dataset{
		{ID: "ds_servers", NaturalKey: []string{"asset_id"}, Columns: cols("asset_id", "hostname", "rack", "status")},
		{ID: "ds_racks", NaturalKey: []string{"rack_id"}, Columns: cols("rack_id", "label")},
	}}
	m := ingest.Mapping{ID: "src_inventory",
		Refinements: []ingest.Refinement{{ID: "r_active", Input: "ds_servers", Ops: []ingest.Op{
			{Op: ingest.OpFilter, Column: "status", In: []string{"active"}},
			{Op: ingest.OpReplace, Column: "hostname", Func: ingest.FuncLower},
		}}},
		Feeds: []ingest.Feed{
			{ID: "f_servers", Dataset: "r_active", ObjectType: "PhysicalServer", Basis: "configured", CreatesObjects: true,
				Attributes: []ingest.AttrMap{{Attribute: "name", Column: "hostname", Rank: 1}},
				Identity:   []ingest.IdentityMap{{Components: []ingest.KeyComponent{{Property: "asset_id", Column: "asset_id"}}}}},
			{ID: "f_racks", Dataset: "ds_racks", ObjectType: "Rack", Basis: "configured", CreatesObjects: true,
				Attributes: []ingest.AttrMap{{Attribute: "name", Column: "label"}},
				Identity:   []ingest.IdentityMap{{Components: []ingest.KeyComponent{{Property: "rack_id", Column: "rack_id"}}}}},
		},
		Links: []ingest.LinkDef{{ID: "l_in_rack", LinkType: "installed_in", Condition: ingest.ConditionSameKey,
			From: ingest.LinkEnd{Feed: "f_servers", Columns: []string{"rack"}}, To: ingest.LinkEnd{Feed: "f_racks", Columns: []string{"rack_id"}}}},
	}
	return lineage.Build(lineage.Input{SetNo: 3, SetHash: "h",
		Sources:  []lineage.SourceDoc{{ItemID: "item-src", Source: src}},
		Mappings: []lineage.MappingDoc{{ItemID: "item-map", Mapping: m, SourceID: "src_inventory"}}})
}

func dependent(t *testing.T, im lineage.Impact, item string) lineage.Dependent {
	t.Helper()
	for _, d := range im.Depends {
		if d.ItemID == item {
			return d
		}
	}
	t.Fatalf("item %s is not among the dependents: %+v", item, im.Depends)
	return lineage.Dependent{}
}

// [REQ-172] the graph runs from the columns of a source through a refinement to the attributes and the link type.
func TestGraphEdges(t *testing.T) {
	g := testGraph()
	nodes, edges, err := g.Walk(lineage.Start{NodeID: "column:src_inventory/ds_servers/hostname"}, lineage.Down)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	for _, want := range []string{"column:src_inventory/r_active/hostname", "attribute:PhysicalServer.name"} {
		if !slices.Contains(ids, want) {
			t.Errorf("%s is not downstream of the column: %v", want, ids)
		}
	}
	if slices.Contains(ids, "attribute:Rack.name") {
		t.Errorf("a column of another dataset is downstream: %v", ids)
	}
	found := false
	for _, e := range edges {
		if e.Kind == lineage.EdgeColumnFrom && e.To == "column:src_inventory/r_active/hostname" && e.Op == "replace" {
			found = true
		}
	}
	if !found {
		t.Errorf("no column_from edge with the replace operation: %+v", edges)
	}
	up, _, err := g.Walk(lineage.Start{NodeID: "link_type:installed_in"}, lineage.Up)
	if err != nil || len(up) < 4 {
		t.Errorf("the link type has no columns upstream: %v %v", up, err)
	}
	if _, _, err := g.Walk(lineage.Start{ItemID: "item-none"}, lineage.Both); !errors.Is(err, lineage.ErrNoStart) {
		t.Errorf("an unknown item = %v", err)
	}
	if all, _, _ := g.Walk(lineage.Start{}, lineage.Both); len(all) != len(g.Nodes()) {
		t.Errorf("no start gives %d nodes of %d", len(all), len(g.Nodes()))
	}
}

// [REQ-172] [REQ-186] deleting a column breaks the documents that name it, and what a filter by it leaves only changes.
func TestWhatDependsColumn(t *testing.T) {
	g := testGraph()
	im, err := g.WhatDepends(lineage.Target{Kind: lineage.TargetColumn, Source: "src_inventory", Dataset: "ds_servers", Column: "hostname"}, lineage.ActionDelete)
	if err != nil {
		t.Fatal(err)
	}
	if d := dependent(t, im, "item-map"); d.Class != lineage.ClassWillBreak || len(d.Paths) == 0 {
		t.Errorf("the mapping of a deleted column = %+v", d)
	}
	if len(im.Types) != 1 || im.Types[0].Name != "PhysicalServer" || !slices.Contains(im.Types[0].Attributes, "name") || im.Types[0].Class != lineage.ClassWillBreak {
		t.Errorf("the types of a deleted column = %+v", im.Types)
	}
	for _, d := range im.Depends {
		if d.ItemID == "item-src" {
			t.Errorf("the source that holds the column is a user of it: %+v", d)
		}
	}

	im, err = g.WhatDepends(lineage.Target{Kind: lineage.TargetColumn, Source: "src_inventory", Dataset: "ds_servers", Column: "status"}, lineage.ActionDelete)
	if err != nil {
		t.Fatal(err)
	}
	if d := dependent(t, im, "item-map"); d.Class != lineage.ClassWillBreak {
		t.Errorf("the filter of the mapping names the deleted column: %+v", d)
	}
	if len(im.Types) != 1 || im.Types[0].Class != lineage.ClassMayChange {
		t.Errorf("the types of a filtered-by column = %+v", im.Types)
	}

	im, err = g.WhatDepends(lineage.Target{Kind: lineage.TargetColumn, Source: "src_inventory", Dataset: "ds_servers", Column: "rack"}, lineage.ActionModify)
	if err != nil {
		t.Fatal(err)
	}
	if len(im.LinkTypes) != 1 || im.LinkTypes[0].Name != "installed_in" || im.LinkTypes[0].Class != lineage.ClassMayChange {
		t.Errorf("the link types of a modified column = %+v", im.LinkTypes)
	}
}

// [REQ-186] a source that is abnormal reaches the types, attributes and link types made of it, and a dataset only its own.
func TestWhatDependsSourceAndDataset(t *testing.T) {
	g := testGraph()
	im, err := g.WhatDepends(lineage.Target{Kind: lineage.TargetSource, Source: "src_inventory"}, lineage.ActionModify)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, a := range im.Types {
		names = append(names, a.Name)
	}
	if !slices.Equal(names, []string{"PhysicalServer", "Rack"}) || len(im.LinkTypes) != 1 {
		t.Errorf("the source reaches %v and %+v", names, im.LinkTypes)
	}
	im, err = g.WhatDepends(lineage.Target{Kind: lineage.TargetDataset, Source: "src_inventory", Dataset: "ds_racks"}, lineage.ActionRetire)
	if err != nil {
		t.Fatal(err)
	}
	if len(im.Types) != 1 || im.Types[0].Name != "Rack" || im.Types[0].Class != lineage.ClassWillBreak {
		t.Errorf("the dataset of the racks reaches %+v", im.Types)
	}
	im, err = g.WhatDepends(lineage.Target{Kind: lineage.TargetItem, ItemID: "item-src"}, lineage.ActionDelete)
	if err != nil || dependent(t, im, "item-map").Class != lineage.ClassWillBreak || im.Target.Name != "src_inventory" {
		t.Errorf("the source item reaches %+v %v", im, err)
	}
	im, err = g.WhatDepends(lineage.Target{Kind: lineage.TargetFeed, Feed: "f_racks"}, lineage.ActionModify)
	if err != nil || len(im.Types) != 1 || im.Types[0].Name != "Rack" {
		t.Errorf("the feed reaches %+v %v", im, err)
	}
}

// [REQ-172] who uses an object type, an attribute or a link type is the mappings that make it.
func TestWhatDependsTypes(t *testing.T) {
	g := testGraph()
	im, err := g.WhatDepends(lineage.Target{Kind: lineage.TargetType, ObjectType: "Rack"}, lineage.ActionDelete)
	if err != nil {
		t.Fatal(err)
	}
	if d := dependent(t, im, "item-map"); d.Class != lineage.ClassWillBreak {
		t.Errorf("the mapping of a deleted type = %+v", d)
	}
	if len(im.LinkTypes) != 1 || im.LinkTypes[0].Name != "installed_in" {
		t.Errorf("the link types of a type = %+v", im.LinkTypes)
	}
	im, err = g.WhatDepends(lineage.Target{Kind: lineage.TargetAttribute, ObjectType: "PhysicalServer", Attribute: "name"}, lineage.ActionRetire)
	if err != nil || dependent(t, im, "item-map").Class != lineage.ClassWillBreak || len(im.LinkTypes) != 0 {
		t.Errorf("the mapping of a retired attribute = %+v %v", im, err)
	}
	im, err = g.WhatDepends(lineage.Target{Kind: lineage.TargetLinkType, LinkType: "installed_in"}, lineage.ActionModify)
	if err != nil || dependent(t, im, "item-map").Class != lineage.ClassMayChange {
		t.Errorf("the mapping of a link type = %+v %v", im, err)
	}
}

// [REQ-172] a target that is not complete or not there is an error that says which field.
func TestWhatDependsRefusals(t *testing.T) {
	g := testGraph()
	for _, c := range []struct {
		t      lineage.Target
		action string
		field  string
	}{
		{lineage.Target{Kind: "table"}, lineage.ActionDelete, "kind"},
		{lineage.Target{Kind: lineage.TargetColumn, Source: "src_inventory"}, lineage.ActionDelete, "dataset"},
		{lineage.Target{Kind: lineage.TargetColumn, Source: "src_inventory", Dataset: "ds_servers", Column: "none"}, lineage.ActionDelete, "column"},
		{lineage.Target{Kind: lineage.TargetItem, ItemID: "item-none"}, lineage.ActionDelete, "item_id"},
		{lineage.Target{Kind: lineage.TargetFeed, Feed: "f_racks"}, "rename", "action"},
	} {
		_, err := g.WhatDepends(c.t, c.action)
		var et *lineage.ErrTarget
		if !errors.As(err, &et) || et.Field != c.field {
			t.Errorf("%+v %s: %v, want a refusal of %s", c.t, c.action, err, c.field)
		}
	}
}

// [REQ-122] a value is traced to its record and to the rule of the mapping that gives it, with the refinements between.
func TestTraceAttribute(t *testing.T) {
	g := testGraph()
	res, err := g.Trace(lineage.TraceQuery{SourceRef: "src_inventory/ds_servers/a-1/x", ObjectType: "PhysicalServer", Attribute: "name"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Record != (lineage.Record{SourceID: "src_inventory", Dataset: "ds_servers", RowKey: "a-1/x"}) || res.Source == nil || res.Source.ItemID != "item-src" {
		t.Errorf("the record = %+v %+v", res.Record, res.Source)
	}
	if len(res.Rules) != 1 {
		t.Fatalf("rules = %+v", res.Rules)
	}
	r := res.Rules[0]
	if r.Feed != "f_servers" || r.Column != "hostname" || r.Role != "attribute" || r.Rank != 1 || r.Mapping.ItemID != "item-map" || r.Dataset != "r_active" {
		t.Errorf("the rule = %+v", r)
	}
	if len(r.Refinements) != 1 || r.Refinements[0].ID != "r_active" {
		t.Fatalf("the refinements = %+v", r.Refinements)
	}
	ops := r.Refinements[0].Ops
	if len(ops) != 2 || ops[0].AffectsValue || !ops[1].AffectsValue || ops[1].Function != "lower" {
		t.Errorf("the operations = %+v", ops)
	}
	// a key part is a rule too, and a dataset no feed reads gives none
	if res, _ = g.Trace(lineage.TraceQuery{SourceRef: "src_inventory/ds_servers/a-1", ObjectType: "PhysicalServer", Attribute: "asset_id"}); len(res.Rules) != 1 || res.Rules[0].Role != "identity" {
		t.Errorf("the key part = %+v", res.Rules)
	}
	if res, _ = g.Trace(lineage.TraceQuery{SourceRef: "src_inventory/ds_racks/r-1", ObjectType: "PhysicalServer", Attribute: "name"}); len(res.Rules) != 0 {
		t.Errorf("rules of a dataset of another type = %+v", res.Rules)
	}
	if _, err = g.Trace(lineage.TraceQuery{SourceRef: "probe", ObjectType: "PhysicalServer", Attribute: "name"}); !errors.Is(err, lineage.ErrRef) {
		t.Errorf("a reference that is no record = %v", err)
	}
}

// [REQ-122] a link is traced to the link definition and the columns of its two ends.
func TestTraceLink(t *testing.T) {
	g := testGraph()
	res, err := g.Trace(lineage.TraceQuery{SourceRef: "src_inventory/ds_servers/a-1", LinkType: "installed_in"})
	if err != nil || len(res.Rules) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	r := res.Rules[0]
	if r.LinkDef != "l_in_rack" || r.Role != "link" || !slices.Equal(r.FromColumns, []string{"rack"}) || !slices.Equal(r.ToColumns, []string{"rack_id"}) || r.ToFeed != "f_racks" {
		t.Errorf("the rule = %+v", r)
	}
}

// [REQ-172] [REQ-122] the columns that the operations of ADR-0176 make or rename come from the columns they are made of.
func TestRefinementColumnsOfTheNewOperations(t *testing.T) {
	src := ingest.Source{ID: "src_a", Adapter: "file", Datasets: []ingest.Dataset{{ID: "ds_a", NaturalKey: []string{"id"}, Columns: cols("id", "full_name", "site", "code")}}}
	m := ingest.Mapping{ID: "src_a",
		Refinements: []ingest.Refinement{
			{ID: "r_one", Input: "ds_a", Ops: []ingest.Op{
				{Op: ingest.OpSplitColumn, Column: "full_name", Separator: " ", Into: []string{"first", "last"}},
				{Op: ingest.OpConcat, Columns: []string{"site", "code"}, Separator: "-", Into: []string{"label"}},
			}},
			{ID: "r_two", Input: "r_one", Ops: []ingest.Op{
				{Op: ingest.OpSelectRename, Columns: []string{"id", "last", "label"}, Rename: map[string]string{"last": "surname"}},
			}},
		},
		Feeds: []ingest.Feed{{ID: "f_a", Dataset: "r_two", ObjectType: "Person", Basis: "declared",
			Attributes: []ingest.AttrMap{{Attribute: "name", Column: "surname"}, {Attribute: "tag", Column: "label"}}}},
	}
	g := lineage.Build(lineage.Input{Sources: []lineage.SourceDoc{{ItemID: "item-src", Source: src}},
		Mappings: []lineage.MappingDoc{{ItemID: "item-map", Mapping: m, SourceID: "src_a"}}})
	im, err := g.WhatDepends(lineage.Target{Kind: lineage.TargetColumn, Source: "src_a", Dataset: "ds_a", Column: "full_name"}, lineage.ActionDelete)
	if err != nil || len(im.Types) != 1 || !slices.Equal(im.Types[0].Attributes, []string{"name"}) {
		t.Errorf("what a split column reaches: %+v %v", im, err)
	}
	im, err = g.WhatDepends(lineage.Target{Kind: lineage.TargetColumn, Source: "src_a", Dataset: "ds_a", Column: "code"}, lineage.ActionModify)
	if err != nil || len(im.Types) != 1 || !slices.Equal(im.Types[0].Attributes, []string{"tag"}) {
		t.Errorf("what a joined column reaches: %+v %v", im, err)
	}
	im, err = g.WhatDepends(lineage.Target{Kind: lineage.TargetColumn, Source: "src_a", Dataset: "ds_a", Column: "id"}, lineage.ActionModify)
	if err != nil || len(im.Types) != 0 {
		t.Errorf("a column no feed reads reaches types: %+v %v", im.Types, err)
	}
	res, err := g.Trace(lineage.TraceQuery{SourceRef: "src_a/ds_a/1", ObjectType: "Person", Attribute: "name"})
	if err != nil || len(res.Rules) != 1 || len(res.Rules[0].Refinements) != 2 {
		t.Fatalf("the trace: %+v %v", res, err)
	}
	if one, two := res.Rules[0].Refinements[0].Ops[0], res.Rules[0].Refinements[1].Ops[0]; one.AffectsValue || !two.AffectsValue {
		t.Errorf("the operations that make the value: %+v %+v", one, two)
	}
}

// [REQ-478] a mapping that reads the datasets of two sources is two slices of one mapping: the graph follows each slice into its own source, and the
// columns of either source reach the types made of them.
func TestGraphFollowsAMappingOfSeveralSources(t *testing.T) {
	srcA := ingest.Source{ID: "src_a", Adapter: "file", Datasets: []ingest.Dataset{{ID: "ds_servers", NaturalKey: []string{"asset_id"}, Columns: cols("asset_id", "hostname")}}}
	srcB := ingest.Source{ID: "src_b", Adapter: "file", Datasets: []ingest.Dataset{{ID: "ds_racks", NaturalKey: []string{"rack_id"}, Columns: cols("rack_id", "label")}}}
	sliceA := ingest.Mapping{ID: "m_x", Feeds: []ingest.Feed{{ID: "f_servers", Dataset: "ds_servers", ObjectType: "PhysicalServer", Basis: "configured", CreatesObjects: true,
		Attributes: []ingest.AttrMap{{Attribute: "name", Column: "hostname"}},
		Identity:   []ingest.IdentityMap{{Components: []ingest.KeyComponent{{Property: "asset_id", Column: "asset_id"}}}}}}}
	sliceB := ingest.Mapping{ID: "m_x", Feeds: []ingest.Feed{{ID: "f_racks", Dataset: "ds_racks", ObjectType: "Rack", Basis: "configured", CreatesObjects: true,
		Attributes: []ingest.AttrMap{{Attribute: "name", Column: "label"}},
		Identity:   []ingest.IdentityMap{{Components: []ingest.KeyComponent{{Property: "rack_id", Column: "rack_id"}}}}}}}
	g := lineage.Build(lineage.Input{SetNo: 1, SetHash: "h",
		Sources: []lineage.SourceDoc{{ItemID: "item-a", Source: srcA}, {ItemID: "item-b", Source: srcB}},
		Mappings: []lineage.MappingDoc{{ItemID: "item-map", Mapping: sliceA, SourceID: "src_a"},
			{ItemID: "item-map", Mapping: sliceB, SourceID: "src_b"}}})
	for _, c := range []struct{ node, want string }{
		{"column:src_a/ds_servers/hostname", "attribute:PhysicalServer.name"},
		{"column:src_b/ds_racks/label", "attribute:Rack.name"},
	} {
		nodes, _, err := g.Walk(lineage.Start{NodeID: c.node}, lineage.Down)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, n := range nodes {
			ids = append(ids, n.ID)
		}
		if !slices.Contains(ids, c.want) {
			t.Errorf("%s does not reach %s: %v", c.node, c.want, ids)
		}
	}
	for _, c := range []struct{ source, dataset, typ string }{{"src_a", "ds_servers", "PhysicalServer"}, {"src_b", "ds_racks", "Rack"}} {
		im, err := g.WhatDepends(lineage.Target{Kind: lineage.TargetDataset, Source: c.source, Dataset: c.dataset}, lineage.ActionRetire)
		if err != nil {
			t.Fatal(err)
		}
		if len(im.Types) != 1 || im.Types[0].Name != c.typ || dependent(t, im, "item-map").Class != lineage.ClassWillBreak {
			t.Errorf("the dataset %s/%s reaches %+v", c.source, c.dataset, im.Types)
		}
	}
}

// [REQ-592] [REQ-600] [ADR-0208] the saved queries and the edge definitions are nodes of the lineage, read from the types their text names; a saved query is read from the
// edge definitions whose views it names; a retired type breaks them, and a change of an edge definition may change the queries that read it.
func TestSavedQueriesAndEdgeDefinitionsAreInTheLineage(t *testing.T) {
	src := ingest.Source{ID: "src_inventory", Adapter: "file", Datasets: []ingest.Dataset{{ID: "ds_racks", NaturalKey: []string{"rack_id"}, Columns: cols("rack_id", "label")}}}
	m := ingest.Mapping{ID: "src_inventory", Feeds: []ingest.Feed{{ID: "f_racks", Dataset: "ds_racks", ObjectType: "Rack", Basis: "configured", CreatesObjects: true,
		Attributes: []ingest.AttrMap{{Attribute: "name", Column: "label"}}, Identity: []ingest.IdentityMap{{Components: []ingest.KeyComponent{{Property: "rack_id", Column: "rack_id"}}}}}}}
	g := lineage.Build(lineage.Input{SetNo: 1, SetHash: "h",
		Sources:  []lineage.SourceDoc{{ItemID: "item-src", Source: src}},
		Mappings: []lineage.MappingDoc{{ItemID: "item-map", Mapping: m, SourceID: "src_inventory"}},
		Queries: []lineage.QueryDoc{
			{ItemID: "ed.next-rack", Kind: "edge_definition", Edge: true, Name: "next-rack", Types: []string{"Rack"}},
			{ItemID: "sq.racks", Kind: "saved_query", Name: "racks", Types: []string{"Rack"}},
			{ItemID: "sq.chain", Kind: "saved_query", Name: "chain", Edges: []string{"next-rack"}},
			{ItemID: "sq.lost", Kind: "saved_query", Name: "lost", Edges: []string{"no-such-edge"}},
		}})
	nodes, edges, err := g.Walk(lineage.Start{ItemID: "sq.chain"}, lineage.Up)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	for _, want := range []string{"saved_query:chain", "edge_definition:next-rack", "type:Rack", "feed:f_racks"} {
		if !slices.Contains(ids, want) {
			t.Errorf("%s is not upstream of the saved query: %v", want, ids)
		}
	}
	reads := map[string]bool{}
	for _, e := range edges {
		if e.Kind == lineage.EdgeReads && e.Via != "" {
			reads[e.From+">"+e.To] = true
		}
	}
	if !reads["type:Rack>edge_definition:next-rack"] || !reads["edge_definition:next-rack>saved_query:chain"] {
		t.Errorf("the reads of the queries: %v", reads)
	}
	if n, ok := g.Node("saved_query:chain"); !ok || n.Kind != lineage.NodeSavedQuery || n.ItemID != "sq.chain" {
		t.Errorf("the node of a saved query: %+v", n)
	}
	if _, ok := g.Node("saved_query:lost"); !ok {
		t.Error("a saved query that names a view that is not an edge definition is still a node")
	}
	im, err := g.WhatDepends(lineage.Target{Kind: lineage.TargetType, ObjectType: "Rack"}, lineage.ActionRetire)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{"sq.racks", "ed.next-rack", "sq.chain", "item-map"} {
		if d := dependent(t, im, item); d.Class != lineage.ClassWillBreak {
			t.Errorf("%s of a retired type = %+v", item, d)
		}
	}
	im, err = g.WhatDepends(lineage.Target{Kind: lineage.TargetItem, ItemID: "ed.next-rack"}, lineage.ActionModify)
	if err != nil || dependent(t, im, "sq.chain").Class != lineage.ClassMayChange {
		t.Errorf("a changed edge definition reaches the saved query that reads it: %+v %v", im, err)
	}
	im, err = g.WhatDepends(lineage.Target{Kind: lineage.TargetItem, ItemID: "ed.next-rack"}, lineage.ActionDelete)
	if err != nil || dependent(t, im, "sq.chain").Class != lineage.ClassWillBreak {
		t.Errorf("a deleted edge definition breaks the saved query that reads it: %+v %v", im, err)
	}
}

// [REQ-1283] [ADR-0219] an objective and a rule of the alerts are nodes of the lineage, read from what they are about and a rule from its objective: a type that is
// retired or deleted breaks the objective and the rule behind it, a modification only may change them, and a thing that is not in the graph gives no edge.
func TestObjectivesAndAlertRulesAreInTheLineage(t *testing.T) {
	src := ingest.Source{ID: "src_inventory", Adapter: "file", Datasets: []ingest.Dataset{{ID: "ds_racks", NaturalKey: []string{"rack_id"}, Columns: cols("rack_id", "label")}}}
	m := ingest.Mapping{ID: "src_inventory", Feeds: []ingest.Feed{{ID: "f_racks", Dataset: "ds_racks", ObjectType: "Rack", Basis: "configured", CreatesObjects: true,
		Attributes: []ingest.AttrMap{{Attribute: "name", Column: "label"}}, Identity: []ingest.IdentityMap{{Components: []ingest.KeyComponent{{Property: "rack_id", Column: "rack_id"}}}}}}}
	g := lineage.Build(lineage.Input{SetNo: 1, SetHash: "h",
		Sources:  []lineage.SourceDoc{{ItemID: "item-src", Source: src}},
		Mappings: []lineage.MappingDoc{{ItemID: "item-map", Mapping: m, SourceID: "src_inventory"}},
		Monitors: []lineage.MonitorDoc{
			{ItemID: "ob.racks", Kind: "objective", Name: "racks-filled", Targets: []string{"type:Rack"}},
			{ItemID: "ob.lost", Kind: "objective", Name: "lost", Targets: []string{"type:NoSuchType"}},
			{ItemID: "ar.racks", Kind: "alert_rule", Alert: true, Name: "racks-late", Objective: "racks-filled"},
		}})
	for _, id := range []string{"objective:racks-filled", "alert_rule:racks-late", "objective:lost"} {
		if !g.HasNode(id) {
			t.Fatalf("%s is not a node", id)
		}
	}
	if n, ok := g.Node("objective:racks-filled"); !ok || n.Kind != lineage.NodeObjective || n.ItemID != "ob.racks" {
		t.Errorf("the node of an objective: %+v", n)
	}
	nodes, _, err := g.Walk(lineage.Start{ItemID: "ar.racks"}, lineage.Up)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	for _, want := range []string{"objective:racks-filled", "type:Rack", "feed:f_racks"} {
		if !slices.Contains(ids, want) {
			t.Errorf("%s is not upstream of the rule: %v", want, ids)
		}
	}
	retire, err := g.WhatDepends(lineage.Target{Kind: lineage.TargetType, ObjectType: "Rack"}, lineage.ActionRetire)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{"ob.racks", "ar.racks"} {
		if d := dependent(t, retire, item); d.Class != lineage.ClassWillBreak {
			t.Errorf("%s of a retired type = %+v", item, d)
		}
	}
	modify, err := g.WhatDepends(lineage.Target{Kind: lineage.TargetType, ObjectType: "Rack"}, lineage.ActionModify)
	if err != nil || dependent(t, modify, "ob.racks").Class != lineage.ClassMayChange {
		t.Errorf("a modified type may change the objective: %+v %v", modify, err)
	}
	for _, d := range retire.Depends {
		if d.ItemID == "ob.lost" {
			t.Errorf("an objective about a type the graph does not have is not read from anything: %+v", d)
		}
	}
}
