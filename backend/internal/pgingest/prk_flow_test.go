package pgingest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The order of the sources of a KG on a real server (ADR-0148, ADR-0150): two sources that find the same servers by their serial, each
// with a name of its own for them. Every helper here starts with prk, so that none meets a name of another test file of this folder; they
// declare no method.

// prkPlans are the plans of the two sources with the ranks given (a rank below 0 leaves the field out): the first one names a server by its
// asset id (SV...), the second one by its mount (M...), and both make the servers, so that one serial is one server whatever the source.
func prkPlans(t *testing.T, rankA, rankB int) (*ingest.Plan, *ingest.Plan) {
	t.Helper()
	ranked := func(src string, rank int) string {
		if rank < 0 {
			return src
		}
		return strings.Replace(src, `"adapter":"file"`, fmt.Sprintf(`"rank":%d,"adapter":"file"`, rank), 1)
	}
	return pgiPlan(t, ranked(rclSourceA, rankA), rclMappingA), pgiPlan(t, ranked(rclSourceB, rankB), rclMappingBOwn)
}

// prkKG is a KG with the two sources put to it, and a server of each source's runs with the plans of both.
type prkKG struct {
	a, b   *rdfSetup
	va, vb *flwServer
}

// prkNew makes the KG with the plans given, the source of the first plan put to it first unless bFirst.
func prkNew(t *testing.T, planA, planB *ingest.Plan, bFirst bool) prkKG {
	t.Helper()
	var a, b *rdfSetup
	if bFirst {
		b = rdfNew(t, planB)
		a = &rdfSetup{e: b.e, kg: b.kg, plan: planA, ref: b.e.attach(t, b.kg, planA)}
	} else {
		a = rdfNew(t, planA)
		b = &rdfSetup{e: a.e, kg: a.kg, plan: planB, ref: a.e.attach(t, a.kg, planB)}
	}
	k := prkKG{a: a, b: b}
	prkServe(&k, t, planA, planB)
	return k
}

// prkServe gives the servers of the two sources the plans given (a nil plan is a source the definitions do not have).
func prkServe(k *prkKG, t *testing.T, planA, planB *ingest.Plan) {
	t.Helper()
	plans := map[int64]*ingest.Plan{}
	if planA != nil {
		plans[k.a.ref.SrcNo] = planA
	}
	if planB != nil {
		plans[k.b.ref.SrcNo] = planB
	}
	k.va, k.vb = flwServerOf(k.a, t, "server-a", plans), flwServerOf(k.b, t, "server-b", plans)
}

// The texts of the two sources: one server (sn7) both give, one (sn9) only the second gives, and the second one's record of sn7 changed later.
var (
	prkTextsA  = rclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK1,3,on"}, []string{"u1"})
	prkTextsB  = rclTextsB([]string{"RA,RK1"}, []string{"M7,Zorvane,sn7,RK1,5", "M9,Zorvane,sn9,RK1,6"})
	prkTextsB2 = rclTextsB([]string{"RA,RK1"}, []string{"M7,Zorvane,sn7,RK1,8", "M9,Zorvane,sn9,RK1,6"})
)

// prkGo runs the texts of a source by its server at the n-th time with the guard given (none when nil), and says how it ended.
func prkGo(v *flwServer, t *testing.T, texts pgiTexts, n int, guard ingest.Guard) (ingest.RunLease, ingest.FlowResult) {
	t.Helper()
	return grdGo(v, t, texts, grdAt(n), guard)
}

// prkServers is the names of the servers of the KG that are alive, sorted.
func prkServers(s *rdfSetup, t *testing.T) string {
	t.Helper()
	return s.e.text(t, fmt.Sprintf(`SELECT string_agg(name, ' ' ORDER BY name) FROM "s_%d".object WHERE retired_seq IS NULL AND (name LIKE 'SV%%' OR name LIKE 'M%%')`, s.ref.KGNo))
}

// prkObjects is the objects of the KG by their ids and numbers, with whether they are retired: what the order of the sources never changes.
func prkObjects(s *rdfSetup, t *testing.T) string {
	t.Helper()
	return s.e.text(t, fmt.Sprintf(`SELECT string_agg(obj_no || ' ' || ref || ' ' || (retired_seq IS NULL), E'\n' ORDER BY obj_no) FROM "s_%d".object`, s.ref.KGNo))
}

