package pgingestrun

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"iter"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// rqcReverseFeeds is the mapping with its feeds in the other order.
func rqcReverseFeeds(t *testing.T, mapping string) string {
	t.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(mapping), &doc); err != nil {
		t.Fatal(err)
	}
	var feeds []json.RawMessage
	if err := json.Unmarshal(doc["feeds"], &feeds); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(feeds)
	var err error
	if doc["feeds"], err = json.Marshal(feeds); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// rqcWhole runs the captures one after another through the whole flow on a KG of the source and mapping given, and gives the state hash
// and the text of the KG after each (the ids of the objects are in the text).
func rqcWhole(t *testing.T, source, mapping string) []string {
	t.Helper()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, source, mapping))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	var out []string
	for n, texts := range dfiI1Steps() {
		pgingestrig.FlwWhole(v, t, texts, pgingestrig.RdfT0.Add(time.Duration(n)*13*time.Hour))
		out = append(out, pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t))+"\n"+dfiKGText(s, t))
	}
	return out
}

// [REQ-635]
func TestRqcTheFeedsInTheOtherOrderGiveTheSameKGAndTheSameIdsOfObjects(t *testing.T) {
	want := rqcWhole(t, pgingestrig.RclSourceA, pgingestrig.RclMappingA)
	got := rqcWhole(t, pgingestrig.RclSourceA, rqcReverseFeeds(t, pgingestrig.RclMappingA))
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("the feeds in the other order, step %d:\n%s\nwant\n%s", i, got[i], want[i])
		}
	}
	if len(want) < 2 || !strings.Contains(want[1], " SV4") {
		t.Errorf("the case makes no servers: %v", want)
	}
}

// the mapping of the servers with the two keys' priorities swapped: the uuid is looked for first
const rqcSwappedMapping = `{"feeds":[
 {"id":"f_s","dataset":"ds_s","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":2},
              {"components":[{"property":"system_uuid","column":"uuid"}],"priority":1}]}]}`

// rqcRefs is the object each record of the rows is bound to, by the key of the record.
func rqcRefs(t *testing.T, mapping string, rows ...string) map[string]string {
	t.Helper()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, mapping))
	pgingestrig.IdnPipeline(s, t, pgingestrig.IdnServers(rows...), pgingestrig.RdfT0, 0)
	out := map[string]string{}
	for _, b := range pgingestrig.IdnBounds(s, t) {
		out[b.Dataset+"/"+b.Key] = b.Ref
	}
	return out
}

// [REQ-641]
func TestRqcThePriorityOfAKeyOnlySaysWhichKeyOfARowIsLookedForFirstAndTheIdOfANewObjectIsTheSame(t *testing.T) {
	rows := []string{"A,sn1,Zorvane,u1", "B,sn2,Zorvane,u2", "C,sn3,Zorvane,"}
	want := rqcRefs(t, pgingestrig.IdnServerMapping, rows...)
	got := rqcRefs(t, rqcSwappedMapping, rows...)
	if len(want) != 3 {
		t.Fatalf("the records are bound to %v", want)
	}
	for k, ref := range want {
		if ref == "" || got[k] != ref {
			t.Errorf("%s is the object %s, and with the priorities the other way %s", k, ref, got[k])
		}
	}
}

const rqcSiteSource = `{"id":"src_rq_site","name":"rq site","adapter":"file","datasets":[
 {"id":"ds_sites","parser":"csv","natural_key":["code"],"columns":[{"name":"code"}]}]}`

const rqcBuildingSource = `{"id":"src_rq_bld","name":"rq building","adapter":"file","datasets":[
 {"id":"ds_blds","parser":"csv","natural_key":["bid"],"columns":[{"name":"bid"},{"name":"site"},{"name":"name"}]}]}`

var rqcSiteMapping = `{"feeds":[` + ctlFeed("f_site", "ds_sites", "Site", "code", ctlKey(ctlProp("site_code", "code"))) + `]}`

