package ingest

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The definition set of each source of a bundle (ADR-0235). Every helper here starts with pss.

const pssRackSource = `{"id":"src_pss_racks","name":"racks","adapter":"file","datasets":[
 {"id":"ds_racks","name":"the racks","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id","note":"a tag"},{"name":"rack_name"},{"name":"total_u"}]}]}`

const pssRackMapping = `{"feeds":[
 {"id":"f_rack","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_name"},{"attribute":"total_u","column":"total_u"},{"attribute":"asset_tag","column":"asset_id"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"asset_id"}],"priority":1}]}]}`

const pssVMSource = `{"id":"src_pss_vms","adapter":"file","datasets":[
 {"id":"ds_vms","parser":"json_lines","natural_key":["uuid"],"columns":[{"name":"uuid","paths":["instance_uuid"]},{"name":"name"},{"name":"vcpu","paths":["cpu"]}]}]}`

const pssVMMapping = `{"feeds":[
 {"id":"f_vm","dataset":"ds_vms","object_type":"VirtualMachine","creates_objects":true,"retires_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"name"},{"attribute":"vcpu_count","column":"vcpu"}],
  "identity":[{"scheme":"vm_instance_uuid","column":"uuid","priority":1}]}]}`

// pssServerSource reads servers and the racks they are in: a source that makes no rack, with a link to the type of the racks.
const pssServerSource = `{"id":"src_pss_servers","adapter":"file","datasets":[
 {"id":"ds_servers","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"rack_asset_id"}]},
 {"id":"ds_rack_refs","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"}]}]}`

const pssServerMapping = `{"feeds":[
 {"id":"f_server","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"retires_objects":true,"basis":"observed",
  "attributes":[{"attribute":"serial_number","column":"serial"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_rack_ref","dataset":"ds_rack_refs","object_type":"Rack","basis":"declared",
  "attributes":[{"attribute":"asset_tag","column":"asset_id"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"asset_id"}],"priority":1}]}],
"links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_server","columns":["rack_asset_id"]},"to":{"feed":"f_rack_ref","columns":["asset_id"]},"condition":"same_key","basis":"declared"}]}`

func pssPlan(t *testing.T, reg *model.Registry, source, mapping string) *Plan {
	t.Helper()
	s, err := ParseSource(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseMapping(strings.NewReader(mapping))
	if err != nil {
		t.Fatal(err)
	}
	p, err := CompileScale(reg, s, m)
	if err != nil {
		t.Fatalf("compile %s: %v", s.ID, err)
	}
	return p
}

// pssSets is the sets of the sources of a bundle of the racks (1), the virtual machines (2) and the servers (3), by number.
func pssSets(t *testing.T, reg *model.Registry, racks, vms, servers [2]string) (*PlanBundle, [3]kernel.Hash) {
	t.Helper()
	b, err := NewPlanBundle(map[int64]*Plan{
		1: pssPlan(t, reg, racks[0], racks[1]), 2: pssPlan(t, reg, vms[0], vms[1]), 3: pssPlan(t, reg, servers[0], servers[1])})
	if err != nil {
		t.Fatal(err)
	}
	return b, [3]kernel.Hash{b.SourceSet(1), b.SourceSet(2), b.SourceSet(3)}
}

func pssBase() ([2]string, [2]string, [2]string) {
	return [2]string{pssRackSource, pssRackMapping}, [2]string{pssVMSource, pssVMMapping}, [2]string{pssServerSource, pssServerMapping}
}

// pssDiffer is the numbers of the sources whose set is not the same in the two.
func pssDiffer(a, b [3]kernel.Hash) []int {
	var out []int
	for i := range a {
		if a[i] != b[i] {
			out = append(out, i+1)
		}
	}
	return out
}

func pssIs(t *testing.T, what string, got []int, want ...int) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: the sources %v have another set, wanted %v", what, got, want)
		return
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("%s: the sources %v have another set, wanted %v", what, got, want)
			return
		}
	}
}

// [REQ-1360]
func TestPssOnlyTheSourcesAChangeOfADefinitionReachesHaveAnotherSet(t *testing.T) {
	reg := sxRegistry(t)
	racks, vms, servers := pssBase()
	base, sets := pssSets(t, reg, racks, vms, servers)
	if sets[0] == sets[1] || sets[1] == sets[2] {
		t.Fatal("two sources have one set")
	}
	again, sets2 := pssSets(t, reg, racks, vms, servers)
	pssIs(t, "the same definitions", pssDiffer(sets, sets2))
	if again.DefinitionSet() != base.DefinitionSet() {
		t.Error("the same definitions are two sets of the bundle")
	}
	// the virtual machines' mapping: nothing else reads the type of its objects
	changed, sets3 := pssSets(t, reg, racks, [2]string{vms[0], strings.Replace(vms[1], `"observed"`, `"declared"`, 1)}, servers)
	pssIs(t, "a mapping of the virtual machines", pssDiffer(sets, sets3), 2)
	if changed.DefinitionSet() == base.DefinitionSet() {
		t.Error("a mapping that changed is the same set of the bundle")
	}
	// the racks' mapping: the servers' source has a feed and a link of the type of its objects, so its computation reads it as well
	_, sets4 := pssSets(t, reg, [2]string{racks[0], strings.Replace(racks[1], `"declared"`, `"observed"`, 1)}, vms, servers)
	pssIs(t, "a mapping of the racks", pssDiffer(sets, sets4), 1, 3)
	// the rank of the servers source puts it before or after the racks source where both give a value of a rack
	_, sets5 := pssSets(t, reg, racks, vms, [2]string{strings.Replace(servers[0], `"adapter":"file"`, `"adapter":"file","rank":2`, 1), servers[1]})
	pssIs(t, "the rank of the servers", pssDiffer(sets, sets5), 1, 3)
}

