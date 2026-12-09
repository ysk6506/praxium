package ingestpgcheck

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The scenarios of the old acceptance checks (ingestcheck/accept_test.go, pgcheck/accept_test.go), on the new flow: the example files of
// a generated world, read into a KG of the PostgreSQL store by the runner of the new flow with the safeguards of the command line.

// ipcFrozenGraphHash is the graph hash the old pipeline gave for the clean files of the world (seed 7, scale 500) on the memory store and
// on the PostgreSQL store alike (pgcheck's TestPgxIngestionGivesTheSameGraphHashAsMemory), frozen when the old pipeline was still there
// (ADR-0131): the new flow gives the same.
const (
	ipcFrozenGraphHash = "e0c17997cbcc06e812cd9f3121c8b925eaa7b5752fd4c2a97e9bb180db2e82df"
	ipcFrozenRows      = 103
)

// ipcGraphHash is the whole state hash of the KG and its rows, held to the rows it has (Verify).
func ipcGraphHash(e *ipcEnv) (string, int64) {
	e.t.Helper()
	ipcHead(e)
	h, err := e.pst.Head(e.ctx, e.kg.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return h.Hash.Sum.String(), h.Hash.Rows
}

// ipcAccounted says what is wrong with the counts of the datasets of a report: every row that was read is a record the comparison
// counted once (added, modified, unchanged, or a repeat of a key), and every dataset was read whole.
func ipcAccounted(r ingest.RunReport) []string {
	var out []string
	for _, d := range r.Datasets {
		if got := d.Added + d.Modified + d.Unchanged + d.Duplicates; got != d.Records || d.Coverage != string(ingest.CoverageComplete) {
			out = append(out, fmt.Sprintf("%s: %d records, %d counted, coverage %s", d.Dataset, d.Records, got, d.Coverage))
		}
	}
	return out
}

// ipcCleanRun is a database, the clean files of the world and the truth, and a first run of them.
func ipcCleanRun(t *testing.T) (*ipcEnv, *ipcSource, ipcFiles, []byte, ingest.RunReport) {
	t.Helper()
	e := ipcOpen(t)
	files, truth := ipcWorld(t, e.reg, 7, 500, true)
	s := ipcAttach(e, ipcSourceJSON, ipcMappingJSON)
	return e, s, files, truth, ipcSucceeded(e, s, files)
}

// The clean files give the graph hash the old pipeline gave for them (frozen), and a second run over the same files changes nothing: no
// row of the difference, no change number, the same hash, every record unchanged.
//
// [REQ-997] [REQ-265] [REQ-266] [REQ-643] [REQ-650]
func TestIpcTheFilesOfTheWorldGiveTheGraphHashTheOldPipelineGaveAndASecondRunChangesNothing(t *testing.T) {
	e, s, files, _, first := ipcCleanRun(t)
	sum, rows := ipcGraphHash(e)
	if sum != ipcFrozenGraphHash || rows != ipcFrozenRows {
		t.Fatalf("the graph hash is %s/%d, the old pipeline gave %s/%d", sum, rows, ipcFrozenGraphHash, ipcFrozenRows)
	}
	if first.Recompute.Objects != 52 || first.Links.Links != 51 || ipcProblems(first) != "undeclared_column=3" || len(ipcAccounted(first)) != 0 {
		t.Fatalf("the first run: %d objects, %d links, problems %s, %v", first.Recompute.Objects, first.Links.Links, ipcProblems(first), ipcAccounted(first))
	}
	before, err := e.pst.Head(e.ctx, e.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Hour)
	again := ipcSucceeded(e, s, files)
	after, err := e.pst.Head(e.ctx, e.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Diff.Rows != 0 || after.AppliedSeq != before.AppliedSeq || !after.Hash.Equal(before.Hash) {
		t.Fatalf("the second run changed the KG: %d rows of the difference, change number %d then %d", again.Diff.Rows, before.AppliedSeq, after.AppliedSeq)
	}
	for _, d := range again.Datasets {
		if d.Added+d.Modified+d.Deleted+d.Unseen != 0 || d.Unchanged != d.Records || d.Records == 0 {
			t.Errorf("%s: %+v", d.Dataset, d)
		}
	}
}

// ipcCounts is what the query engine counts of the objects of the covered types of a KG.
func ipcCounts(e *ipcEnv, kg string) string {
	e.t.Helper()
	eng, err := query.New(e.pst, e.reg, e.clock)
	if err != nil {
		e.t.Fatal(err)
	}
	ans, err := eng.Find(e.ctx, query.FindInput{Common: query.Common{KG: kg}}, query.AllowAll())
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, c := range ans.Data.CountsByType {
		if _, ok := ipcCovered[c.ObjectType]; ok {
			out = append(out, fmt.Sprintf("%s=%d", c.ObjectType, c.Count))
		}
	}
	return strings.Join(out, " ")
}

// The KG the files make is the one the development loader makes from the same world: the same objects of every type the files describe,
// with the same values, the same links, and the query engine counts the same.
//
// [REQ-997] [REQ-265] [REQ-640]
func TestIpcTheKGTheFilesMakeIsTheOneTheDevelopmentLoaderMakesFromTheSameWorld(t *testing.T) {
	e, _, _, truth, _ := ipcCleanRun(t)
	dev := ipcDeveloped(e, truth)
	got, want := ipcView(e, e.kg.ID), ipcView(e, dev.ID)
	if d := want.diff(got); len(d) != 0 {
		t.Fatalf("%d differences, first: %v", len(d), d)
	}
	objects, links := ipcTypes(got)
	for _, ty := range []string{"Rack", "PhysicalServer", "HypervisorHost", "VirtualMachine"} {
		if objects[ty] == 0 {
			t.Errorf("no %s objects: %v", ty, objects)
		}
	}
	for _, l := range []string{"MOUNTED_IN/PhysicalServer", "RUNS_ON/VirtualMachine", "RUNS_ON/HypervisorHost"} {
		if links[l] == 0 {
			t.Errorf("no %s links: %v", l, links)
		}
	}
	if a, b := ipcCounts(e, graph.MainAlias), ipcCounts(e, dev.ID.String()); a != b || strings.Count(a, "=") != len(ipcCovered) {
		t.Fatalf("the query engine counts %s in the KG of the files and %s in the loader's", a, b)
	}
}

// A row whose value changes changes that object only, in a new change.
//
// [REQ-997] [REQ-266]
func TestIpcChangingOneRowChangesOnlyThatObject(t *testing.T) {
	e, s, files, _, _ := ipcCleanRun(t)
	before := ipcView(e, e.kg.ID)
	lines := strings.Split(files["ds_racks"], "\n")
	f := strings.Split(lines[1], ",")
	f[3] = "48"
	lines[1] = strings.Join(f, ",")
	e.clock.Advance(time.Hour)
	rep := ipcSucceeded(e, s, files.with("ds_racks", strings.Join(lines, "\n")))
	d := before.diff(ipcView(e, e.kg.ID))
	if len(d) != 1 || !strings.Contains(d[0], "Rack|"+f[1]+".total_u") {
		t.Fatalf("differences %v", d)
	}
	if rep.Diff.Rows == 0 || rep.Datasets[0].Modified != 1 {
		t.Fatalf("the run: %+v", rep.Diff)
	}
}

// A row that is gone closes its object only after three complete runs that do not show it and a day: before that the KG does not move,
// and then the object and its links close.
//
// [REQ-997] [REQ-267] [REQ-646]
func TestIpcAVanishedRowIsRetiredAfterThreeCompleteRunsAndADay(t *testing.T) {
	e, s, files, _, _ := ipcCleanRun(t)
	before := ipcView(e, e.kg.ID)
	vms := strings.Split(strings.TrimSpace(files["ds_vms"]), "\n")
	power := strings.Split(files["ds_vm_power"], "\n")
	gone := files.with("ds_vms", strings.Join(vms[1:], "\n")+"\n").with("ds_vm_power", strings.Join(append(power[:1], power[2:]...), "\n"))
	for i := 0; i < 3; i++ {
		e.clock.Advance(2 * time.Hour)
		if rep := ipcSucceeded(e, s, gone); rep.Diff.RetiredObjects != 0 {
			t.Fatalf("retired at run %d", i+2)
		}
	}
	if d := before.diff(ipcView(e, e.kg.ID)); len(d) != 0 {
		t.Fatalf("the KG moved before a day: %v", d)
	}
	e.clock.Advance(24 * time.Hour)
	rep := ipcSucceeded(e, s, gone)
	retiredLinks := 0
	for _, x := range rep.Diff.Tally {
		if x.Kind == ingest.DiffLink && x.Change == ingest.DiffRetired {
			retiredLinks += x.Rows
		}
	}
	if rep.Diff.RetiredObjects != 1 || retiredLinks < 1 {
		t.Fatalf("retired %d objects and %d links: %+v", rep.Diff.RetiredObjects, retiredLinks, rep.Diff.Tally)
	}
	d := before.diff(ipcView(e, e.kg.ID))
	if len(d) < 2 || !strings.HasPrefix(d[0], "link only in the first") && !strings.HasPrefix(d[0], "only in the first") {
		t.Fatalf("differences %v", d)
	}
}

// A row without its identity and a line that is not JSON are problems of their kinds; every other row is used, so the KG is the one the
// clean files give (the frozen graph hash).
//
// [REQ-997] [REQ-268] [REQ-657]
func TestIpcBadRowsAreReportedAndTheRestIsApplied(t *testing.T) {
	e := ipcOpen(t)
	files, _ := ipcWorld(t, e.reg, 7, 500, true)
	s := ipcAttach(e, ipcSourceJSON, ipcMappingJSON)
	servers := strings.Split(strings.TrimSpace(files["ds_servers"]), "\n")
	f := strings.Split(servers[1], ",")
	f[0], f[2] = "SV-NOSERIAL", ""
	servers = append(servers, strings.Join(f, ","))
	bad := files.with("ds_servers", strings.Join(servers, "\n")+"\n").with("ds_hosts", files["ds_hosts"]+"this is not json\n")
	rep := ipcSucceeded(e, s, bad)
	if got := ipcProblems(rep); got != "missing_identity=1 undeclared_column=3 unreadable_line=1" {
		t.Fatalf("problems %s", got)
	}
	if d := ipcAccounted(rep); len(d) != 0 {
		t.Fatalf("rows not accounted for: %v", d)
	}
	for _, d := range rep.Datasets {
		if d.Dataset == "ds_hosts" && d.Unreadable != 1 {
			t.Fatalf("the hosts: %+v", d)
		}
	}
	if sum, rows := ipcGraphHash(e); sum != ipcFrozenGraphHash || rows != ipcFrozenRows {
		t.Fatalf("the good rows changed: the graph hash is %s/%d, the clean files give %s/%d", sum, rows, ipcFrozenGraphHash, ipcFrozenRows)
	}
}

// The files of a world with its flaws (rows missing, keys repeated, lines that cannot be read, values for objects that are not there)
// still give a run that ends, accounts for every row and applies what it could.
//
// [REQ-997] [REQ-268]
func TestIpcFlawedFilesStillGiveARunThatAccountsForEveryRow(t *testing.T) {
	e := ipcOpen(t)
	files, _ := ipcWorld(t, e.reg, 7, 500, false)
	s := ipcAttach(e, ipcSourceJSON, ipcMappingJSON)
	rep := ipcSucceeded(e, s, files)
	if d := ipcAccounted(rep); len(d) != 0 {
		t.Errorf("rows not accounted for: %v", d)
	}
	if !strings.Contains(ipcProblems(rep), "value_without_object=") {
		t.Errorf("the flawed files gave the problems %s", ipcProblems(rep))
	}
	if rep.Recompute.Objects == 0 || rep.Diff.Rows == 0 {
		t.Error("nothing was applied")
	}
}

const ipcSliceSource = `{"id":"src_ledger","name":"ledger","adapter":"file","datasets":[
 {"id":"ds_racks","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"rack_name"},{"name":"total_u"}]},
 {"id":"ds_servers","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial","paths":["serial_number","serial_no"]},{"name":"manufacturer"},{"name":"rack_asset_id"},{"name":"power_state"}]},
 {"id":"ds_vms","parser":"json_lines","natural_key":["uuid"],"columns":[{"name":"uuid","paths":["instance_uuid"]},{"name":"name"},{"name":"vcpu","paths":["cpu"]}]}
]}`

const ipcSliceMapping = `{"feeds":[
 {"id":"f_rack","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_name"},{"attribute":"total_u","column":"total_u"},{"attribute":"asset_tag","column":"asset_id"}],
  "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"asset_id"}],"priority":1}]},
 {"id":"f_server","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"retires_objects":true,"basis":"observed",
  "attributes":[{"attribute":"serial_number","column":"serial"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"power_state","column":"power_state"},{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_vm","dataset":"ds_vms","object_type":"VirtualMachine","creates_objects":true,"retires_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"name"},{"attribute":"vcpu_count","column":"vcpu"}],
  "identity":[{"scheme":"vm_instance_uuid","column":"uuid","priority":1}]}
],
"links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_server","columns":["rack_asset_id"]},"to":{"feed":"f_rack","columns":["asset_id"]},"condition":"same_key","basis":"declared"}]}`

// The first run of the vertical slice (ingest/slice_test.go): racks, servers named by a second name of their serial column and virtual
// machines with a value that is null make six objects and two links, and the second run changes nothing.
//
// [REQ-997] [REQ-263]
func TestIpcTheFirstRunOfTheSliceMakesSixObjectsAndTwoLinksAndTheSecondChangesNothing(t *testing.T) {
	e := ipcOpen(t)
	s := ipcAttach(e, ipcSliceSource, ipcSliceMapping)
	files := ipcFiles{
		"ds_racks":   "asset_id,rack_name,total_u\nRK1,rack-a,42\nRK2,rack-b,45\n",
		"ds_servers": "asset_id,serial_no,manufacturer,rack_asset_id,power_state\nSV1,sn100,Zorvane,RK1,on\nSV2,sn200,Zorvane,RK2,off\n",
		"ds_vms":     `{"instance_uuid":"vm-1","name":"vm-one","cpu":4}` + "\n" + `{"instance_uuid":"vm-2","name":"vm-two","cpu":null}` + "\n",
	}
	first := ipcSucceeded(e, s, files)
	if first.Recompute.Objects != 6 || first.Links.Links != 2 || len(first.Problems) != 0 {
		t.Fatalf("objects %d links %d problems %s", first.Recompute.Objects, first.Links.Links, ipcProblems(first))
	}
	head := ipcHead(e)
	e.clock.Advance(time.Hour)
	if again := ipcSucceeded(e, s, files); again.Diff.Rows != 0 || ipcHead(e) != head {
		t.Fatalf("the second run changed the KG: %d rows", again.Diff.Rows)
	}
}