var rqcBuildingMapping = `{"feeds":[` + ctlFeed("f_bld", "ds_blds", "Building", "name", ctlKey(ctlCtx("LOCATED_IN", "Site", ctlSiteKey), ctlProp("name", "name"))) + `]}`

var rqcSiteTexts = pgingestrig.PgiTexts{"ds_sites": "code\nHQ\n"}

var rqcBuildingTexts = pgingestrig.PgiTexts{"ds_blds": "bid,site,name\nB1,HQ,main\n"}

// rqcTwo is a KG with the two sources put to it, and a server for each that knows both.
func rqcTwo(t *testing.T) (site, building *pgingestrig.RdfSetup, vSite, vBuilding *pgingestrig.FlwServer) {
	t.Helper()
	site = pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, rqcSiteSource, rqcSiteMapping))
	planB := pgingestrig.PgiPlan(t, rqcBuildingSource, rqcBuildingMapping)
	building = &pgingestrig.RdfSetup{E: site.E, Kg: site.Kg, Plan: planB, Ref: site.E.Attach(t, site.Kg, planB)}
	plans := map[int64]*ingest.Plan{site.Ref.SrcNo: site.Plan, building.Ref.SrcNo: building.Plan}
	return site, building, pgingestrig.FlwServerOf(site, t, "server-a", plans), pgingestrig.FlwServerOf(building, t, "server-b", plans)
}

// The key of a building names its site: when the source of the buildings is run before the source of the sites, the building is not
// made and its record says its parent is missing; the run of the source of the sites that comes next solves the record, makes the
// building and the link to its site, and the KG is the one the other order of the runs gives.
//
// [REQ-638] [REQ-645]
func TestRqcAChildOfAContextWhoseParentSourceComesLaterIsSolvedByTheRunOfTheParentsSource(t *testing.T) {
	site, building, vSite, vBuilding := rqcTwo(t)
	pgingestrig.FlwWhole(vBuilding, t, rqcBuildingTexts, pgingestrig.RdfT0)
	if got := pgingestrig.CtlProblems(building, t); got != "ds_blds/B1/context_parent_missing" {
		t.Fatalf("the problems of the records after the buildings: %q", got)
	}
	if got := ctlLinks(site, t, false); len(got) != 0 {
		t.Fatalf("links before the sites: %v", got)
	}
	pgingestrig.FlwWhole(vSite, t, rqcSiteTexts, pgingestrig.RdfT0.Add(13*time.Hour))
	if got := pgingestrig.CtlProblems(site, t); got != "" {
		t.Errorf("the problems of the records after the sites: %q", got)
	}
	if got := ctlLinks(site, t, false); len(got) != 1 || got[0] != "LOCATED_IN Building:main>Site:HQ" {
		t.Errorf("the links after the sites: %v", got)
	}
	after := pgingestrig.FlwHashText(pgingestrig.FlwHead(vSite, t))

	// the other order of the runs
	site2, _, vSite2, vBuilding2 := rqcTwo(t)
	pgingestrig.FlwWhole(vSite2, t, rqcSiteTexts, pgingestrig.RdfT0)
	pgingestrig.FlwWhole(vBuilding2, t, rqcBuildingTexts, pgingestrig.RdfT0.Add(13*time.Hour))
	if got := pgingestrig.CtlProblems(site2, t); got != "" {
		t.Errorf("the problems of the records when the sites come first: %q", got)
	}
	if other := pgingestrig.FlwHashText(pgingestrig.FlwHead(vSite2, t)); other != after {
		t.Errorf("the KG is %s when the buildings come first and %s when the sites do", after, other)
	}
}

