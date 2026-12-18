package pgingest

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// A key of exactly three contexts, ingested from the first row to the KG (ADR-0262, ADR-0263). The standard model has no such key (its largest has two), so the test makes the model
// one: the limit of a scheduler for a project is also scoped to a region. The registry is given to the compile and to the applier of the server; the rest is the server as it is. Every
// helper starts with rpc. The data is made up.

const rpcCtx3Source = `{"id":"src_rpc3","name":"rpc3","adapter":"file","datasets":[
 {"id":"ds_scheds","parser":"csv","natural_key":["sid"],"columns":[{"name":"sid"},{"name":"fam"},{"name":"cluster"}]},
 {"id":"ds_projects","parser":"csv","natural_key":["code"],"columns":[{"name":"code"}]},
 {"id":"ds_regions","parser":"csv","natural_key":["code"],"columns":[{"name":"code"}]},
 {"id":"ds_limits","parser":"csv","natural_key":["row_id"],"columns":[{"name":"row_id"},{"name":"fam"},{"name":"cluster"},{"name":"project"},{"name":"region"},{"name":"kind"}]}]}`

var rpcCtx3Key = ctlKey(ctlCtx("MANAGED_BY", "Scheduler", mckSchedKey), ctlCtx("APPLIES_TO", "Project", mckProjectKey),
	ctlCtx("SCOPED_TO", "Region", ctlKey(ctlProp("code", "region"))), ctlProp("limit_kind", "kind"))

var rpcCtx3Mapping = `{"feeds":[` + strings.Join([]string{
	ctlFeed("f_sched", "ds_scheds", "Scheduler", "sid", mckSchedKey),
	ctlFeed("f_project", "ds_projects", "Project", "code", ctlKey(ctlProp("project_code", "code"))),
	ctlFeed("f_region", "ds_regions", "Region", "code", ctlKey(ctlProp("code", "code"))),
	`{"id":"f_limit","dataset":"ds_limits","object_type":"UsageLimit","creates_objects":true,"retires_objects":true,"basis":"declared",` +
		`"attributes":[{"attribute":"name","column":"row_id"},{"attribute":"limit_kind","column":"kind"}],"identity":[` + rpcCtx3Key + `]}`,
}, ",") + `]}`

