package ingestpgcheck

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The end to end case of two sources of one KG (ADR-0148, ADR-0154): an asset register and a monitoring system, made up, that both describe
// the servers by their serial. Every helper, type and constant here starts with ipr; they declare no method.

// iprAssetSource is the asset register: rank 1, the first in the order of the sources.
const iprAssetSource = `{"id":"src_asset_register","name":"asset register","rank":%d,"adapter":"file","datasets":[
 {"id":"ds_assets","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"name"},{"name":"serial"},{"name":"maker"},
  {"name":"power"},{"name":"form"}]}]}`

const iprAssetMapping = `{"feeds":[{"id":"f_asset_server","dataset":"ds_assets","object_type":"PhysicalServer","creates_objects":true,"retires_objects":true,
 "basis":"declared","attributes":[{"attribute":"name","column":"name"},{"attribute":"manufacturer","column":"maker"},
 {"attribute":"serial_number","column":"serial"},{"attribute":"power_state","column":"power"},{"attribute":"form_factor","column":"form"}],
 "identity":[{"components":[{"property":"manufacturer","column":"maker"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`

// iprMonitorSource is the monitoring system: rank 2. Its mapping follows it for the power state alone, by the rank -1 of the attribute.
const iprMonitorSource = `{"id":"src_monitoring","name":"monitoring","rank":%d,"adapter":"file","datasets":[
 {"id":"ds_nodes","parser":"csv","natural_key":["node_id"],"columns":[{"name":"node_id"},{"name":"name"},{"name":"serial"},{"name":"maker"},
  {"name":"power"},{"name":"host"}]}]}`

const iprMonitorMapping = `{"feeds":[{"id":"f_node_server","dataset":"ds_nodes","object_type":"PhysicalServer","creates_objects":true,"retires_objects":true,
 "basis":"observed","attributes":[{"attribute":"name","column":"name"},{"attribute":"manufacturer","column":"maker"},
 {"attribute":"serial_number","column":"serial"},{"attribute":"power_state","column":"power","rank":-1},{"attribute":"hostname","column":"host"}],
 "identity":[{"components":[{"property":"manufacturer","column":"maker"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`

// The files: two servers each source names in its own way.
const (
	iprAssets       = "asset_id,name,serial,maker,power,form\nA-0001,web-01,SN-1001,Zorvane,off,rack\nA-0002,web-02,SN-1002,Zorvane,off,rack\n"
	iprAssetsNoTwo  = "asset_id,name,serial,maker,power,form\nA-0001,web-01,SN-1001,Zorvane,off,rack\n"
	iprNodes        = "node_id,name,serial,maker,power,host\nn-17,node-17,SN-1001,Zorvane,on,web01.example.test\nn-18,node-18,SN-1002,Zorvane,on,web02.example.test\n"
	iprNodesRenamed = "node_id,name,serial,maker,power,host\nn-17,node-17b,SN-1001,Zorvane,on,web01.example.test\nn-18,node-18,SN-1002,Zorvane,on,web02.example.test\n"
)

// iprKG is the KG of an environment with the two sources put to it: the plans of the ranks given, by the number of each source.
type iprKG struct {
	e              *ipcEnv
	asset, monitor *ipcSource
}

// iprPlans compiles the two sources with the ranks given.
func iprPlans(e *ipcEnv, assetRank, monitorRank int) (*ingest.Plan, *ingest.Plan) {
	e.t.Helper()
	compile := func(source, mapping string) *ingest.Plan {
		src, err := ingest.ParseSource(strings.NewReader(source))
		if err != nil {
			e.t.Fatal(err)
		}
		mp, err := ingest.ParseMapping(strings.NewReader(mapping))
		if err != nil {
			e.t.Fatal(err)
		}
		plan, err := ingest.CompileScale(e.reg, src, mp)
		if err != nil {
			e.t.Fatal(err)
		}
		return plan
	}
	return compile(fmt.Sprintf(iprAssetSource, assetRank), iprAssetMapping), compile(fmt.Sprintf(iprMonitorSource, monitorRank), iprMonitorMapping)
}

// iprNew opens an environment and puts the two sources to its KG, the monitoring first when monitorFirst (the order of the numbers of
// the sources).
func iprNew(t *testing.T, monitorFirst bool) *iprKG {
	t.Helper()
	e := ipcOpen(t)
	asset, monitor := iprPlans(e, 1, 2)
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
	iprRank(k, 1, 2)
	return k
}

// iprRank gives both sources the bundle of the plans of the ranks given.
func iprRank(k *iprKG, assetRank, monitorRank int) {
	k.e.t.Helper()
	asset, monitor := iprPlans(k.e, assetRank, monitorRank)
	b, err := ingest.NewPlanBundle(map[int64]*ingest.Plan{k.asset.ref.SrcNo: asset, k.monitor.ref.SrcNo: monitor})
	if err != nil {
		k.e.t.Fatal(err)
	}
	k.asset.plan, k.monitor.plan = asset, monitor
	k.asset.bundle, k.monitor.bundle = b, b
}