// [REQ-648]
func TestRqcTwoRequestsToRunTheSameSourceAtTheSameTimeLetOneRunIn(t *testing.T) {
	e, kg := pgiOpenKG(t)
	plan := pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON)
	e.Attach(t, kg, plan)
	const n = 6
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = e.St.OpenRun(e.Ctx, ingest.RunOpen{KG: kg.ID, Source: plan.Source.ID, Owner: fmt.Sprintf("server-%d", i), Term: time.Minute})
		}()
	}
	close(start)
	wg.Wait()
	opened := 0
	for i, err := range errs {
		switch {
		case err == nil:
			opened++
		case !pgingestrig.PgiCodeIs(err, ingest.CodeRunOpen):
			t.Errorf("request %d was refused for another reason than the run that is open: %v", i, err)
		}
	}
	if opened != 1 {
		t.Errorf("%d of %d requests that came at the same time opened a run", opened, n)
	}
	if got := e.Count(t, `SELECT count(*) FROM sync_run WHERE ended_at IS NULL`); got != 1 {
		t.Errorf("%d runs that are not over", got)
	}
}

// The rows of a dataset have a column the source does not declare, and its values are a mark that must not be found anywhere: the
// record keeps the cells of the declared columns only, and the report tells of the column (that the query role cannot read the raw
// records is held by a test of adapter.pgstore).
//
// [REQ-647] [REQ-114]
func TestRqcARawRecordKeepsTheDeclaredColumnsOnly(t *testing.T) {
	const mark = "NOT-DECLARED-9f3a"
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, pgingestrig.RclMappingA))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	texts := pgingestrig.RclTextsA([]string{"RK1,RK1"}, []string{"SV1,Zorvane,sn1,RK1,5,on"}, []string{"u1"})
	texts["ds_rk"] = "rack_id,tag,extra\nRK1,RK1," + mark + "\n"
	report := pgingestrig.FlwWhole(v, t, texts, pgingestrig.RdfT0).Report
	table := pgingestrig.PgiTable(s.Ref, pgschema.TableRawRecord)
	if n := s.E.Count(t, `SELECT count(*) FROM `+table); n != 3 {
		t.Fatalf("%d raw records", n)
	}
	if n := s.E.Count(t, `SELECT count(*) FROM `+table+` WHERE fields::text LIKE '%' || $1 || '%'`, mark); n != 0 {
		t.Errorf("%d raw records hold a value of a column the source does not declare", n)
	}
	if got := s.E.Text(t, `SELECT fields::text FROM `+table+` r JOIN source_dataset d ON d.dataset_no = r.dataset_no WHERE d.dataset_id = 'ds_rk'`); got != "{RK1,RK1}" {
		t.Errorf("the cells of the rack: %s", got)
	}
	told := false
	for _, p := range report.Problems {
		told = told || p.Code == "undeclared_column"
	}
	if !told {
		t.Errorf("the report does not tell of the column the source does not declare: %+v", report.Problems)
	}
}

// rqcCutReader is a reader of the texts that has the run cut off (cancel) once it gave the page that makes the n-th.
type rqcCutReader struct {
	pgingestrig.PgiTexts
	cancel context.CancelFunc
	after  int
	seen   *int
}

func (r rqcCutReader) ReadPages(ctx context.Context, source string, ds ingest.Dataset, opts ingest.PageOptions) iter.Seq2[ingest.Page, error] {
	return func(yield func(ingest.Page, error) bool) {
		for page, err := range r.PgiTexts.ReadPages(ctx, source, ds, opts) {
			if !yield(page, err) {
				return
			}
			if *r.seen++; *r.seen == r.after {
				r.cancel()
			}
		}
	}
}

