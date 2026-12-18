package pgingest

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The keys that have more than one context (ADR-0262). Every helper and constant the tests add starts with mck, so that none meets a name
// of another test file of this folder. The data is made up.

const mckSource = `{"id":"src_mck","name":"mck","adapter":"file","datasets":[
 {"id":"ds_scheds","parser":"csv","natural_key":["sid"],"columns":[{"name":"sid"},{"name":"fam"},{"name":"cluster"}]},
 {"id":"ds_projects","parser":"csv","natural_key":["code"],"columns":[{"name":"code"}]},
 {"id":"ds_limits","parser":"csv","natural_key":["row_id"],"columns":[{"name":"row_id"},{"name":"fam"},{"name":"cluster"},{"name":"project"},{"name":"kind"}]}]}`

var (
	mckSchedKey   = ctlKey(ctlProp("scheduler_family", "fam"), ctlProp("cluster_name", "cluster"))
	mckProjectKey = ctlKey(ctlProp("project_code", "project"))
	mckLimitKey   = ctlKey(ctlCtx("MANAGED_BY", "Scheduler", mckSchedKey), ctlCtx("APPLIES_TO", "Project", mckProjectKey), ctlProp("limit_kind", "kind"))
)

// mckMapping makes the schedulers, the projects and the limits, whose key is the scheduler, the project and the kind.
var mckMapping = `{"feeds":[` + strings.Join([]string{
	ctlFeed("f_sched", "ds_scheds", "Scheduler", "sid", mckSchedKey),
	ctlFeed("f_project", "ds_projects", "Project", "code", ctlKey(ctlProp("project_code", "code"))),
	`{"id":"f_limit","dataset":"ds_limits","object_type":"UsageLimit","creates_objects":true,"retires_objects":true,"basis":"declared",` +
		`"attributes":[{"attribute":"name","column":"row_id"},{"attribute":"limit_kind","column":"kind"}],"identity":[` + mckLimitKey + `]}`,
}, ",") + `]}`

// mckTexts is the files of a capture: the schedulers, the projects and the limits (each as its row).
func mckTexts(scheds, projects, limits []string) pgiTexts {
	return pgiTexts{
		"ds_scheds":   "sid,fam,cluster\n" + strings.Join(append(append([]string{}, scheds...), ""), "\n"),
		"ds_projects": "code\n" + strings.Join(append(append([]string{}, projects...), ""), "\n"),
		"ds_limits":   "row_id,fam,cluster,project,kind\n" + strings.Join(append(append([]string{}, limits...), ""), "\n"),
	}
}

// mckKeys is the lines of the index of the keys of the limits: the number of its objects, of its parents (the first context) and of its
// distinct signatures.
func mckKeys(s *rdfSetup, t *testing.T) string {
	t.Helper()
	return s.e.text(t, fmt.Sprintf(`SELECT count(*) || '/' || count(DISTINCT k.ctx_no) || '/' || count(DISTINCT k.sig_hash) FROM "s_%d".object_key k
		JOIN "s_%d".object o ON o.obj_no = k.obj_no WHERE o.retired_seq IS NULL AND o.name LIKE 'L%%' AND k.ctx_no <> 0`, s.ref.KGNo, s.ref.KGNo))
}

