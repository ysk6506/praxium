package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"strings"
	"testing"
)

// msrMulti is one mapping over the two sources of the tests of the links (rclSourceA and rclSourceB): the feeds and the link of the first
// source as rclMappingA has them, the ones of the second as rclMappingB has them (they attach to the racks and servers the first makes), each
// naming its dataset with its source.
const msrMulti = `{"id":"m_multi","refinements":[{"id":"r_sv","input":"src_rcl_a.ds_sv","ops":[{"op":"filter","column":"flag","in":["on"]}]}],
"feeds":[
 {"id":"f_rk","dataset":"src_rcl_a.ds_rk","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"rack_id"}],
  "identity":[{"components":[{"property":"asset_tag","column":"rack_id"}],"priority":1}]},
 {"id":"f_sv","dataset":"r_sv","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_vm","dataset":"src_rcl_a.ds_vm","object_type":"VirtualMachine","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"uuid"}],
  "identity":[{"scheme":"vm_instance_uuid","column":"uuid","priority":1}]},
 {"id":"f_rkb","dataset":"src_rcl_b.ds_rkb","object_type":"Rack","basis":"declared","attributes":[],
  "identity":[{"components":[{"property":"asset_tag","column":"rack_id"}],"priority":1}]},
 {"id":"f_mt","dataset":"src_rcl_b.ds_mt","object_type":"PhysicalServer","basis":"observed","attributes":[],
  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]}],
"links":[
 {"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_sv","columns":["rack_tag"]},"to":{"feed":"f_rk","columns":["tag"]},"condition":"same_key","basis":"declared",
  "attributes":[{"attribute":"position_u","column":"pos"},{"attribute":"face","value":"front"}]},
 {"id":"l_mount_b","link_type":"MOUNTED_IN","from":{"feed":"f_mt","columns":["rack_tag"]},"to":{"feed":"f_rkb","columns":["tag"]},"condition":"same_key","basis":"declared",
  "attributes":[{"attribute":"position_u","column":"pos"}]}]}`

// msrPlans compiles a definition set of the sources and mappings given as a run reads it: a plan for each mapping and source, put together by
// source. It gives the plans by the id of their source.
func msrPlans(t *testing.T, sources []string, mappings ...string) map[string]*ingest.Plan {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	var set ingest.DefinitionSet
	for _, s := range sources {
		src, err := ingest.ParseSource(strings.NewReader(s))
		if err != nil {
			t.Fatal(err)
		}
		set.Sources = append(set.Sources, src)
	}
	for _, m := range mappings {
		mp, err := ingest.ParseMapping(strings.NewReader(m))
		if err != nil {
			t.Fatal(err)
		}
		set.Mappings = append(set.Mappings, mp)
	}
	plans, err := ingest.CompileSet(reg, set)
	if err != nil {
		t.Fatal(err)
	}
	merged, err := ingest.MergePlansBySource(reg, plans)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*ingest.Plan{}
	for _, p := range merged {
		out[p.Source.ID] = p
	}
	return out
}

var msrTextsB = pgingestrig.RclTextsB([]string{"RA,RK1", "RB,RK2"}, []string{"M7,Zorvane,sn7,RK1,5", "M9,Zorvane,sn9,RK2,6"})

var msrStepsA = []pgingestrig.PgiTexts{
	pgingestrig.RclTextsA([]string{"RA,RK1", "RB,RK2"}, []string{"SV7,Zorvane,sn7,RK1,3,on"}, []string{"u1"}),
	// a server comes, a server moves to the other rack, a virtual machine goes
	pgingestrig.RclTextsA([]string{"RA,RK1", "RB,RK2"}, []string{"SV7,Zorvane,sn7,RK2,3,on", "SV8,Zorvane,sn8,RK1,4,on"}, nil),
	// a rack goes, a server is switched off (a rule filters it out), another comes
	pgingestrig.RclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK2,3,off", "SV8,Zorvane,sn8,RK1,4,on", "SV9,Zorvane,sn9,RK1,5,on"}, []string{"u2"}),
}

