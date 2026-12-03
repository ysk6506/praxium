package ingestpgcheck

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The end to end case of the links of two sources of one KG (ADR-0153, ADR-0160): an asset register and a monitoring system, made up, that
// both describe a server in a rack and a virtual machine on a host. Every helper, type and constant here starts with ipl; they declare no
// method.

// iplSource is a source of the case: its id, name and rank, and the prefix of its datasets ({p}).
const iplSource = `{"id":"{id}","name":"{name}","rank":{rank},"adapter":"file","datasets":[
 {"id":"ds_{p}_racks","parser":"csv","natural_key":["rack_id"],"columns":[{"name":"rack_id"}]},
 {"id":"ds_{p}_servers","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"maker"},{"name":"serial"},{"name":"rack"},{"name":"pos"}]},
 {"id":"ds_{p}_hosts","parser":"csv","natural_key":["host_id"],"columns":[{"name":"host_id"},{"name":"hostname"}]},
 {"id":"ds_{p}_vms","parser":"csv","natural_key":["uuid"],"columns":[{"name":"uuid"},{"name":"name"},{"name":"host_id"}]}]}`

// iplMapping makes the racks, the servers, the hosts and the virtual machines, a server mounted in a rack at a position and a virtual
// machine on a host (a virtual machine runs on one host).
const iplMapping = `{"feeds":[
 {"id":"f_rack","dataset":"ds_{p}_racks","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"rack_id"}],
  "identity":[{"components":[{"property":"asset_tag","column":"rack_id"}],"priority":1}]},
 {"id":"f_server","dataset":"ds_{p}_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"manufacturer","column":"maker"},{"attribute":"serial_number","column":"serial"}],
  "identity":[{"components":[{"property":"manufacturer","column":"maker"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_host","dataset":"ds_{p}_hosts","object_type":"HypervisorHost","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"hostname"},{"attribute":"hostname","column":"hostname"}],
  "identity":[{"scheme":"host_id","column":"host_id","priority":1}]},
 {"id":"f_vm","dataset":"ds_{p}_vms","object_type":"VirtualMachine","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"name"}],"identity":[{"scheme":"vm_instance_uuid","column":"uuid","priority":1}]}],
"links":[
 {"id":"l_mount","link_type":"MOUNTED_IN","from":{"feed":"f_server","columns":["rack"]},"to":{"feed":"f_rack","columns":["rack_id"]},"condition":"same_key",
  "basis":"declared","attributes":[{"attribute":"position_u","column":"pos"}]},
 {"id":"l_runs","link_type":"RUNS_ON","from":{"feed":"f_vm","columns":["host_id"]},"to":{"feed":"f_host","columns":["host_id"]},"condition":"same_key","basis":"observed"}]}`

// The files: the server SN-1 in the rack RK-1 at the position 3 for the asset register and 5 for the monitoring, and the virtual machine
// u-0001 on the host H-1 for the asset register and H-2 for the monitoring.
const iplHosts = "host_id,hostname\nH-1,hv-01.example.test\nH-2,hv-02.example.test\n"

var (
	iplAssetFiles = map[string]string{"ds_a_racks": "rack_id\nRK-1\n", "ds_a_servers": "asset_id,maker,serial,rack,pos\nA-1,Zorvane,SN-1,RK-1,3\n",
		"ds_a_hosts": iplHosts, "ds_a_vms": "uuid,name,host_id\nu-0001,vm-1,H-1\n"}
	iplMonitorFiles = map[string]string{"ds_m_racks": "rack_id\nRK-1\n", "ds_m_servers": "asset_id,maker,serial,rack,pos\nn-1,Zorvane,SN-1,RK-1,5\n",
		"ds_m_hosts": iplHosts, "ds_m_vms": "uuid,name,host_id\nu-0001,vm-1,H-2\n"}
)

// iplPlans compiles the two sources with the ranks given.
func iplPlans(e *ipcEnv, assetRank, monitorRank int) (*ingest.Plan, *ingest.Plan) {
	e.t.Helper()
	compile := func(id, name, p string, rank int) *ingest.Plan {
		r := strings.NewReplacer("{id}", id, "{name}", name, "{rank}", fmt.Sprint(rank), "{p}", p)
		src, err := ingest.ParseSource(strings.NewReader(r.Replace(iplSource)))
		if err != nil {
			e.t.Fatal(err)
		}
		mp, err := ingest.ParseMapping(strings.NewReader(r.Replace(iplMapping)))
		if err != nil {
			e.t.Fatal(err)
		}
		plan, err := ingest.CompileScale(e.reg, src, mp)
		if err != nil {
			e.t.Fatal(err)
		}
		return plan
	}
	return compile("src_asset_register", "asset register", "a", assetRank), compile("src_monitoring", "monitoring", "m", monitorRank)
}