// prkOK fails the test when a run did not succeed.
func prkOK(t *testing.T, what string, res ingest.FlowResult) {
	t.Helper()
	if res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("%s came out as %+v", what, res.End)
	}
}

// [REQ-766] [REQ-767] [REQ-479]
func TestPrkTheSourceFirstInOrderWinsWhicheverSourceWasPutToTheKGOrReceivedFirstAndWhicheverRecordChangedLast(t *testing.T) {
	planA, planB := prkPlans(t, -1, -1) // one rank: src_rcl_a is before src_rcl_b by its id
	ab := prkNew(t, planA, planB, false)
	prkOK(t, "the first source", prkRun(t, ab.va, prkTextsA, 0))
	prkOK(t, "the second source", prkRun(t, ab.vb, prkTextsB, 1))
	// the second source's record of sn7 changes after the first source's: the later record, of the source that is second
	prkOK(t, "the second source again", prkRun(t, ab.vb, prkTextsB2, 2))
	ba := prkNew(t, planA, planB, true)
	prkOK(t, "the second source first", prkRun(t, ba.vb, prkTextsB2, 0))
	prkOK(t, "the first source after it", prkRun(t, ba.va, prkTextsA, 1))
	if got := prkServers(ab.a, t); got != "M9 SV7" {
		t.Errorf("the servers are %s: the first source's name of sn7 lost", got)
	}
	if a, b := grdContent(ab.a, t), grdContent(ba.a, t); a != b {
		t.Errorf("the order the sources were received in changes the KG:\n%s\n---\n%s", a, b)
	}
	// the second source put first in the order by its rank: its name wins, whoever was received first
	planA1, planB0 := prkPlans(t, 1, 0)
	first := prkNew(t, planA1, planB0, false)
	prkOK(t, "the first source", prkRun(t, first.va, prkTextsA, 0))
	prkOK(t, "the second source", prkRun(t, first.vb, prkTextsB, 1))
	if got := prkServers(first.a, t); got != "M7 M9" {
		t.Errorf("with the second source first the servers are %s", got)
	}
}

// prkRun runs the texts by the server with no guard.
func prkRun(t *testing.T, v *flwServer, texts pgiTexts, n int) ingest.FlowResult {
	t.Helper()
	_, res := prkGo(v, t, texts, n, nil)
	return res
}

// prkService is the safeguards of the service, accepting the reasons given.
func prkService(s *rdfSetup, t *testing.T, accept ...string) *ingest.Safeguard {
	t.Helper()
	return grdSafeguard(s, t, ingest.ServicePolicy, accept...)
}

// [REQ-772] [REQ-770]
func TestPrkARankThatChangesIsADefinitionsChangedRunThatComputesWhatAKGMadeWithTheNewRanksHasAndKeepsTheObjects(t *testing.T) {
	planA, planB := prkPlans(t, -1, -1)
	k := prkNew(t, planA, planB, false)
	prkOK(t, "the first source", prkRun(t, k.va, prkTextsA, 0))
	prkOK(t, "the second source", prkRun(t, k.vb, prkTextsB, 1))
	objects, before := prkObjects(k.a, t), grdContent(k.a, t)
	// the second source is put first: another definition set, which the service stops for as definitions_changed
	planA1, planB0 := prkPlans(t, 1, 0)
	prkServe(&k, t, planA1, planB0)
	l, res := prkGo(k.va, t, prkTextsA, 2, prkService(k.a, t))
	if res.End.Code != string(ingest.CodeGuardStop) || grdCounts(k.a, t, l.No, "guard") != `[{"code": "definitions_changed", "stop": true}]` {
		t.Fatalf("a run after the ranks changed came out as %+v: %s", res.End, grdCounts(k.a, t, l.No, "guard"))
	}
	l, res = prkGo(k.va, t, prkTextsA, 2, prkService(k.a, t, ingest.GuardDefinitionsChanged))
	prkOK(t, "the run accepted", res)
	if grdCounts(k.a, t, l.No, "identify,full") != "true" || prkServers(k.a, t) != "M7 M9" {
		t.Errorf("the run after the ranks changed computed everything %s and the servers are %s", grdCounts(k.a, t, l.No, "identify,full"), prkServers(k.a, t))
	}
	// the objects are the ones they were, and the KG is the one the new ranks make from the start
	if got := prkObjects(k.a, t); got != objects {
		t.Errorf("the ranks changed the objects:\n%s\n---\n%s", objects, got)
	}
	fresh := prkNew(t, planA1, planB0, false)
	prkOK(t, "the first source", prkRun(t, fresh.va, prkTextsA, 0))
	prkOK(t, "the second source", prkRun(t, fresh.vb, prkTextsB, 1))
	if a, b := grdContent(k.a, t), grdContent(fresh.a, t); a != b {
		t.Errorf("the KG after the ranks changed is not the one made with them:\n%s\n---\n%s", a, b)
	}
	// the other source's next run computes everything too, and finds nothing to change
	_, res = prkGo(k.vb, t, prkTextsB, 3, prkService(k.b, t, ingest.GuardDefinitionsChanged))
	if prkOK(t, "the other source", res); res.Report.Diff.Rows != 0 {
		t.Errorf("the other source's run after the ranks changed has %d rows of difference", res.Report.Diff.Rows)
	}
	// the ranks taken back: the values come back
	prkServe(&k, t, planA, planB)
	_, res = prkGo(k.va, t, prkTextsA, 4, prkService(k.a, t, ingest.GuardDefinitionsChanged))
	if prkOK(t, "the run with the ranks taken back", res); grdContent(k.a, t) != before || prkObjects(k.a, t) != objects {
		t.Errorf("the ranks taken back left the KG\n%s\nand not\n%s", grdContent(k.a, t), before)
	}
}

