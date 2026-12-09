package observe_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The tests run over a made-up set of definitions: a source of two datasets, a refinement, two feeds and a link type (the names are invented).

var epoch = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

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
	other := ingest.Source{ID: "src_metrics", Adapter: "file", Datasets: []ingest.Dataset{{ID: "ds_state", NaturalKey: []string{"asset_id"}, Columns: cols("asset_id", "state")}}}
	m := ingest.Mapping{ID: "src_inventory",
		Refinements: []ingest.Refinement{{ID: "r_active", Input: "ds_servers", Ops: []ingest.Op{{Op: ingest.OpFilter, Column: "status", In: []string{"active"}}}}},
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
	m2 := ingest.Mapping{ID: "src_metrics", Feeds: []ingest.Feed{{ID: "f_state", Dataset: "ds_state", ObjectType: "PhysicalServer", Basis: "observed",
		Attributes: []ingest.AttrMap{{Attribute: "oper_state", Column: "state"}}, Identity: []ingest.IdentityMap{{Components: []ingest.KeyComponent{{Property: "asset_id", Column: "asset_id"}}}}}}}
	return lineage.Build(lineage.Input{SetNo: 3, SetHash: "h",
		Sources:  []lineage.SourceDoc{{ItemID: "item-src", Source: src}, {ItemID: "item-src2", Source: other}},
		Mappings: []lineage.MappingDoc{{ItemID: "item-map", Mapping: m, SourceID: "src_inventory"}, {ItemID: "item-map2", Mapping: m2, SourceID: "src_metrics"}}})
}

// defs is observe.Definitions over fixed values.
type defs struct {
	g       *lineage.Graph
	sources []observe.SourceInfo
	objs    []observe.Objective
}

func (d *defs) Lineage(context.Context) (*lineage.Graph, error)         { return d.g, nil }
func (d *defs) Sources(context.Context) ([]observe.SourceInfo, error)   { return d.sources, nil }
func (d *defs) Objectives(context.Context) ([]observe.Objective, error) { return d.objs, nil }

// kgs is observe.KGs over one KG.
type kgs struct{ kg graph.KG }

func (k kgs) GetKG(_ context.Context, ref string) (graph.KG, error) {
	if ref == graph.MainAlias || ref == k.kg.Name || ref == k.kg.ID.String() {
		return k.kg, nil
	}
	return graph.KG{}, kernel.Errorf(kernel.CodeNotFound, "no KG %s", ref)
}

func theKG(t *testing.T) graph.KG {
	t.Helper()
	id, err := kernel.ParseID[graph.KGKind]("kg-test-1")
	if err != nil {
		t.Fatal(err)
	}
	return graph.KG{ID: id, Name: "main"}
}

// report is the report of a run that read both datasets of src_inventory whole.
func report(records int, problems int) ingest.RunReport {
	return ingest.RunReport{
		Datasets: []ingest.ReportDataset{
			{Dataset: "ds_servers", Records: records, Coverage: string(ingest.CoverageComplete), Fates: &ingest.ReportFates{Used: records - problems, Problem: problems}},
			{Dataset: "ds_racks", Records: 5, Coverage: string(ingest.CoverageComplete), Fates: &ingest.ReportFates{Used: 5}},
		},
		Coverage: ingest.ReportCoverage{Complete: 2},
		Problems: []ingest.ReportCount{{Code: "source_conflict", Count: problems}},
		Diff: ingest.ReportDiff{Tally: []ingest.ReportTally{
			{Kind: ingest.DiffObject, Type: "PhysicalServer", Change: ingest.DiffAdded, Rows: records},
			{Kind: ingest.DiffLink, Type: "installed_in", Change: ingest.DiffAdded, Rows: records},
			{Kind: ingest.DiffObject, Type: "Rack", Change: ingest.DiffRetired, Rows: 1},
		}},
	}
}

func succeeded(run int64, source string, at time.Time, r ingest.RunReport) observe.RunFacts {
	return observe.RunFacts{Run: run, KG: "kg-test-1", Source: source, Stage: ingest.RunSucceeded, Started: at.Add(-time.Minute), Ended: at, Set: 3, Report: r,
		Times: []ingest.ReportTime{{Step: "receive", Millis: 1500}}}
}

func failed(run int64, source string, at time.Time) observe.RunFacts {
	return observe.RunFacts{Run: run, KG: "kg-test-1", Source: source, Stage: ingest.RunFailed, Class: ingest.EndTransient, Code: "source_unreachable", Started: at.Add(-time.Second), Ended: at, Set: 3}
}

func healthOf(t *testing.T, rows []observe.Health, kind, id string) observe.Health {
	t.Helper()
	for _, r := range rows {
		if r.Kind == kind && r.ID == id {
			return r
		}
	}
	t.Fatalf("no health of %s %s among %d rows", kind, id, len(rows))
	return observe.Health{}
}