// iprRun runs the files of a source 13 hours after the last run, under the safeguards of the service with the reasons accepted, to a success.
func iprRun(k *iprKG, s *ipcSource, files map[string]string, accept ...string) ingest.FlowResult {
	e := k.e
	e.t.Helper()
	if _, err := e.clock.Advance(13 * time.Hour); err != nil {
		e.t.Fatal(err)
	}
	policy, err := ingest.ServicePolicy(accept)
	if err != nil {
		e.t.Fatal(err)
	}
	f := &ingest.Flow{Store: e.ing, Graph: e.pst, KG: e.app, Keys: e.keys, Plans: s.bundle, Reader: ipcReader(files), Clock: e.clock,
		Guard: &ingest.Safeguard{Policy: policy, Live: e.ing}, Wait: ingest.FlowWait{Sleep: func(context.Context, time.Duration) error { return nil }}}
	l, err := e.ing.OpenRun(e.ctx, ingest.RunOpen{KG: e.kg.ID, Source: s.plan.Source.ID, Owner: "ipr", Term: time.Minute, DefinitionSet: s.bundle.DefinitionSet()})
	if err != nil {
		e.t.Fatal(err)
	}
	res, err := f.Run(e.ctx, l, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		e.t.Fatalf("the run of %s ended as %+v (left %q): %v", s.plan.Source.ID, res.End, res.Left, err)
	}
	return res
}