// [REQ-771] [REQ-114] [REQ-479]
func TestPrkTheValueOfASourceThatWasStoppedOrReadInPartOrIsDisabledStillWinsWhenAnotherSourceComputesEverything(t *testing.T) {
	planA, planB := prkPlans(t, -1, -1)
	k := prkNew(t, planA, planB, false)
	prkOK(t, "the first source", prkRun(t, k.va, prkTextsA, 0))
	prkOK(t, "the second source", prkRun(t, k.vb, prkTextsB, 1))
	part := pgiTexts{"ds_rk": prkTextsA["ds_rk"], "ds_vm": prkTextsA["ds_vm"]} // the servers are not given
	everything := func(n int, what string) {
		t.Helper()
		k.b.e.exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, k.b.ref.SrcNo)
		l, res := prkGo(k.vb, t, prkTextsB, n, nil)
		if prkOK(t, what, res); grdCounts(k.b, t, l.No, "identify,full") != "true" || prkServers(k.a, t) != "M9 SV7" {
			t.Errorf("%s: the other source computed everything %s and the servers are %s", what, grdCounts(k.b, t, l.No, "identify,full"), prkServers(k.a, t))
		}
	}
	// a run of the first source that the service stops (a dataset is not read whole)
	if _, res := prkGo(k.va, t, part, 2, prkService(k.a, t)); res.End.Code != string(ingest.CodeGuardStop) {
		t.Fatalf("the run that left the servers out came out as %+v", res.End)
	}
	everything(3, "after a stopped run")
	// a run of the first source that applies without its servers: they were not read, so their records stay open
	_, res := prkGo(k.va, t, part, 4, grdSafeguard(k.a, t, ingest.CommandLinePolicy))
	if prkOK(t, "the run that left the servers out", res); len(res.Report.Datasets) != 2 {
		t.Errorf("the servers were not left out: %+v", res.Report.Datasets)
	}
	everything(5, "after a run that read in part")
	// the first source stopped in the definitions: its open records keep their place
	disabled := pgiPlan(t, strings.Replace(rclSourceA, `"adapter":"file"`, `"disabled":true,"adapter":"file"`, 1), rclMappingA)
	prkServe(&k, t, disabled, planB)
	everything(6, "with the first source disabled")
}

// prkRules writes the number of the rules of the computation the source of the setup applied last by.
func prkRules(s *rdfSetup, t *testing.T, n int) {
	t.Helper()
	s.e.exec(t, `UPDATE source_state SET `+pgschema.ColAppliedRules+` = $2 WHERE src_no = $1`, s.ref.SrcNo, n)
}

// prkRulesOf is the number of the rules of the computation the source of the setup applied last by.
func prkRulesOf(s *rdfSetup, t *testing.T) int {
	t.Helper()
	return s.e.count(t, `SELECT `+pgschema.ColAppliedRules+` FROM source_state WHERE src_no = $1`, s.ref.SrcNo)
}

// prkProblems is a digest of the problems of the records of the KG.
func prkProblems(s *rdfSetup, t *testing.T) string {
	t.Helper()
	return s.e.text(t, fmt.Sprintf(`SELECT count(*) || ':' || md5(coalesce(string_agg(x::text, '|' ORDER BY x::text), '')) FROM "s_%d".%s x`, s.ref.KGNo, pgschema.TableRecordProblem))
}