// msrSteps runs the steps of the first source one after another, the second source after the first, and gives what the KG is after each step.
func msrSteps(t *testing.T, planA, planB *ingest.Plan, stepsA []pgingestrig.PgiTexts) (*pgingestrig.PrkKG, []string) {
	t.Helper()
	k := pgingestrig.PrkNew(t, planA, planB, false)
	var got []string
	n := 0
	for i, texts := range stepsA {
		pgingestrig.PrkOK(t, fmt.Sprintf("the first source, step %d", i), pgingestrig.PrkRun(t, k.Va, texts, n))
		n++
		if i == 0 {
			pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, k.Vb, msrTextsB, n))
			n++
		}
		got = append(got, pgingestrig.GrdContent(k.A, t))
	}
	return &k, got
}

// [REQ-478] [REQ-634]
// A mapping that reads two sources makes the KG that the mappings of the two sources, each of its own, make; and when only the first source changes,
// the run of that source (which computes what its records touch) leaves the KG that the computation of everything makes: the one a KG that is made
// of the last state of the sources has, and the one the run that accepts a change of the definitions makes of the same KG.
func TestMsrAMappingOverTwoSourcesMakesTheKGOfTwoMappingsAndAnIncrementalRunOfOneSourceIsTheComputationOfEverything(t *testing.T) {
	multi := msrPlans(t, []string{pgingestrig.RclSourceA, pgingestrig.RclSourceB}, msrMulti)
	if len(multi) != 2 || multi["src_rcl_a"] == nil || multi["src_rcl_b"] == nil {
		t.Fatalf("the plans are of %d sources", len(multi))
	}
	// the same two sources with a mapping of its own for each
	classicA := pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, msrClassicA)
	classicB := pgingestrig.PgiPlan(t, pgingestrig.RclSourceB, pgingestrig.RclMappingB)
	k, got := msrSteps(t, multi["src_rcl_a"], multi["src_rcl_b"], msrStepsA)
	_, want := msrSteps(t, classicA, classicB, msrStepsA)
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("step %d: the KG of the mapping over two sources is\n%s\nand the one of the two mappings\n%s", i, got[i], want[i])
		}
	}
	if !strings.Contains(got[len(got)-1], "SV9") || strings.Contains(got[len(got)-1], " u1 ") {
		t.Errorf("the last step left the KG as\n%s", got[len(got)-1])
	}
	// the computation of everything on the same KG: the definitions change (the order of the sources), the run accepts it and computes all
	// (the ranks keep the order of the sources the ids give, so that the KG is the same whatever the order the sources are computed in)
	ranked := func(src string, rank int) string {
		return strings.Replace(src, `"adapter":"file"`, fmt.Sprintf(`"rank":%d,"adapter":"file"`, rank), 1)
	}
	again := msrPlans(t, []string{ranked(pgingestrig.RclSourceA, 0), ranked(pgingestrig.RclSourceB, 1)}, msrMulti)
	before := pgingestrig.GrdContent(k.A, t)
	pgingestrig.PrkServe(k, t, again["src_rcl_a"], again["src_rcl_b"])
	_, res := pgingestrig.PrkGo(k.Va, t, msrStepsA[len(msrStepsA)-1], 9, pgingestrig.PrkService(k.A, t, ingest.GuardDefinitionsChanged))
	pgingestrig.PrkOK(t, "the run that computes everything", res)
	if after := pgingestrig.GrdContent(k.A, t); after != before {
		t.Errorf("the computation of everything changed the KG the incremental runs made:\n%s\n---\n%s", before, after)
	}
	// and when only the second source changes (a mount is added), its incremental run is the computation of everything too
	moreB := pgingestrig.RclTextsB([]string{"RA,RK1", "RB,RK2"}, []string{"M7,Zorvane,sn7,RK1,5", "M9,Zorvane,sn9,RK2,6", "M8,Zorvane,sn8,RK2,7"})
	pgingestrig.PrkOK(t, "the second source changed", pgingestrig.PrkRun(t, k.Vb, moreB, 10))
	before = pgingestrig.GrdContent(k.A, t)
	again = msrPlans(t, []string{ranked(pgingestrig.RclSourceA, 1), ranked(pgingestrig.RclSourceB, 2)}, msrMulti)
	pgingestrig.PrkServe(k, t, again["src_rcl_a"], again["src_rcl_b"])
	_, res = pgingestrig.PrkGo(k.Vb, t, moreB, 11, pgingestrig.PrkService(k.B, t, ingest.GuardDefinitionsChanged))
	pgingestrig.PrkOK(t, "the run of the second source that computes everything", res)
	if after := pgingestrig.GrdContent(k.A, t); after != before {
		t.Errorf("the computation of everything changed the KG the run of the second source made:\n%s\n---\n%s", before, after)
	}
}