// iplNew opens an environment and puts the two sources to its KG (the monitoring first when monitorFirst), the asset register first in the
// order of the sources.
func iplNew(t *testing.T, monitorFirst bool) *iprKG {
	t.Helper()
	e := ipcOpen(t)
	asset, monitor := iplPlans(e, 1, 2)
	k := &iprKG{e: e, asset: &ipcSource{plan: asset}, monitor: &ipcSource{plan: monitor}}
	order := []*ipcSource{k.asset, k.monitor}
	if monitorFirst {
		order = []*ipcSource{k.monitor, k.asset}
	}
	for _, s := range order {
		var datasets []string
		for _, d := range s.plan.Source.Datasets {
			datasets = append(datasets, d.ID)
		}
		ref, err := e.ing.AttachSource(e.ctx, e.kg.ID, s.plan.Source.ID, datasets)
		if err != nil {
			t.Fatal(err)
		}
		s.ref = ref
	}
	iplRank(k, 1, 2)
	return k
}

// iplRank gives both sources the bundle of the plans of the ranks given.
func iplRank(k *iprKG, assetRank, monitorRank int) {
	k.e.t.Helper()
	asset, monitor := iplPlans(k.e, assetRank, monitorRank)
	b, err := ingest.NewPlanBundle(map[int64]*ingest.Plan{k.asset.ref.SrcNo: asset, k.monitor.ref.SrcNo: monitor})
	if err != nil {
		k.e.t.Fatal(err)
	}
	k.asset.plan, k.monitor.plan = asset, monitor
	k.asset.bundle, k.monitor.bundle = b, b
}

