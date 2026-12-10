package observe

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/lineage"
)

// SampleDefinitions is a made-up definition world for the tests of the units that read the health but may not import the ingestion or the lineage
// (kgread, the REST adapter): two sources, one that makes Rack and one that makes PhysicalServer, each with one dataset and one feed. The objectives are the
// ones given. It is example data and is never used by a server.
func SampleDefinitions(objectives ...Objective) Definitions {
	return sampleDefs{g: sampleLineage(), objs: objectives}
}

type sampleDefs struct {
	g    *lineage.Graph
	objs []Objective
}

func (d sampleDefs) Lineage(context.Context) (*lineage.Graph, error) { return d.g, nil }
func (d sampleDefs) Sources(context.Context) ([]SourceInfo, error)   { return nil, nil }
func (d sampleDefs) Objectives(context.Context) ([]Objective, error) { return d.objs, nil }

func sampleLineage() *lineage.Graph {
	cols := func(names ...string) []ingest.Column {
		out := make([]ingest.Column, 0, len(names))
		for _, n := range names {
			out = append(out, ingest.Column{Name: n})
		}
		return out
	}
	one := func(src, ds, feed, typ, key, label string) (ingest.Source, ingest.Mapping) {
		s := ingest.Source{ID: src, Adapter: "file", Datasets: []ingest.Dataset{{ID: ds, NaturalKey: []string{key}, Columns: cols(key, label)}}}
		m := ingest.Mapping{ID: src, Feeds: []ingest.Feed{{ID: feed, Dataset: ds, ObjectType: typ, Basis: "configured", CreatesObjects: true,
			Attributes: []ingest.AttrMap{{Attribute: "name", Column: label}},
			Identity:   []ingest.IdentityMap{{Components: []ingest.KeyComponent{{Property: key, Column: key}}}}}}}
		return s, m
	}
	racks, m1 := one("src_racks", "ds_racks", "f_racks", "Rack", "rack_id", "label")
	servers, m2 := one("src_servers", "ds_servers", "f_servers", "PhysicalServer", "asset_id", "hostname")
	return lineage.Build(lineage.Input{SetNo: 1, SetHash: "h",
		Sources:  []lineage.SourceDoc{{ItemID: "i1", Source: racks}, {ItemID: "i2", Source: servers}},
		Mappings: []lineage.MappingDoc{{ItemID: "i3", Mapping: m1, SourceID: "src_racks"}, {ItemID: "i4", Mapping: m2, SourceID: "src_servers"}}})
}