// A key of two contexts keeps its objects apart by both parents (ADR-0262): two limits of one kind under one scheduler and two projects
// are two objects, as two limits of the other scheduler and the same project and kind are; each has the two links of its contexts, the
// same capture again changes nothing, a limit whose project another row changes is a new object, and a limit whose project has no row
// is not made and says so.
//
// [REQ-1980] [REQ-1981] [REQ-1982]
func TestMckAKeyOfTwoContextsKeepsItsObjectsApartByBothParentsAndMakesBothLinks(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, mckSource, mckMapping))
	v := flwServerOf(s, t, "server-a", nil)
	v.sizes.LinkLines = 3
	scheds := []string{"S1,slurm,c1", "S2,slurm,c2"}
	projects := []string{"P1", "P2"}
	limits := []string{"L1,slurm,c1,P1,quota", "L2,slurm,c1,P2,quota", "L3,slurm,c2,P1,quota", "L4,slurm,c1,P1,max_runtime", "L5,slurm,c1,P9,quota"}
	flwWhole(v, t, mckTexts(scheds, projects, limits), rdfT0)
	want := []string{
		"APPLIES_TO UsageLimit:L1>Project:P1", "APPLIES_TO UsageLimit:L2>Project:P2", "APPLIES_TO UsageLimit:L3>Project:P1", "APPLIES_TO UsageLimit:L4>Project:P1",
		"MANAGED_BY UsageLimit:L1>Scheduler:S1", "MANAGED_BY UsageLimit:L2>Scheduler:S1", "MANAGED_BY UsageLimit:L3>Scheduler:S2", "MANAGED_BY UsageLimit:L4>Scheduler:S1",
	}
	first := ctlLinks(s, t, false)
	var got []string
	for _, l := range first {
		if strings.Contains(l, "UsageLimit") {
			got = append(got, l)
		}
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the links of the limits are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if p := ctlProblems(s, t); p != "ds_limits/L5/context_parent_missing" {
		t.Errorf("the problems of the records are %q, want the limit whose project has no row", p)
	}
	h := flwHead(v, t)
	// the same capture again changes nothing
	flwWhole(v, t, mckTexts(scheds, projects, limits), rdfT0.Add(13*time.Hour))
	if h2 := flwHead(v, t); flwHashText(h2) != flwHashText(h) {
		t.Errorf("the same capture again changed the KG: %s, was %s", flwHashText(h2), flwHashText(h))
	}
	// the project of a row changes: its key is another, so it is another object and the old one retires
	limits[1] = "L2,slurm,c1,P3,quota"
	flwWhole(v, t, mckTexts(scheds, append(projects, "P3"), limits), rdfT0.Add(26*time.Hour))
	if got := ctlLinks(s, t, false); !strings.Contains(strings.Join(got, "\n"), "APPLIES_TO UsageLimit:L2>Project:P3") {
		t.Errorf("the limit L2 is not linked to the project P3 after the change:\n%s", strings.Join(got, "\n"))
	}
	// the index has a line for each of the four open limits, under two schedulers; the limits of the first project and kind under the two
	// schedulers have one signature, as their keys differ in the first context only
	if k := mckKeys(s, t); k != "4/2/3" {
		t.Errorf("the index of the keys of the limits says %s, want 4 lines under 2 schedulers with 3 signatures", k)
	}
}

// A run that waits for its review and makes the parents of a key of two contexts together with the objects keyed by them is confirmed once: the difference the confirm computes
// again is the one that was shown, whatever numbers the parents got from the sequences (ADR-0237, ADR-0262: the digest and the signature use the references of the parents).
//
// [REQ-1987]
func TestMckTheDigestOfAReviewedRunThatMakesTheParentsOfTwoContextsIsTheOneThatWasShown(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, mckSource, mckMapping))
	v := flwServerOf(s, t, "server-a", nil)
	texts := mckTexts([]string{"S1,slurm,c1", "S2,slurm,c2"}, []string{"P1", "P2"}, []string{"L1,slurm,c1,P1,quota", "L2,slurm,c1,P2,quota", "L3,slurm,c2,P1,quota"})
	v.clock.Set(rdfT0)
	l, err := s.e.st.OpenRun(s.e.ctx, ingest.RunOpen{KG: s.kg.ID, Source: s.plan.Source.ID, Owner: v.owner, Term: time.Minute, DefinitionSet: v.plans.DefinitionSet(),
		ApplyMode: ingest.ApplyAfterConfirmation})
	if err != nil {
		t.Fatal(err)
	}
	res, err := flwFlowOf(v, texts).Run(s.e.ctx, l, nil)
	if err != nil || res.Left != ingest.LeftAwaiting {
		t.Fatalf("the run that waits for its review came out as %+v: %v", res, err)
	}
	l2, err := s.e.st.ConfirmReview(s.e.ctx, l.No, v.owner, time.Minute, v.plans.DefinitionSet(), ingest.RunSet{})
	if err != nil {
		t.Fatal(err)
	}
	res, err = flwFlowOf(v, texts).Run(s.e.ctx, l2, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the confirmed run came out as %+v: %v", res, err)
	}
	if got := s.e.text(t, `SELECT counts #>> '{review,changed}' FROM sync_run WHERE run_no = $1`, l.No); got == "true" {
		t.Errorf("the confirm found another difference than the one shown")
	}
	if k := mckKeys(s, t); k != "3/2/2" {
		t.Errorf("the index of the keys of the limits says %s, want 3 lines under 2 schedulers with 2 signatures", k)
	}
}