// rpcRegistry is the standard model with the link SCOPED_TO made up, and the key of the limit with it as its third context.
func rpcRegistry(t *testing.T) *model.Registry {
	t.Helper()
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	defs = defs.Clone()
	scoped := defs.LinkTypes[0]
	scoped.ID, _ = kernel.ParseID[model.LinkTypeKind]("lt.scoped_to")
	scoped.LinkTypeNo = 9000
	scoped.Name, scoped.Aliases, scoped.Properties, scoped.Crosswalk, scoped.Description = "SCOPED_TO", nil, nil, nil, "made up for a test"
	bid, err := kernel.ParseID[model.BindingKind]("bd.scoped_to.usage_limit.region")
	if err != nil {
		t.Fatal(err)
	}
	scoped.Bindings = []model.Binding{{ID: bid, From: model.Endpoint{Kind: "type", Ref: "ot.usage_limit"}, To: model.Endpoint{Kind: "type", Ref: "ot.region"}, Cardinality: "N:1"}}
	defs.LinkTypes = append(defs.LinkTypes, scoped)
	for i, ot := range defs.ObjectTypes {
		if ot.Name == "UsageLimit" {
			key := defs.ObjectTypes[i].IdentityKeys[0]
			key.Components = append(append(append([]model.KeyComponent{}, key.Components[:2]...), model.KeyComponent{Context: scoped.ID}), key.Components[2:]...)
			defs.ObjectTypes[i].IdentityKeys = []model.IdentityKey{key}
		}
	}
	reg, err := model.NewRegistry(defs)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func rpcCtx3Texts(limits ...string) pgiTexts {
	return pgiTexts{
		"ds_scheds":   "sid,fam,cluster\nS1,slurm,c1\nS2,slurm,c2\n",
		"ds_projects": "code\nP1\nP2\n",
		"ds_regions":  "code\nR1\nR2\nR3\n",
		"ds_limits":   "row_id,fam,cluster,project,region,kind\n" + strings.Join(append(append([]string{}, limits...), ""), "\n"),
	}
}

// rpcLinks is the links the KG has open, each as its type, its two ends (type and name), by the registry given.
func rpcLinks(s *rdfSetup, t *testing.T, reg *model.Registry) []string {
	t.Helper()
	snap, err := s.e.pst.Snapshot(s.e.ctx, graph.ReadPoint{KG: s.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	objects, err := snap.ScanObjects(s.e.ctx, graph.ObjectID{}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	names := map[graph.ObjectID]string{}
	for _, o := range objects {
		if o.SeqTo == 0 {
			ot, _ := reg.ObjectTypeByNo(o.TypeNo)
			names[o.ID] = ot.Name + ":" + o.Name
		}
	}
	links, err := snap.ScanLinks(s.e.ctx, graph.LinkID{}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range links {
		if l.SeqTo != 0 {
			continue
		}
		lt, _ := reg.LinkTypeByNo(l.TypeNo)
		out = append(out, fmt.Sprintf("%s %s>%s", lt.Name, ctlName(names, l.Src), ctlName(names, l.Dst)))
	}
	sort.Strings(out)
	return out
}

// rpcPlan is the plan of the source and the mapping, compiled by the registry given.
func rpcPlan(t *testing.T, reg *model.Registry) *ingest.Plan {
	t.Helper()
	src, err := ingest.ParseSource(strings.NewReader(rpcCtx3Source))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ingest.ParseMapping(strings.NewReader(rpcCtx3Mapping))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := ingest.CompileScale(reg, src, m)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// rpcServer is the server of the plan, with an applier that knows the registry given.
func rpcServer(t *testing.T, reg *model.Registry) (*rdfSetup, *flwServer) {
	t.Helper()
	s := rdfNew(t, rpcPlan(t, reg))
	v := flwServerOf(s, t, "server-a", nil)
	app, err := graph.NewApplier(s.e.pst, reg, graph.NewTestKeyProvider("rcp"), v.clock, kernel.NewSequentialIDs(), graph.Options{Semantic: 1, LeaseTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	v.app = app
	return s, v
}

// rpcHead is the hash of the KG and its rows as its head keeps them. The KG is not checked against its rows (Verify), as the other tests do: the store of a test server holds the standard
// model only, so the sums it keeps per type do not know the link made up for this test.
func rpcHead(s *rdfSetup, t *testing.T) string {
	t.Helper()
	h, err := s.e.pst.Head(s.e.ctx, s.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	return flwHashText(h.Hash)
}

func rpcLimitLinks(links []string) []string {
	var out []string
	for _, l := range links {
		if strings.Contains(l, " UsageLimit:") {
			out = append(out, l)
		}
	}
	return out
}

// A limit whose key has three contexts is made for each of its three parents and its kind, with the three links; two limits that differ only in the region are two objects; a limit
// whose region nobody makes is not made and says so (and the report counts it once); the same capture again changes nothing; and a limit whose region another row changes is a new
// object, at the end of a whole run against a real database.
//
// [REQ-1993]
func TestRpcAKeyOfThreeContextsIsIngestedFromTheRowsToTheKG(t *testing.T) {
	reg := rpcRegistry(t)
	s, v := rpcServer(t, reg)
	rows := []string{"L1,slurm,c1,P1,R1,quota", "L2,slurm,c1,P1,R2,quota", "L3,slurm,c1,P2,R1,quota", "L4,slurm,c2,P1,R1,quota", "L5,slurm,c1,P1,R9,quota"}
	res := flwWhole(v, t, rpcCtx3Texts(rows...), rdfT0)
	want := []string{
		"APPLIES_TO UsageLimit:L1>Project:P1", "APPLIES_TO UsageLimit:L2>Project:P1", "APPLIES_TO UsageLimit:L3>Project:P2", "APPLIES_TO UsageLimit:L4>Project:P1",
		"MANAGED_BY UsageLimit:L1>Scheduler:S1", "MANAGED_BY UsageLimit:L2>Scheduler:S1", "MANAGED_BY UsageLimit:L3>Scheduler:S1", "MANAGED_BY UsageLimit:L4>Scheduler:S2",
		"SCOPED_TO UsageLimit:L1>Region:R1", "SCOPED_TO UsageLimit:L2>Region:R2", "SCOPED_TO UsageLimit:L3>Region:R1", "SCOPED_TO UsageLimit:L4>Region:R1",
	}
	got := rpcLimitLinks(rpcLinks(s, t, reg))
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the links of the limits are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if n := rpcCount(res.Report.Problems, "context_parent_missing"); n != 1 || res.Report.Identify.Unresolved != 1 {
		t.Errorf("the limit whose region nobody makes: problems %d, unresolved %d, want 1 and 1", n, res.Report.Identify.Unresolved)
	}
	if n := rpcOwnUnresolved(prkKG{}, v, t); n != 1 {
		t.Errorf("the KG holds %d records without an object, want 1", n)
	}
	// The index has a line for each of the four limits, under two schedulers; the limits that differ in the first context only (L1 and L4) have one signature, so three.
	keys := s.e.text(t, fmt.Sprintf(`SELECT count(*) || '/' || count(DISTINCT k.ctx_no) || '/' || count(DISTINCT k.sig_hash) FROM "s_%d".object_key k
		JOIN "s_%d".object o ON o.obj_no = k.obj_no WHERE o.retired_seq IS NULL AND o.name LIKE 'L%%' AND k.ctx_no <> 0`, s.ref.KGNo, s.ref.KGNo))
	if keys != "4/2/3" {
		t.Errorf("the index of the keys of the limits (rows/parents/signatures) is %s, want 4/2/3", keys)
	}
	head := rpcHead(s, t)
	flwWhole(v, t, rpcCtx3Texts(rows...), rdfT0.Add(time.Hour))
	if again := rpcHead(s, t); again != head {
		t.Errorf("the same capture again changed the KG: %s then %s", head, again)
	}
	// The region of L2 is another one (R3): its key is another, so it is a new object, and the old one retires.
	moved := append([]string{}, rows...)
	moved[1] = "L2,slurm,c1,P1,R3,quota"
	flwWhole(v, t, rpcCtx3Texts(moved...), rdfT0.Add(2*time.Hour))
	want[9] = "SCOPED_TO UsageLimit:L2>Region:R3"
	if got := rpcLimitLinks(rpcLinks(s, t, reg)); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the links of the limits after the move are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