// [REQ-773]
func TestPrkOtherRulesOfTheComputationStopTheServiceForAReasonOfTheirOwnAndTheRunAcceptedComputesEverythingAndChangesNothing(t *testing.T) {
	steps := dfiParitySteps()
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	if prkRulesOf(s, t) != 0 {
		t.Fatalf("a source that never applied applied by the rules %d", prkRulesOf(s, t))
	}
	v := flwServerOf(s, t, "server-a", nil)
	grdGo(v, t, steps[0], grdAt(0), nil)
	_, res := grdGo(v, t, steps[1], grdAt(1), nil)
	if prkOK(t, "the second run", res); prkRulesOf(s, t) != ingest.ComputationRules {
		t.Fatalf("the source applied by the rules %d", prkRulesOf(s, t))
	}
	// an older program applied last: the definitions are the same, the rules are not
	prkRules(s, t, 1)
	problems, kept := prkProblems(s, t), grdPermanent(s, t)
	l, res := grdGo(v, t, steps[1], grdAt(2), prkService(s, t))
	if res.End.Code != string(ingest.CodeGuardStop) || grdCounts(s, t, l.No, "guard") != `[{"code": "computation_rules_changed", "stop": true}]` {
		t.Fatalf("a run of other rules came out as %+v: %s", res.End, grdCounts(s, t, l.No, "guard"))
	}
	if after := grdPermanent(s, t); after != kept {
		t.Errorf("the stopped run changed what is kept:\n%s\n%s", kept, after)
	}
	l, res = grdGo(v, t, steps[1], grdAt(2), prkService(s, t, ingest.GuardRulesChanged))
	prkOK(t, "the run accepted", res)
	if grdCounts(s, t, l.No, "marks,rules_changed") != "true" || grdCounts(s, t, l.No, "marks,set_changed") != "false" || grdCounts(s, t, l.No, "identify,full") != "true" ||
		grdCounts(s, t, l.No, "identify,recheck") != "" {
		t.Errorf("the run of other rules read the marks %s, computed everything %s and made the problems again %q", grdCounts(s, t, l.No, "marks"),
			grdCounts(s, t, l.No, "identify,full"), grdCounts(s, t, l.No, "identify,recheck"))
	}
	// a KG of one source computed by the new rules is what it was: no row of difference, the same problems, and the rules are the program's
	if res.Report.Diff.Rows != 0 || prkProblems(s, t) != problems || prkRulesOf(s, t) != ingest.ComputationRules {
		t.Errorf("the run of other rules has %d rows, the problems %s (were %s), the rules %d", res.Report.Diff.Rows, prkProblems(s, t), problems, prkRulesOf(s, t))
	}
	// and the next run is an ordinary one
	l, res = grdGo(v, t, steps[1], grdAt(3), prkService(s, t))
	if prkOK(t, "the next run", res); grdCounts(s, t, l.No, "identify,full") != "" {
		t.Errorf("the run after the rules were applied computed everything again")
	}
}

// [REQ-773]
func TestPrkOtherRulesAndOtherDefinitionsGiveBothReasonsAndTheCommandLineLetsOtherRulesGo(t *testing.T) {
	steps := dfiParitySteps()
	s := rdfNew(t, pgiPlan(t, rclSourceA, rclMappingA))
	v := flwServerOf(s, t, "server-a", nil)
	grdGo(v, t, steps[0], grdAt(0), nil)
	prkRules(s, t, 1)
	w := flwServerOf(s, t, "server-a", map[int64]*ingest.Plan{s.ref.SrcNo: pgiPlan(t, rclSourceA, dfiMappingRetire)})
	for _, c := range []struct {
		accept      []string
		rules, defs bool
	}{{nil, true, true}, {[]string{ingest.GuardRulesChanged}, false, true}, {[]string{ingest.GuardDefinitionsChanged}, true, false}} {
		want := fmt.Sprintf(`[{"code": "computation_rules_changed", "stop": %t}, {"code": "definitions_changed", "stop": %t}]`, c.rules, c.defs)
		l, res := grdGo(w, t, steps[1], grdAt(1), prkService(s, t, c.accept...))
		if res.End.Code != string(ingest.CodeGuardStop) || grdCounts(s, t, l.No, "guard") != want {
			t.Errorf("accepting %v: the run came out as %+v: %s", c.accept, res.End, grdCounts(s, t, l.No, "guard"))
		}
	}
	_, res := grdGo(w, t, steps[1], grdAt(1), prkService(s, t, ingest.GuardRulesChanged, ingest.GuardDefinitionsChanged))
	prkOK(t, "the run that accepts both", res)
	// the command line does not stop for other rules, and computes everything
	prkRules(s, t, 1)
	l, res := grdGo(w, t, steps[2], grdAt(2), grdSafeguard(s, t, ingest.CommandLinePolicy))
	if prkOK(t, "the command line", res); grdCounts(s, t, l.No, "identify,full") != "true" || prkRulesOf(s, t) != ingest.ComputationRules {
		t.Errorf("the command line computed everything %s and applied by the rules %d", grdCounts(s, t, l.No, "identify,full"), prkRulesOf(s, t))
	}
}