// The signature the database makes of a key with two or three parents is the one the Go side makes (graph.MixKeySignature): the writer of the applier and the identification must find
// the same line, and a merge of the parents makes the line of a child under the survivor with graph.RekeyParent (ADR-0263).
//
// [REQ-1981] [REQ-1988]
func TestMckTheSignatureTheDatabaseMakesOfSeveralParentsIsTheOneTheGoSideMakes(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, mckSource, mckMapping))
	base := []byte("0123456789abcdef")
	lit := "'\\x" + hex.EncodeToString(base) + "'::bytea"
	for _, parents := range [][]string{{"obj_one"}, {"obj_one", "obj_two"}} {
		sql := xorSQL(lit, mixSQL(2, "'"+parents[0]+"'"))
		if len(parents) == 2 {
			sql = xorSQL(sql, mixSQL(3, "'"+parents[1]+"'"))
		}
		got := s.e.text(t, "SELECT encode("+sql+", 'hex')")
		if want := hex.EncodeToString(graph.MixKeySignature(base, parents)); got != want {
			t.Errorf("the database makes %s of the parents %v, the Go side makes %s", got, parents, want)
		}
	}
	// a parent put in another's place by the Go side is the signature of the key with the other parent
	moved := graph.RekeyParent(graph.MixKeySignature(base, []string{"obj_one", "obj_two"}), 2, "obj_one", "obj_three")
	if string(moved) != string(graph.MixKeySignature(base, []string{"obj_three", "obj_two"})) {
		t.Errorf("RekeyParent does not give the signature of the key with the other parent")
	}
}

// A record whose key has several parents of which only some are found says which parents are not, by the link type, the type and the name of the key of the parent, and never by a
// value of the record (ADR-0263).
//
// [REQ-1981]
func TestMckARecordWhoseParentsAreNotAllFoundSaysWhichIsNot(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, mckSource, mckMapping))
	v := flwServerOf(s, t, "server-a", nil)
	v.sizes.LinkLines = 3
	limits := []string{"L1,slurm,c1,P1,quota", "L5,slurm,c1,P9,quota", "L6,slurm,c9,P1,quota", "L7,slurm,c9,P9,quota"}
	flwWhole(v, t, mckTexts([]string{"S1,slurm,c1"}, []string{"P1"}, limits), rdfT0)
	rows := s.e.text(t, fmt.Sprintf(`SELECT COALESCE(string_agg(p.key || '=' || p.reason, E'\n' ORDER BY p.key COLLATE "C"), '') FROM "s_%d".record_problem p WHERE p.kind = 'context_parent_missing'`, s.ref.KGNo))
	got := map[string]string{}
	for _, line := range strings.Split(rows, "\n") {
		k, reason, _ := strings.Cut(line, "=")
		got[k] = reason
	}
	has := func(key, want string, absent ...string) {
		t.Helper()
		reason, ok := got[key]
		if !ok || !strings.Contains(reason, want) {
			t.Errorf("the reason of %s is %q, wanted it to name %q", key, reason, want)
		}
		for _, a := range absent {
			if strings.Contains(reason, a) {
				t.Errorf("the reason of %s is %q, which names %q that is found or a value", key, reason, a)
			}
		}
	}
	has("L5", "APPLIES_TO Project", "MANAGED_BY", "P9", "c1")
	has("L6", "MANAGED_BY Scheduler", "APPLIES_TO", "c9")
	has("L7", "APPLIES_TO Project", "P9", "c9")
	if !strings.Contains(got["L7"], "MANAGED_BY Scheduler") {
		t.Errorf("the reason of L7 is %q, wanted it to name both parents", got["L7"])
	}
}