// [REQ-1361]
func TestPssWhatNoComputationReadsIsNotADefinition(t *testing.T) {
	reg := sxRegistry(t)
	racks, vms, servers := pssBase()
	base, sets := pssSets(t, reg, racks, vms, servers)
	relabel := func(s string, pairs ...string) string { return strings.NewReplacer(pairs...).Replace(s) }
	same := map[string][2]string{
		"the name of a source":      {relabel(racks[0], `"name":"racks"`, `"name":"the rack ledger"`), racks[1]},
		"the name of a dataset":     {relabel(racks[0], `"name":"the racks"`, `"name":"racks of the hall"`), racks[1]},
		"the note of a column":      {relabel(racks[0], `"note":"a tag"`, `"note":"the tag on the door"`), racks[1]},
		"a source that is stopped":  {relabel(racks[0], `"adapter":"file"`, `"adapter":"file","disabled":true`), racks[1]},
		"the id of the mapping":     {racks[0], relabel(racks[1], `{"feeds"`, `{"id":"map_racks","feeds"`)},
		"the schedule of a source":  {relabel(racks[0], `"adapter":"file"`, `"adapter":"file","schedule":{"every":"6h"}`), racks[1]},
		"the windows of the source": {relabel(racks[0], `"adapter":"file"`, `"adapter":"file","windows":[{"from":"01:00","to":"03:00"}]`), racks[1]},
	}
	for what, def := range same {
		b, got := pssSets(t, reg, def, vms, servers)
		pssIs(t, what, pssDiffer(sets, got))
		if b.DefinitionSet() != base.DefinitionSet() {
			t.Errorf("%s: another set of the bundle", what)
		}
	}
	// a column that is read another way is a change of the source
	_, got := pssSets(t, reg, [2]string{relabel(racks[0], `{"name":"total_u"}`, `{"name":"total_u","optional":true}`), racks[1]}, vms, servers)
	pssIs(t, "a column that is optional", pssDiffer(sets, got), 1, 3)
}

// pssModel is the standard model with the type given changed by edit.
func pssModel(t *testing.T, typ string, edit func(*model.ObjectType)) *model.Registry {
	t.Helper()
	defs := sxRegistry(t).Definitions()
	for i := range defs.ObjectTypes {
		if defs.ObjectTypes[i].ID.String() == typ {
			edit(&defs.ObjectTypes[i])
			reg, err := model.NewRegistry(defs)
			if err != nil {
				t.Fatalf("the model with %s changed: %v", typ, err)
			}
			return reg
		}
	}
	t.Fatalf("no type %s", typ)
	return nil
}

// pssFlipProperty makes a type require what its first property of its own did not, or not what it did.
func pssFlipProperty(t *testing.T) func(*model.ObjectType) {
	return func(ty *model.ObjectType) {
		if len(ty.Properties) == 0 {
			t.Fatalf("the type %s has no property of its own", ty.ID)
		}
		ty.Properties[0].Required = !ty.Properties[0].Required
	}
}

func pssTypeID(t *testing.T, name string) string {
	t.Helper()
	typ, ok := sxRegistry(t).ObjectTypeByName(name)
	if !ok {
		t.Fatalf("no type %s", name)
	}
	return typ.ID.String()
}

// [REQ-1362]
func TestPssAChangeOfATypeOfTheModelReachesTheSourcesThatReadTheTypeAndItsLinks(t *testing.T) {
	racks, vms, servers := pssBase()
	_, sets := pssSets(t, sxRegistry(t), racks, vms, servers)
	rack := pssTypeID(t, "Rack")
	// a property of the type of the racks: the racks' source makes the objects, the servers' source links to them
	reg := pssModel(t, rack, pssFlipProperty(t))
	_, got := pssSets(t, reg, racks, vms, servers)
	pssIs(t, "a property of the racks", pssDiffer(sets, got), 1, 3)
	// the description of the type is a label
	reg = pssModel(t, rack, func(ty *model.ObjectType) {
		ty.Description += " of a hall"
		ty.DisplayNames = map[string]string{"en": "a rack"}
	})
	_, got = pssSets(t, reg, racks, vms, servers)
	pssIs(t, "the description of the racks", pssDiffer(sets, got))
	// a type of the model that no source reads, and that none of the types they read is of the family of
	reg = pssModel(t, pssTypeID(t, "StorageClass"), pssFlipProperty(t))
	_, got = pssSets(t, reg, racks, vms, servers)
	pssIs(t, "a type no source reads", pssDiffer(sets, got))
}
