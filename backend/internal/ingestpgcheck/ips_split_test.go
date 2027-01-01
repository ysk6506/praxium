package ingestpgcheck

import (
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The input put in at once and the same input put in by several runs (REQ-636, ADR-0086): the KG has the same content, except in the known
// case that a later row connects two objects that earlier runs made apart, which only a merge could solve. Every helper, type and
// constant here starts with ips.

const (
	ipsRackSource = `{"id":"src_ledger_a","name":"ledger a","adapter":"file","datasets":[
 {"id":"ds_racks","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"rack_name"},{"name":"total_u"}]},
 {"id":"ds_servers","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial","paths":["serial_number","serial_no"]},{"name":"manufacturer"},{"name":"rack_asset_id"},{"name":"power_state"}]}]}`
	ipsRackMapping = `{"feeds":[
 {"id":"f_rack","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_name"},{"attribute":"total_u","column":"total_u"},{"attribute":"asset_tag","column":"asset_id"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"asset_id"}],"priority":1}]},
 {"id":"f_server","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"retires_objects":true,"basis":"observed",
  "attributes":[{"attribute":"serial_number","column":"serial"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"power_state","column":"power_state"},{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}],
"links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_server","columns":["rack_asset_id"]},"to":{"feed":"f_rack","columns":["asset_id"]},"condition":"same_key","basis":"declared"}]}`
	ipsVMSource = `{"id":"src_ledger_b","name":"ledger b","adapter":"file","datasets":[
 {"id":"ds_vms","parser":"json_lines","natural_key":["uuid"],"columns":[{"name":"uuid","paths":["instance_uuid"]},{"name":"name"},{"name":"vcpu","paths":["cpu"]}]}]}`
	ipsVMMapping = `{"feeds":[
 {"id":"f_vm","dataset":"ds_vms","object_type":"VirtualMachine","creates_objects":true,"retires_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"name"},{"attribute":"vcpu_count","column":"vcpu"}],
  "identity":[{"scheme":"vm_instance_uuid","column":"uuid","priority":1}]}]}`
)

var ipsSliceFiles = ipcFiles{
	"ds_racks":   "asset_id,rack_name,total_u\nRK1,rack-a,42\nRK2,rack-b,45\n",
	"ds_servers": "asset_id,serial_no,manufacturer,rack_asset_id,power_state\nSV1,sn100,Zorvane,RK1,on\nSV2,sn200,Zorvane,RK2,off\n",
	"ds_vms":     `{"instance_uuid":"vm-1","name":"vm-one","cpu":4}` + "\n" + `{"instance_uuid":"vm-2","name":"vm-two","cpu":null}` + "\n",
}

// [REQ-636]
func TestIpsTheSameFilesPutInAtOnceAndPutInByTwoSourcesInTwoRunsMakeTheSameKG(t *testing.T) {
	whole := ipcOpen(t)
	ipcSucceeded(whole, ipcAttach(whole, ipcSliceSource, ipcSliceMapping), ipsSliceFiles)
	want := ipcView(whole, whole.kg.ID)

	split := ipcOpen(t)
	racks := ipcAttach(split, ipsRackSource, ipsRackMapping)
	vms := ipcAttach(split, ipsVMSource, ipsVMMapping)
	ipcSucceeded(split, racks, ipcFiles{"ds_racks": ipsSliceFiles["ds_racks"], "ds_servers": ipsSliceFiles["ds_servers"]})
	if _, err := split.clock.Advance(13 * 60 * 60 * 1e9); err != nil {
		t.Fatal(err)
	}
	ipcSucceeded(split, vms, ipcFiles{"ds_vms": ipsSliceFiles["ds_vms"]}, ingest.GuardFirstApply)
	got := ipcView(split, split.kg.ID)
	if len(want.objects) != 6 || len(want.links) != 2 {
		t.Fatalf("the whole input made %d objects and %d links, wanted 6 and 2", len(want.objects), len(want.links))
	}
	if d := want.diff(got); len(d) != 0 {
		t.Errorf("the KG of the runs in two parts differs from the KG of the whole input: %v", d)
	}
	if d := got.diff(want); len(d) != 0 {
		t.Errorf("the whole input differs from the KG of the runs in two parts: %v", d)
	}
}

const (
	ipsKnownSource = `{"id":"src_{id}","name":"{id}","adapter":"file","datasets":[{DATASETS}]}`
	ipsDsX         = `{"id":"ds_x","parser":"csv","natural_key":["mac"],"columns":[{"name":"mac"}]}`
	ipsDsY         = `{"id":"ds_y","parser":"csv","natural_key":["serial"],"columns":[{"name":"serial"},{"name":"maker"}]}`
	ipsDsZ         = `{"id":"ds_z","parser":"csv","natural_key":["serial"],"columns":[{"name":"serial"},{"name":"maker"},{"name":"mac"}]}`
	ipsFeedX       = `{"id":"f_x","dataset":"ds_x","object_type":"PhysicalServer","creates_objects":true,"basis":"observed","attributes":[{"attribute":"name","column":"mac"}],
  "identity":[{"scheme":"bmc_mac","column":"mac","priority":1}]}`
	ipsFeedY = `{"id":"f_y","dataset":"ds_y","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"serial"},{"attribute":"manufacturer","column":"maker"},{"attribute":"serial_number","column":"serial"}],
  "identity":[{"components":[{"property":"manufacturer","column":"maker"},{"property":"serial_number","column":"serial"}],"priority":1}]}`
	ipsFeedZ = `{"id":"f_z","dataset":"ds_z","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"serial"},{"attribute":"manufacturer","column":"maker"},{"attribute":"serial_number","column":"serial"}],
  "identity":[{"scheme":"bmc_mac","column":"mac","priority":1},{"components":[{"property":"manufacturer","column":"maker"},{"property":"serial_number","column":"serial"}],"priority":2}]}`
)

var ipsKnownFiles = ipcFiles{"ds_x": "mac\n02:00:00:00:00:01\n", "ds_y": "serial,maker\nSN-9,Zorvane\n", "ds_z": "serial,maker,mac\nSN-9,Zorvane,02:00:00:00:00:01\n"}

// ipsKnown makes the source of the datasets and feeds given.
func ipsKnown(e *ipcEnv, id string, datasets, feeds []string) *ipcSource {
	src := strings.NewReplacer("{id}", id, "{DATASETS}", strings.Join(datasets, ",")).Replace(ipsKnownSource)
	return ipcAttach(e, src, `{"feeds":[`+strings.Join(feeds, ",")+`]}`)
}

// ipsServers is the servers of the KG that are open, by name, sorted.
func ipsServers(e *ipcEnv) []string {
	e.t.Helper()
	snap, err := e.pst.Snapshot(e.ctx, graph.ReadPoint{KG: e.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		e.t.Fatal(err)
	}
	rows, err := snap.ScanObjects(e.ctx, graph.ObjectID{}, 1<<20)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, o := range rows {
		ot, _ := e.reg.ObjectTypeByNo(o.TypeNo)
		if ot.Name == "PhysicalServer" && o.SeqTo == 0 {
			out = append(out, ipcValues(e, snap, o, ot)["name"])
		}
	}
	sort.Strings(out)
	return out
}

// The server that one source knows by its address and one by its maker and serial are two objects when each run came alone; a later row that has both gives the two
// keys together, no strong key of one method has two values, and so the records make them one (ADR-0266 decision 2), as one run of the three files does. The history
// tells the merge, which a decision of different takes back.
//
// [REQ-636]
func TestIpsARowThatConnectsTwoObjectsTheEarlierRunsMadeApartMergesThemAsOneRunOfTheSameFilesDoes(t *testing.T) {
	whole := ipcOpen(t)
	ipcSucceeded(whole, ipsKnown(whole, "all", []string{ipsDsX, ipsDsY, ipsDsZ}, []string{ipsFeedX, ipsFeedY, ipsFeedZ}), ipsKnownFiles)
	if got := ipsServers(whole); len(got) != 1 {
		t.Fatalf("the three files in one run made the servers %v, wanted one", got)
	}

	split := ipcOpen(t)
	x := ipsKnown(split, "x", []string{ipsDsX}, []string{ipsFeedX})
	y := ipsKnown(split, "y", []string{ipsDsY}, []string{ipsFeedY})
	z := ipsKnown(split, "z", []string{ipsDsZ}, []string{ipsFeedZ})
	// a run reads by the definitions of every source of the KG, as the server gives them to it
	ipsTogether(split, x, y, z)
	ipcSucceeded(split, x, ipcFiles{"ds_x": ipsKnownFiles["ds_x"]})
	ipcSucceeded(split, y, ipcFiles{"ds_y": ipsKnownFiles["ds_y"]}, ingest.GuardFirstApply)
	if got := ipsServers(split); len(got) != 2 {
		t.Fatalf("the two files that share nothing made the servers %v, wanted two", got)
	}
	res := ipcRun(split, z, ipcFiles{"ds_z": ipsKnownFiles["ds_z"]}, ingest.GuardFirstApply)
	// the two sources name the server differently, which the values tell
	if res.End.Stage != ingest.RunSucceeded || ipcProblems(res.Report) != "source_conflict=1" {
		t.Errorf("the third run ended as %s with the problems %s, wanted a success that tells one source conflict", res.End.Stage, ipcProblems(res.Report))
	}
	if got := ipsServers(split); len(got) != 1 {
		t.Errorf("after the row that has both keys the servers are %v, wanted one", got)
	}
	if got := ipsMergeCauses(split); got != "record" {
		t.Errorf("the merges of the history have the causes %q, wanted the one the records made", got)
	}
}

// ipsTogether gives each of the sources the bundle of the plans of all of them.
func ipsTogether(e *ipcEnv, sources ...*ipcSource) {
	e.t.Helper()
	plans := map[int64]*ingest.Plan{}
	for _, s := range sources {
		plans[s.ref.SrcNo] = s.plan
	}
	bundle, err := ingest.NewPlanBundle(plans)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, s := range sources {
		s.bundle = bundle
	}
}

// ipsMergeCauses are the causes of the merges of the history of the KG, sorted.
func ipsMergeCauses(e *ipcEnv) string {
	e.t.Helper()
	snap, err := e.pst.Snapshot(e.ctx, graph.ReadPoint{KG: e.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		e.t.Fatal(err)
	}
	events, err := snap.IdentityEvents(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, ev := range events {
		if ev.Kind == graph.EventMerge {
			out = append(out, ev.Cause)
		}
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}