// msrClassicA is the first source's mapping of rclMappingA, with the link of its own.
const msrClassicA = pgingestrig.RclMappingA

// msrWait is one mapping whose first source's servers are mounted in racks that the second source makes: the rack the link goes to is found by
// its identity from the rows of the servers (a feed that attaches), and made by the second source.
const msrWait = `{"id":"m_wait","feeds":[
 {"id":"f_sv","dataset":"src_rcl_a.ds_sv","object_type":"PhysicalServer","creates_objects":true,"basis":"observed","attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_rkref","dataset":"src_rcl_a.ds_sv","object_type":"Rack","basis":"declared","attributes":[],
  "identity":[{"components":[{"property":"asset_tag","column":"rack_tag"}],"priority":1}]},
 {"id":"f_rkb","dataset":"src_rcl_b.ds_rkb","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"rack_id"}],
  "identity":[{"components":[{"property":"asset_tag","column":"rack_id"}],"priority":1}]}],
"links":[{"id":"l_mount","link_type":"MOUNTED_IN","from":{"feed":"f_sv","columns":["rack_tag"]},"to":{"feed":"f_rkref","columns":["rack_tag"]},"condition":"same_key","basis":"declared",
  "attributes":[{"attribute":"position_u","column":"pos"}]}]}`

var msrWaitA = pgingestrig.RclTextsA(nil, []string{"SV7,Zorvane,sn7,RK1,3,on", "SV8,Zorvane,sn8,RK2,4,on"}, nil)

var msrWaitB = pgingestrig.RclTextsB([]string{"RK1,x", "RK2,y"}, nil)

// msrCount is how many of a kind the report has.
func msrCount(counts []ingest.ReportCount, code string) int {
	for _, c := range counts {
		if c.Code == code {
			return c.Count
		}
	}
	return 0
}