// A run whose server goes down while it receives is left in its receiving, and the server that takes it over receives the source again
// from its first page and ends it with the KG and the report of a run that was not cut off (the cuts of the later steps are held by the
// tests of the runner, REQ-989).
//
// [REQ-637]
func TestRqcARunCutOffWhileItReceivesIsTakenOverAndEndsAsARunThatWasNot(t *testing.T) {
	texts := dfiParitySteps()[0]
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	a := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	a.Clock.Set(pgingestrig.RdfT0)
	l := pgingestrig.FlwOpen(a, t)
	ctx, cancel := context.WithCancel(s.E.Ctx)
	defer cancel()
	seen := 0
	flow := pgingestrig.FlwFlowOf(a, texts)
	flow.Reader = rqcCutReader{PgiTexts: texts, cancel: cancel, after: 2, seen: &seen}
	res, err := flow.Run(ctx, l, nil)
	if err != nil || res.Left != ingest.LeftShutdown || res.End.Stage != "" || flwStage(s, t, l.No) != ingest.RunReceiving {
		t.Fatalf("a run cut off while it receives came out as %+v (%v), and its record is %s", res, err, flwStage(s, t, l.No))
	}
	b := pgingestrig.FlwServerOf(s, t, "server-b", nil)
	b.Clock.Set(pgingestrig.RdfT0.Add(5 * time.Hour))
	res, err = pgingestrig.FlwFlowOf(b, texts).Run(s.E.Ctx, flwTakeOver(b, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run taken over came out as %+v: %v", res, err)
	}
	if got := pgingestrig.FlwHashText(pgingestrig.FlwHead(b, t)); got != flwFrozen[0] {
		t.Errorf("the KG of the run taken over has the hash %s, and a run that was not cut off %s", got, flwFrozen[0])
	}
	if got := flwReportText(t, res.Report); got != flwFrozenReport {
		t.Errorf("the report of the run taken over is\n%s\nand of a run that was not cut off\n%s", got, flwFrozenReport)
	}
	if n := stlEmpty(s, t); n != 0 {
		t.Errorf("%d staged rows are left", n)
	}
}

// A rack has a key through its room and a second key, its tag. The room is made in the same run, so the key through the room is ready one
// round after the key by the tag: the record that says both joins, late, the object the other record made by the tag alone. They are one
// object, and the computation of everything over the same rows (a run of a source marked for it) changes nothing and leaves no problem.
//
// [REQ-642]
func TestRqcARecordWhoseContextKeyIsReadyLateJoinsTheObjectOfItsOtherKeyAndTheComputationOfEverythingChangesNothing(t *testing.T) {
	s, v := ctlNew(t)
	c := ctlCapture{}
	for ds := range ctlHeaders {
		c[ds] = nil
	}
	c["ds_sites"] = []string{"HQ"}
	c["ds_places"] = []string{"1,HQ,B1,F1,R1"}
	c["ds_racks"] = []string{"K1,HQ,B1,F1,R1,rack a,T1", "K4,,,,,rack a,T1"}
	ctlRun(v, t, c, 0)
	racks := func() string {
		return s.E.Text(t, fmt.Sprintf(`SELECT count(*) || ' ' || COALESCE(string_agg(name, ','), '') FROM "s_%d".object WHERE name LIKE 'rack %%'`, s.Ref.KGNo))
	}
	if got := racks(); !strings.HasPrefix(got, "1 ") {
		t.Fatalf("the two records of the tag are the objects %q", got)
	}
	if got := ctlLinks(s, t, false); len(got) < 1 || !slices.ContainsFunc(got, func(l string) bool {
		return strings.HasPrefix(l, "LOCATED_IN Rack:") && strings.HasSuffix(l, ">Room:R1")
	}) {
		t.Errorf("the rack has no link to its room: %v", got)
	}
	if got := pgingestrig.CtlProblems(s, t); got != "" {
		t.Errorf("the problems of the records: %q", got)
	}
	before, objects := pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)), racks()
	s.E.Exec(t, `UPDATE source_state SET full_compute = true`)
	if rep := ctlRun(v, t, c, 1); rep.Diff.Rows != 0 {
		t.Errorf("the computation of everything changes %d rows: %+v", rep.Diff.Rows, rep.Diff.Tally)
	}
	if after := pgingestrig.FlwHashText(pgingestrig.FlwHead(v, t)); after != before || racks() != objects {
		t.Errorf("the KG is %s and %s after the computation of everything, and was %s and %s", after, racks(), before, objects)
	}
}