// iprServers is the servers of the KG that are alive, a line each: the id, then the values the test looks at.
func iprServers(k *iprKG) string {
	e := k.e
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
		if ot.Name != "PhysicalServer" || o.SeqTo != 0 {
			continue
		}
		v := ipcValues(e, snap, o, ot)
		out = append(out, fmt.Sprintf("%s name=%s power=%s host=%s form=%s serial=%s", o.ID, v["name"], v["power_state"], v["hostname"], v["form_factor"], v["serial_number"]))
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// iprConflicts is the source_conflict problems of a source as "key/field: what decided", sorted.
func iprConflicts(k *iprKG, s *ipcSource) string {
	k.e.t.Helper()
	page, err := k.e.ing.ReadSourceProblems(k.e.ctx, k.e.kg.ID, s.plan.Source.ID, ingest.ProblemQuery{Kinds: []string{ingest.ProblemSourceConflict}, Limit: 100})
	if err != nil {
		k.e.t.Fatal(err)
	}
	var out []string
	for _, p := range page.Problems {
		_, decided, _ := strings.Cut(p.Reason, "; decided by ")
		out = append(out, ingest.KeyText(p.Key)+"/"+p.Field+": "+decided)
	}
	return strings.Join(out, "\n")
}

// iprIDs is the ids of the servers, from the lines of iprServers.
func iprIDs(servers string) string {
	var out []string
	for _, l := range strings.Split(servers, "\n") {
		id, _, _ := strings.Cut(l, " ")
		out = append(out, id)
	}
	return strings.Join(out, " ")
}

// ① a server with two names and one serial is one object named by the asset register; ② the power state alone follows the monitoring;
// ③ a run of the monitoring alone, its name changed, leaves the asset register's name; ④ a run of the asset register whose file was not
// given keeps what it gave; ⑤ once the asset register's record of a server is closed, the server stays and the monitoring names it.
//
// [REQ-777] [REQ-774]
func TestIprTwoSourcesOfOneServerMakeOneObjectAndEachValueFollowsTheRanksThroughChangesAndGaps(t *testing.T) {
	k := iprNew(t, false)
	iprRun(k, k.asset, map[string]string{"ds_assets": iprAssets}, ingest.GuardFirstApply)
	res := iprRun(k, k.monitor, map[string]string{"ds_nodes": iprNodes}, ingest.GuardFirstApply)
	first := iprServers(k)
	if strings.Count(first, "\n") != 1 || !strings.Contains(first, "name=web-01 power=on host=web01.example.test form=rack serial=SN-1001") ||
		!strings.Contains(first, "name=web-02 power=on host=web02.example.test form=rack serial=SN-1002") {
		t.Fatalf("① and ②: the servers are\n%s", first)
	}
	// the counts of the run: name, manufacturer, serial and power of two servers, decided by the ranks and not by the ids
	if rc := res.Report.Recompute; rc.MultiSource != 8 || rc.BySourceID != 0 {
		t.Errorf("the counts of the second run: %+v", rc)
	}
	wantMonitor := "n-17/name: the rank of the source (src_asset_register of rank 1 before src_monitoring of rank 2)\n" +
		"n-18/name: the rank of the source (src_asset_register of rank 1 before src_monitoring of rank 2)"
	wantAsset := "A-0001/power: the rank of the attribute (-1 before 0)\nA-0002/power: the rank of the attribute (-1 before 0)"
	if got := iprConflicts(k, k.monitor); got != wantMonitor {
		t.Errorf("the conflicts of the monitoring:\n%s", got)
	}
	if got := iprConflicts(k, k.asset); got != wantAsset {
		t.Errorf("the conflicts of the asset register:\n%s", got)
	}
	// ③
	iprRun(k, k.monitor, map[string]string{"ds_nodes": iprNodesRenamed})
	if got := iprServers(k); got != first {
		t.Errorf("③: after a run of the monitoring alone the servers are\n%s", got)
	}
	// ④ the file of the asset register is not given: the dataset is incomplete and its records stay open
	inc := iprRun(k, k.asset, map[string]string{}, ingest.GuardIncomplete)
	if got := iprServers(k); got != first || len(inc.Guard) != 1 || inc.Guard[0].Code != ingest.GuardIncomplete || inc.Guard[0].Stop || inc.Guard[0].LeftOut != 1 {
		t.Errorf("④: after an incomplete run of the asset register (%+v) the servers are\n%s", inc.Guard, got)
	}
	// ⑤ three complete runs over a day without A-0002 close its record
	for i := 0; i < ingest.UnseenRuns; i++ {
		iprRun(k, k.asset, map[string]string{"ds_assets": iprAssetsNoTwo})
	}
	closed := iprServers(k)
	if iprIDs(closed) != iprIDs(first) || !strings.Contains(closed, "name=node-18 power=on host=web02.example.test form= serial=SN-1002") ||
		!strings.Contains(closed, "name=web-01 power=on") {
		t.Errorf("⑤: with the asset register's record of SN-1002 closed the servers are\n%s", closed)
	}
}

// ⑥ the ranks turned round by the next definitions: the next run computes everything, the values follow the monitoring and the ids stay;
// ⑦ the definitions turned back: the values come back.
//
// [REQ-777] [REQ-772]
func TestIprRanksTurnedRoundChangeTheValuesAndNotTheObjectsAndTurnedBackGiveThemBack(t *testing.T) {
	k := iprNew(t, false)
	iprRun(k, k.asset, map[string]string{"ds_assets": iprAssets}, ingest.GuardFirstApply)
	iprRun(k, k.monitor, map[string]string{"ds_nodes": iprNodes}, ingest.GuardFirstApply)
	before := iprServers(k)
	iprRank(k, 2, 1)
	res := iprRun(k, k.monitor, map[string]string{"ds_nodes": iprNodes}, ingest.GuardDefinitionsChanged)
	turned := iprServers(k)
	if iprIDs(turned) != iprIDs(before) || !strings.Contains(turned, "name=node-17 power=on host=web01.example.test form=rack") ||
		!strings.Contains(turned, "name=node-18 power=on") {
		t.Errorf("⑥: with the monitoring first the servers are\n%s\nand were\n%s", turned, before)
	}
	if len(res.Guard) != 1 || res.Guard[0].Code != ingest.GuardDefinitionsChanged || res.Guard[0].Stop || res.Report.Recompute.Objects != 2 {
		t.Errorf("⑥: the run after the ranks changed (it computes every object): %+v, %+v", res.Guard, res.Report.Recompute)
	}
	if got := iprConflicts(k, k.asset); !strings.HasPrefix(got, "A-0001/name: the rank of the source (src_monitoring of rank 1 before src_asset_register of rank 2)") {
		t.Errorf("⑥: the conflicts of the asset register:\n%s", got)
	}
	iprRank(k, 1, 2)
	iprRun(k, k.monitor, map[string]string{"ds_nodes": iprNodes}, ingest.GuardDefinitionsChanged)
	if got := iprServers(k); got != before {
		t.Errorf("⑦: with the ranks turned back the servers are\n%s\nand were\n%s", got, before)
	}
}

// ⑧ the same definitions and files received in the other order, into a KG the sources were put to in the other order, make the same
// servers with the same values.
//
// [REQ-777] [REQ-766]
func TestIprTheSourcesReceivedInTheOtherOrderMakeTheSameServers(t *testing.T) {
	ab := iprNew(t, false)
	iprRun(ab, ab.asset, map[string]string{"ds_assets": iprAssets}, ingest.GuardFirstApply)
	iprRun(ab, ab.monitor, map[string]string{"ds_nodes": iprNodes}, ingest.GuardFirstApply)
	ba := iprNew(t, true)
	iprRun(ba, ba.monitor, map[string]string{"ds_nodes": iprNodes}, ingest.GuardFirstApply)
	iprRun(ba, ba.asset, map[string]string{"ds_assets": iprAssets}, ingest.GuardFirstApply)
	if a, b := iprServers(ab), iprServers(ba); a != b || a == "" {
		t.Errorf("the order the sources were received in changes the servers:\n%s\n---\n%s", a, b)
	}
	if ab.asset.ref.SrcNo == ba.asset.ref.SrcNo && ab.monitor.ref.SrcNo == ba.monitor.ref.SrcNo {
		t.Errorf("the numbers of the sources are the same in both KGs (%d, %d): the case does not turn them round", ab.asset.ref.SrcNo, ab.monitor.ref.SrcNo)
	}
}