// iplLinks is the open links of the KG, a line each: the type, the names of the two ends, the attributes and the references of the sources.
func iplLinks(k *iprKG) string {
	e := k.e
	e.t.Helper()
	snap, err := e.pst.Snapshot(e.ctx, graph.ReadPoint{KG: e.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		e.t.Fatal(err)
	}
	objects, err := snap.ScanObjects(e.ctx, graph.ObjectID{}, 1<<20)
	if err != nil {
		e.t.Fatal(err)
	}
	names := map[graph.ObjectID]string{}
	for _, o := range objects {
		ot, _ := e.reg.ObjectTypeByNo(o.TypeNo)
		names[o.ID] = ipcValues(e, snap, o, ot)["name"]
	}
	links, err := snap.ScanLinks(e.ctx, graph.LinkID{}, 1<<20)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, l := range links {
		if l.SeqTo != 0 {
			continue
		}
		lt, _ := e.reg.LinkTypeByNo(l.TypeNo)
		var attrs []string
		for no, a := range l.Attrs {
			if ref, ok := e.reg.PropertyByNo(no); ok && a.Value != nil {
				attrs = append(attrs, fmt.Sprintf("%s=%v", ref.Property.Name, a.Value))
			}
		}
		sort.Strings(attrs)
		out = append(out, fmt.Sprintf("%s %s %s %v %v", lt.Name, names[l.Src], names[l.Dst], attrs, l.SourceRefs))
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// iplProblems is the problems of a kind of a source as "key: reason", sorted; for a source_conflict, the conflicts of the links alone.
func iplProblems(k *iprKG, s *ipcSource, kind string) string {
	k.e.t.Helper()
	page, err := k.e.ing.ReadSourceProblems(k.e.ctx, k.e.kg.ID, s.plan.Source.ID, ingest.ProblemQuery{Kinds: []string{kind}, Limit: 100})
	if err != nil {
		k.e.t.Fatal(err)
	}
	var out []string
	for _, p := range page.Problems {
		if kind == ingest.ProblemSourceConflict && !strings.HasPrefix(p.Reason, "the link ") {
			continue
		}
		out = append(out, ingest.KeyText(p.Key)+": "+p.Reason)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// ⑨ the asset register and the monitoring make one link of the server to its rack with other positions: the asset register's record is
// used, and the monitoring's record is told; ⑩ they say two hosts of one virtual machine, which runs on one host: the asset register's
// link stays and the monitoring's record is told; the files received in the other order, into a KG the sources were put to in the other
// order, make the same links and the same problems; and the ranks turned round give the monitoring's position and host at the next run.
//
// [REQ-778] [REQ-777] [REQ-769]
func TestIplTheLinksTwoSourcesMakeOfOneServerAndOfOneVirtualMachineFollowTheOrderOfTheSourcesWhicheverCameFirstAndTurnWithTheRanks(t *testing.T) {
	first := "its source src_asset_register comes first in the order of the sources (its rank 1 is before the rank 2 of src_monitoring)"
	wantLinks := "MOUNTED_IN A-1 RK-1 [position_u=3] [src_asset_register/ds_a_servers/A-1]\nRUNS_ON vm-1 hv-01.example.test [] [src_asset_register/ds_a_vms/u-0001]"
	wantCard := "u-0001: the link RUNS_ON from vm-1 to hv-02.example.test would break the cardinality N:1, so it was not made (the object already has such a link from another row); " +
		"the link from vm-1 to hv-01.example.test keeps the place, as " + first
	var made []string
	for _, monitorFirst := range []bool{false, true} {
		k := iplNew(t, monitorFirst)
		one, two, filesOne, filesTwo := k.asset, k.monitor, iplAssetFiles, iplMonitorFiles
		if monitorFirst {
			one, two, filesOne, filesTwo = k.monitor, k.asset, iplMonitorFiles, iplAssetFiles
		}
		iprRun(k, one, filesOne, ingest.GuardFirstApply)
		iprRun(k, two, filesTwo, ingest.GuardFirstApply)
		got := iplLinks(k)
		if got != wantLinks {
			t.Errorf("⑨ ⑩ (the monitoring first %v): the links are\n%s\nwant\n%s", monitorFirst, got, wantLinks)
		}
		if card := iplProblems(k, k.monitor, ingest.ProblemCardinality); card != wantCard {
			t.Errorf("⑩ (the monitoring first %v): the cardinality problems of the monitoring are\n%s\nwant\n%s", monitorFirst, card, wantCard)
		}
		conflict := iplProblems(k, k.monitor, ingest.ProblemSourceConflict)
		if !strings.HasPrefix(conflict, "n-1: the link MOUNTED_IN from A-1 to RK-1 is made again by l_mount (dataset ds_a_servers, row A-1) with other attributes") ||
			!strings.Contains(conflict, "the one there is used, as "+first+" and the attributes are not merged") || strings.Count(conflict, "\n") != 0 {
			t.Errorf("⑨ (the monitoring first %v): the conflicts of the links of the monitoring are\n%s", monitorFirst, conflict)
		}
		if p := iplProblems(k, k.asset, ingest.ProblemCardinality) + iplProblems(k, k.asset, ingest.ProblemSourceConflict); p != "" {
			t.Errorf("the asset register's records are told\n%s", p)
		}
		made = append(made, got)
		if monitorFirst {
			continue
		}
		// the ranks turned round by the next definitions: the next run computes everything and the links follow the monitoring
		iplRank(k, 2, 1)
		res := iprRun(k, k.monitor, iplMonitorFiles, ingest.GuardDefinitionsChanged)
		turned := "MOUNTED_IN n-1 RK-1 [position_u=5] [src_monitoring/ds_m_servers/n-1]\nRUNS_ON vm-1 hv-02.example.test [] [src_monitoring/ds_m_vms/u-0001]"
		if got := iplLinks(k); got != turned || res.Report.Isolate.Cardinality != 1 {
			t.Errorf("with the monitoring first in the order the links are (%d lost a place)\n%s\nwant\n%s", res.Report.Isolate.Cardinality, got, turned)
		}
		if card := iplProblems(k, k.asset, ingest.ProblemCardinality); !strings.HasPrefix(card, "u-0001: the link RUNS_ON from vm-1 to hv-01.example.test would break") {
			t.Errorf("with the monitoring first in the order the asset register's record is told\n%s", card)
		}
	}
	if made[0] != made[1] {
		t.Errorf("the order the sources were received in changes the links:\n%s\n---\n%s", made[0], made[1])
	}
}