// [REQ-770] [REQ-2074]
func TestPrkARecordOfASourceTheDefinitionsNoLongerHaveLeavesTheObjectsItStandsUnderAsTheyAre(t *testing.T) {
	planA, planB := prkPlans(t, -1, -1)
	k := prkNew(t, planA, planB, false)
	prkOK(t, "the first source", prkRun(t, k.va, prkTextsA, 0))
	prkOK(t, "the second source", prkRun(t, k.vb, prkTextsB, 1))
	objects, before := prkObjects(k.a, t), grdContent(k.a, t)
	// the second source is taken out of the definitions (its records are still in the KG): the first source's next run computes everything
	prkServe(&k, t, planA, nil)
	l, res := prkGo(k.va, t, prkTextsA, 2, nil)
	prkOK(t, "the run without the second source", res)
	if grdCounts(k.a, t, l.No, "identify,full") != "true" {
		t.Errorf("the run without the second source did not compute everything")
	}
	// what the run makes of what the second source's records stand under is written down here as it is now (ADR-0148, the known limit, which
	// taking a source off decides): a record of a source that has no plan cannot be read, so the objects it stands under (the server both
	// sources give and the one only the second gives) are left as they are and counted as unreadable, and the link only the second source's
	// record made (M9 in the rack) is not made again and is closed
	if got := grdCounts(k.a, t, l.No, "recompute,counts,unreadable"); got != "2" || grdCounts(k.a, t, l.No, "recompute,counts,left") != "2" {
		t.Errorf("the objects of the second source's records were counted as %s", grdCounts(k.a, t, l.No, "recompute,counts"))
	}
	var kept []string
	for _, line := range strings.Split(before, "\n") {
		if !strings.HasPrefix(line, "l ") || strings.Contains(line, prkRef(k.a, t, "SV7")) {
			kept = append(kept, line)
		}
	}
	if got := prkObjects(k.a, t); got != objects || grdContent(k.a, t) != strings.Join(kept, "\n") || prkServers(k.a, t) != "M9 SV7" {
		t.Errorf("the run without the second source left\n%s\nof\n%s", grdContent(k.a, t), before)
	}
	// what the second source last gave still identifies (ADR-0266 decision 1): a record of the first source with the serial that only the second
	// one gave stands on that object and no other object is made
	only := prkRef(k.a, t, "M9")
	prkOK(t, "a record with the serial of the second source's server",
		prkRun(t, k.va, rclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK1,3,on", "SV9,Zorvane,sn9,RK1,6,on"}, []string{"u1"}), 3))
	stands := k.a.e.text(t, fmt.Sprintf(`SELECT string_agg(DISTINCT o.ref, ' ') FROM "s_%[1]d".record_ref f JOIN "s_%[1]d".object o ON o.obj_no = f.target_no
		WHERE f.src_no = $1 AND f.role = %[2]d AND f.key LIKE '%%SV9%%'`, k.a.ref.KGNo, pgschema.RefRoleIdentity), k.a.ref.SrcNo)
	if stands != only || prkObjects(k.a, t) != objects {
		t.Errorf("the record of the first source stands on %q, not on %q, and the objects are\n%s\nof\n%s", stands, only, prkObjects(k.a, t), objects)
	}
}

// prkRef is the id of the object of the name.
func prkRef(s *rdfSetup, t *testing.T, name string) string {
	t.Helper()
	return s.e.text(t, fmt.Sprintf(`SELECT ref FROM "s_%d".object WHERE name = $1`, s.ref.KGNo), name)
}