// msrProblemRows is the problems of the records of the kinds given that the KG keeps.
func msrProblemRows(s *pgingestrig.RdfSetup, t *testing.T, kinds ...string) int {
	t.Helper()
	return int(s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".record_problem WHERE kind = ANY($1::text::text[])`, s.Ref.KGNo), pgingest.TextArray(kinds)))
}

// [REQ-478]
// A value and a link that point at an object only a source the KG has not collected makes are counted as waiting for that source and are no
// problem; the run that collects the source resolves them. With the second source known to the KG as collected they are problems.
func TestMsrWhatWaitsForASourceThatIsNotCollectedIsCountedAndIsNoProblemAndTheRunThatCollectsItResolvesIt(t *testing.T) {
	plans := msrPlans(t, []string{pgingestrig.RclSourceA, pgingestrig.RclSourceB}, msrWait)
	planA, planB := plans["src_rcl_a"], plans["src_rcl_b"]
	kinds := []string{ingest.ProblemOrphanValue, ingest.ProblemLinkTarget}
	// the control: a KG whose second source is collected (it has none of its records yet) says what the rows lack as problems
	control := pgingestrig.PrkNew(t, planA, planB, false)
	res := pgingestrig.PrkRun(t, control.Va, msrWaitA, 0)
	pgingestrig.PrkOK(t, "the control", res)
	if n, m := msrCount(res.Report.Problems, ingest.ProblemOrphanValue), msrCount(res.Report.Problems, ingest.ProblemLinkTarget); n != 2 || m != 2 || len(res.Report.Waiting) != 0 {
		t.Fatalf("with the second source collected the problems are %+v and what waits %+v", res.Report.Problems, res.Report.Waiting)
	}
	// the second source is not put to the KG
	s := pgingestrig.RdfNew(t, planA)
	v := pgingestrig.FlwServerOf(s, t, "server-a", map[int64]*ingest.Plan{s.Ref.SrcNo: planA})
	v.Plans.WithUncollected([]*ingest.Plan{planB})
	res = pgingestrig.PrkRun(t, v, msrWaitA, 0)
	pgingestrig.PrkOK(t, "the first source", res)
	r := res.Report
	if msrCount(r.Waiting, ingest.ProblemOrphanValue) != 2 || msrCount(r.Waiting, ingest.ProblemLinkTarget) != 2 || len(r.WaitingSources) != 1 || r.WaitingSources[0] != "src_rcl_b" {
		t.Errorf("what waits is %+v for %v", r.Waiting, r.WaitingSources)
	}
	if msrCount(r.Problems, ingest.ProblemOrphanValue)+msrCount(r.Problems, ingest.ProblemLinkTarget) != 0 || msrProblemRows(s, t, kinds...) != 0 {
		t.Errorf("what waits is a problem: %+v, %d rows", r.Problems, msrProblemRows(s, t, kinds...))
	}
	if links := strings.Count(pgingestrig.GrdContent(s, t), "\nl "); links != 0 {
		t.Errorf("the KG has %d links before the racks are there", links)
	}
	// the second source is collected: its run makes the racks, and what waited is solved
	ref := s.E.Attach(t, s.Kg, planB)
	b := &pgingestrig.RdfSetup{E: s.E, Kg: s.Kg, Plan: planB, Ref: ref}
	both := map[int64]*ingest.Plan{s.Ref.SrcNo: planA, ref.SrcNo: planB}
	va, vb := pgingestrig.FlwServerOf(s, t, "server-a2", both), pgingestrig.FlwServerOf(b, t, "server-b", both)
	res = pgingestrig.PrkRun(t, vb, msrWaitB, 1)
	pgingestrig.PrkOK(t, "the second source", res)
	// the run of the second source resolves the rows of the first that wait for it (the unresolved references are starting records of every run)
	if links := strings.Count("\n"+pgingestrig.GrdContent(s, t), "\nl "); links != 2 {
		t.Errorf("the run that collects the second source made %d links, and %+v waits", links, res.Report.Waiting)
	}
	res = pgingestrig.PrkRun(t, va, msrWaitA, 2)
	pgingestrig.PrkOK(t, "the first source again", res)
	if len(res.Report.Waiting) != 0 || msrProblemRows(s, t, kinds...) != 0 || msrProblemRows(s, t, ingest.ProblemLinkTarget, ingest.ProblemOrphanValue, ingest.ProblemContextParent) != 0 {
		t.Errorf("after the second source is collected %+v waits and %d problems are kept", res.Report.Waiting, msrProblemRows(s, t, kinds...))
	}
	if content := pgingestrig.GrdContent(s, t); strings.Count("\n"+content, "\nl ") != 2 {
		t.Errorf("the links are not made:\n%s", content)
	}
}

// [REQ-478]
// What waits is decided by the plans: a feed that makes objects whose parent is made by a source that is not collected waits for it, a feed that
// attaches values waits for the objects of its type, and nothing waits for a type no source that is not collected makes.
func TestMsrAParentOrAValueWaitsOnlyForATypeASourceNotCollectedMakes(t *testing.T) {
	collected := pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON)
	// a second source that makes rooms, by the key the racks of the first look their room up by
	room := `{"feeds":[{"id":"f_room","dataset":"ds_places","object_type":"Room","creates_objects":true,"basis":"declared","attributes":[{"attribute":"name","column":"room"}],
	"identity":[{"components":[{"context":"LOCATED_IN","parent":{"object_type":"Floor","identity":{"components":[{"context":"LOCATED_IN","parent":{"object_type":"Building","identity":{"components":[{"context":"LOCATED_IN","parent":{"object_type":"Site","identity":{"components":[{"property":"site_code","column":"site"}]}}},{"property":"name","column":"building"}]}}},{"property":"name","column":"floor"}]}}},{"property":"name","column":"room"}],"priority":1}]}]}`
	other := pgingestrig.PgiPlan(t, strings.Replace(pgingestrig.PgiSourceJSON, `"id":"src_pgi"`, `"id":"src_pgi2"`, 1), room)
	bundle, err := ingest.NewPlanBundle(map[int64]*ingest.Plan{1: collected})
	if err != nil {
		t.Fatal(err)
	}
	if refs := bundle.WaitingRefs(); len(refs) != 0 {
		t.Fatalf("with every source collected %+v waits", refs)
	}
	bundle.WithUncollected([]*ingest.Plan{other})
	refs := bundle.WaitingRefs()
	if len(refs) != 1 || refs[0] != (ingest.WaitingRef{SrcNo: 1, Def: 0}) {
		t.Errorf("the rack feed, which has a room for its parent, is the only one that waits: %+v", refs)
	}
	if got := bundle.WaitingSources(); len(got) != 1 || got[0] != "src_pgi2" {
		t.Errorf("it waits for %v", got)
	}
}
