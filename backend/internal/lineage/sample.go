package lineage

import "github.com/ysk6506/praxium/backend/internal/ingest"

// SampleGraph is the lineage of a made-up definition set: a source of one dataset with two columns, and a mapping that gives one of them
// to the name of a PhysicalServer. The tests of the routes use it in place of a service that holds definitions.
func SampleGraph(setNo int64, setHash string) *Graph {
	src := ingest.Source{ID: "src_inventory", Adapter: "file", Datasets: []ingest.Dataset{{ID: "ds_servers", NaturalKey: []string{"asset_id"},
		Columns: []ingest.Column{{Name: "asset_id"}, {Name: "hostname"}}}}}
	m := ingest.Mapping{ID: "src_inventory", Feeds: []ingest.Feed{{ID: "f_servers", Dataset: "ds_servers", ObjectType: "PhysicalServer", Basis: "configured",
		Attributes: []ingest.AttrMap{{Attribute: "name", Column: "hostname", Rank: 1}}}}}
	return Build(Input{SetNo: setNo, SetHash: setHash, Sources: []SourceDoc{{ItemID: "item-0000000000000001", Source: src}},
		Mappings: []MappingDoc{{ItemID: "item-0000000000000002", Mapping: m, SourceID: "src_inventory"}}})
}
