package falkorsink_test

import (
	"reflect"
	"sort"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The shape of the graph is a public contract (docs/design-docs/falkordb-graph-schema.md): the labels, the relationship types, the names of the
// properties of each, the indexes and the meta node of an export of the fixture are fixed here. A change of any of them goes with a new
// SchemaVersion and a change of the document, and this test is where it is made on purpose.
//
// [REQ-1177]
func TestTheShapeOfTheGraphIsFixed(t *testing.T) {
	r := newRig(t)
	r.apply(r.fx.World(1, 2, 2))
	r.must(false)
	nodeProps, relProps := map[string]map[string]bool{}, map[string]map[string]bool{}
	for _, n := range r.fake.Nodes("praxium_main") {
		if nodeProps[n.Label] == nil {
			nodeProps[n.Label] = map[string]bool{}
		}
		for k := range n.Props {
			nodeProps[n.Label][k] = true
		}
	}
	for _, rel := range r.fake.Rels("praxium_main") {
		if relProps[rel.Type] == nil {
			relProps[rel.Type] = map[string]bool{}
		}
		for k := range rel.Props {
			relProps[rel.Type][k] = true
		}
	}
	nodes := map[string][]string{}
	for l, ps := range nodeProps {
		nodes[l] = sortedKeys(ps)
	}
	rels := map[string][]string{}
	for l, ps := range relProps {
		rels[l] = sortedKeys(ps)
	}
	wantNodes := map[string][]string{
		"PhysicalServer": {"model", "power_state", "praxium_id", "praxium_name"},
		"Rack":           {"praxium_id", "praxium_name"},
		"Site":           {"address", "praxium_id", "praxium_name"},
	}
	wantRels := map[string][]string{"LOCATED_IN": {"praxium_id"}, "MOUNTED_IN": {"position_u", "praxium_id"}}
	wantIndexes := map[string][]string{
		"PhysicalServer": {"manufacturer", "praxium_id", "praxium_name", "serial_number", "system_uuid"},
		"Rack":           {"asset_tag", "name", "praxium_id", "praxium_name", "rack_serial"},
		"Site":           {"praxium_id", "praxium_name", "site_code"},
	}
	if !reflect.DeepEqual(nodes, wantNodes) || !reflect.DeepEqual(rels, wantRels) || !reflect.DeepEqual(r.fake.Indexes("praxium_main"), wantIndexes) {
		t.Fatalf("the shape of the graph changed (bump SchemaVersion and the document):\nnodes %v\nrelationships %v\nindexes %v", nodes, rels, r.fake.Indexes("praxium_main"))
	}
	meta := r.fake.Meta("praxium_main")
	if got := sortedKeys(meta); !reflect.DeepEqual(got, []string{"applied_seq", "copied_hash", "generation", "kg", "kg_version_id", "loaded_at", "max_sensitivity", "praxium_id", "schema_version"}) {
		t.Fatalf("the meta node has %v", got)
	}
	if falkorsink.SchemaVersion != 1 || meta["schema_version"] != int64(1) || meta["kg"] != "main" || meta["max_sensitivity"] != "open" || meta["applied_seq"] != int64(1) {
		t.Fatalf("the meta node is %v", meta)
	}
}

// The meta node is written after the data, when something changed: the first load, a change after it, and a load again; a copy that finds nothing
// new writes nothing, so the meta node keeps the change number it says. A type named like the meta node is refused.
//
// [REQ-1178] [REQ-1179]
func TestTheMetaNodeSaysUpToWhichChangeTheGraphIsLoaded(t *testing.T) {
	r := newRig(t)
	r.apply(r.fx.World(1, 1, 1))
	out := r.must(false)
	meta := r.fake.Meta("praxium_main")
	if meta["applied_seq"] != out.Seq || meta["kg"] != "main" || meta["loaded_at"] != "2030-01-01T00:00:00Z" {
		t.Fatalf("after the first load: %v %+v", meta, out)
	}
	before := r.queries()
	if r.must(false); r.queries() != before {
		t.Fatal("a copy that finds nothing new writes nothing, the meta node included")
	}
	r.apply(graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", Objects: []graph.ObjectUpsert{r.fx.Server("SN-000000", "M2")}})
	out = r.must(false)
	if got := r.fake.Meta("praxium_main")["applied_seq"]; got != out.Seq || out.Seq <= meta["applied_seq"].(int64) {
		t.Fatalf("after a change: %v %+v", got, out)
	}
	r.must(true)
	if r.fake.Meta("praxium_main") == nil || len(r.fake.Nodes("praxium_main")) != 3 {
		t.Fatal("a load again leaves the meta node and the nodes of the KG")
	}
	if got := countLog(r, "GRAPH.QUERY", "PraxiumGraph"); got < 3 {
		t.Fatalf("the meta node was written %d times", got)
	}
}

// What a property of a higher sensitivity is: copied only up to the highest sensitivity the graph store may hold, and the meta node says it.
//
// [REQ-1180]
func TestTheHighestSensitivityThatIsCopiedIsTheOneOfTheStore(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	for max, want := range map[model.Sensitivity][]bool{"": {true, false, false}, model.SensitivityOpen: {true, false, false},
		model.SensitivityRestricted: {true, true, false}, model.SensitivityConfidential: {true, true, true}} {
		got := falkorsink.PropertiesCopied(reg, max, []model.Sensitivity{model.SensitivityOpen, model.SensitivityRestricted, model.SensitivityConfidential})
		if !reflect.DeepEqual(got, want) {
			t.Errorf("max %q copies %v, want %v", max, got, want)
		}
	}
	r := newRig(t)
	r.ex.MaxSensitivity = model.SensitivityRestricted
	r.apply(r.fx.World(1, 1, 1))
	r.must(false)
	if got := r.fake.Meta("praxium_main")["max_sensitivity"]; got != "restricted" {
		t.Fatalf("the meta node says %v", got)
	}
}

// registryWithSensitivity is the standard model with the property of an attribute number given another sensitivity, as an overlay or a change of the model
// would make it.
func registryWithSensitivity(t *testing.T, attr int, sens model.Sensitivity) (*model.Registry, string) {
	t.Helper()
	base, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	ref, ok := base.PropertyByNo(attr)
	if !ok {
		t.Fatalf("no property of the number %d", attr)
	}
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	defs = defs.Clone()
	set := func(props []model.Property) {
		for i := range props {
			if props[i].ID == ref.Property.ID {
				props[i].Sensitivity = sens
			} else {
				// the standard model has confidential properties since ADR-0243; this test is about one property, so the others stay open
				props[i].Sensitivity = model.SensitivityOpen
			}
		}
	}
	for i := range defs.ObjectTypes {
		set(defs.ObjectTypes[i].Properties)
	}
	for i := range defs.Traits {
		set(defs.Traits[i].Properties)
	}
	reg, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	return reg, ref.Property.Name
}

func countNodesWith(r *rig, prop string) int {
	n := 0
	for _, node := range r.fake.Nodes("praxium_main") {
		if _, ok := node.Props[prop]; ok {
			n++
		}
	}
	return n
}

// A property whose sensitivity is raised above the limit of the store by the model (an overlay, a change of the standard model) changes no object, so the
// changes of the KG after the change number do not carry it; the values that were copied would stay in the graph. The graph keeps a hash of the set of
// properties it was loaded with in its meta node, and a copy that finds another set loads the graph again: the values are gone after it, and come back
// when the property is lowered again. A copy where the set is the same sends only the changes.
//
// [REQ-1184]
func TestAPropertyRaisedAboveTheLimitByTheModelLeavesTheGraphAtTheNextCopy(t *testing.T) {
	r := newRig(t)
	r.apply(r.fx.World(1, 1, 1))
	r.must(false)
	_, name := registryWithSensitivity(t, graph.AttrServerModel, model.SensitivityOpen)
	if countNodesWith(r, name) == 0 {
		t.Fatalf("the fixture copies %q at first: the test would prove nothing", name)
	}
	if out := r.must(false); out.Full {
		t.Fatal("a copy where nothing changed loads the graph again")
	}
	raised, _ := registryWithSensitivity(t, graph.AttrServerModel, model.SensitivityRestricted)
	r.ex.Registry = func() *model.Registry { return raised }
	if out := r.must(false); !out.Full {
		t.Fatal("a property raised above the limit must load the graph again")
	}
	if n := countNodesWith(r, name); n != 0 {
		t.Fatalf("%d nodes still hold %q, a property above the limit", n, name)
	}
	if out := r.must(false); out.Full {
		t.Fatal("the next copy loads the graph again once more")
	}
	lowered, _ := registryWithSensitivity(t, graph.AttrServerModel, model.SensitivityOpen)
	r.ex.Registry = func() *model.Registry { return lowered }
	if out := r.must(false); !out.Full || countNodesWith(r, name) == 0 {
		t.Fatalf("a property lowered under the limit comes into the graph at the next copy: %v", out)
	}
	// the level of the store is the same kind of change
	r.ex.MaxSensitivity = model.SensitivityConfidential
	r.ex.Registry = func() *model.Registry { return raised }
	if out := r.must(false); out.Full || countNodesWith(r, name) == 0 {
		t.Fatalf("a store raised to hold the property it holds already changes nothing: %v", out)
	}
	r.ex.MaxSensitivity = model.SensitivityOpen
	if out := r.must(false); !out.Full || countNodesWith(r, name) != 0 {
		t.Fatalf("a store lowered under the property takes it out of the graph: %v", out)
	}
}
