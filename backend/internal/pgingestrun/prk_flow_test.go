package pgingestrun

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"strings"
	"testing"
)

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
	return pgingestrig.PgiPlan(t, ranked(pgingestrig.RclSourceA, rankA), pgingestrig.RclMappingA), pgingestrig.PgiPlan(t, ranked(pgingestrig.RclSourceB, rankB), pgingestrig.RclMappingBOwn)
}

var prkTextsA = pgingestrig.RclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK1,3,on"}, []string{"u1"})

var prkTextsB = pgingestrig.RclTextsB([]string{"RA,RK1"}, []string{"M7,Zorvane,sn7,RK1,5", "M9,Zorvane,sn9,RK1,6"})

var prkTextsB2 = pgingestrig.RclTextsB([]string{"RA,RK1"}, []string{"M7,Zorvane,sn7,RK1,8", "M9,Zorvane,sn9,RK1,6"})

// prkServers is the names of the servers of the KG that are alive, sorted.
func prkServers(s *pgingestrig.RdfSetup, t *testing.T) string {
	t.Helper()
	return s.E.Text(t, fmt.Sprintf(`SELECT string_agg(name, ' ' ORDER BY name) FROM "s_%d".object WHERE retired_seq IS NULL AND (name LIKE 'SV%%' OR name LIKE 'M%%')`, s.Ref.KGNo))
}

// prkObjects is the objects of the KG by their ids and numbers, with whether they are retired: what the order of the sources never changes.
func prkObjects(s *pgingestrig.RdfSetup, t *testing.T) string {
	t.Helper()
	return s.E.Text(t, fmt.Sprintf(`SELECT string_agg(obj_no || ' ' || ref || ' ' || (retired_seq IS NULL), E'\n' ORDER BY obj_no) FROM "s_%d".object`, s.Ref.KGNo))
}

// [REQ-766] [REQ-767] [REQ-479]
func TestPrkTheSourceFirstInOrderWinsWhicheverSourceWasPutToTheKGOrReceivedFirstAndWhicheverRecordChangedLast(t *testing.T) {
	planA, planB := prkPlans(t, -1, -1) // one rank: src_rcl_a is before src_rcl_b by its id
	ab := pgingestrig.PrkNew(t, planA, planB, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, ab.Va, prkTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, ab.Vb, prkTextsB, 1))
	// the second source's record of sn7 changes after the first source's: the later record, of the source that is second
	pgingestrig.PrkOK(t, "the second source again", pgingestrig.PrkRun(t, ab.Vb, prkTextsB2, 2))
	ba := pgingestrig.PrkNew(t, planA, planB, true)
	pgingestrig.PrkOK(t, "the second source first", pgingestrig.PrkRun(t, ba.Vb, prkTextsB2, 0))
	pgingestrig.PrkOK(t, "the first source after it", pgingestrig.PrkRun(t, ba.Va, prkTextsA, 1))
	if got := prkServers(ab.A, t); got != "M9 SV7" {
		t.Errorf("the servers are %s: the first source's name of sn7 lost", got)
	}
	if a, b := pgingestrig.GrdContent(ab.A, t), pgingestrig.GrdContent(ba.A, t); a != b {
		t.Errorf("the order the sources were received in changes the KG:\n%s\n---\n%s", a, b)
	}
	// the second source put first in the order by its rank: its name wins, whoever was received first
	planA1, planB0 := prkPlans(t, 1, 0)
	first := pgingestrig.PrkNew(t, planA1, planB0, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, first.Va, prkTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, first.Vb, prkTextsB, 1))
	if got := prkServers(first.A, t); got != "M7 M9" {
		t.Errorf("with the second source first the servers are %s", got)
	}
}

// [REQ-772] [REQ-770]
func TestPrkARankThatChangesIsADefinitionsChangedRunThatComputesWhatAKGMadeWithTheNewRanksHasAndKeepsTheObjects(t *testing.T) {
	planA, planB := prkPlans(t, -1, -1)
	k := pgingestrig.PrkNew(t, planA, planB, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, k.Va, prkTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, k.Vb, prkTextsB, 1))
	objects, before := prkObjects(k.A, t), pgingestrig.GrdContent(k.A, t)
	// the second source is put first: another definition set, which the service stops for as definitions_changed
	planA1, planB0 := prkPlans(t, 1, 0)
	pgingestrig.PrkServe(&k, t, planA1, planB0)
	l, res := pgingestrig.PrkGo(k.Va, t, prkTextsA, 2, pgingestrig.PrkService(k.A, t))
	if res.End.Code != string(ingest.CodeGuardStop) || pgingestrig.GrdCounts(k.A, t, l.No, "guard") != `[{"code": "definitions_changed", "stop": true}]` {
		t.Fatalf("a run after the ranks changed came out as %+v: %s", res.End, pgingestrig.GrdCounts(k.A, t, l.No, "guard"))
	}
	l, res = pgingestrig.PrkGo(k.Va, t, prkTextsA, 2, pgingestrig.PrkService(k.A, t, ingest.GuardDefinitionsChanged))
	pgingestrig.PrkOK(t, "the run accepted", res)
	if pgingestrig.GrdCounts(k.A, t, l.No, "identify,full") != "true" || prkServers(k.A, t) != "M7 M9" {
		t.Errorf("the run after the ranks changed computed everything %s and the servers are %s", pgingestrig.GrdCounts(k.A, t, l.No, "identify,full"), prkServers(k.A, t))
	}
	// the objects are the ones they were, and the KG is the one the new ranks make from the start
	if got := prkObjects(k.A, t); got != objects {
		t.Errorf("the ranks changed the objects:\n%s\n---\n%s", objects, got)
	}
	fresh := pgingestrig.PrkNew(t, planA1, planB0, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, fresh.Va, prkTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, fresh.Vb, prkTextsB, 1))
	if a, b := pgingestrig.GrdContent(k.A, t), pgingestrig.GrdContent(fresh.A, t); a != b {
		t.Errorf("the KG after the ranks changed is not the one made with them:\n%s\n---\n%s", a, b)
	}
	// the other source's next run computes everything too, and finds nothing to change
	_, res = pgingestrig.PrkGo(k.Vb, t, prkTextsB, 3, pgingestrig.PrkService(k.B, t, ingest.GuardDefinitionsChanged))
	if pgingestrig.PrkOK(t, "the other source", res); res.Report.Diff.Rows != 0 {
		t.Errorf("the other source's run after the ranks changed has %d rows of difference", res.Report.Diff.Rows)
	}
	// the ranks taken back: the values come back
	pgingestrig.PrkServe(&k, t, planA, planB)
	_, res = pgingestrig.PrkGo(k.Va, t, prkTextsA, 4, pgingestrig.PrkService(k.A, t, ingest.GuardDefinitionsChanged))
	if pgingestrig.PrkOK(t, "the run with the ranks taken back", res); pgingestrig.GrdContent(k.A, t) != before || prkObjects(k.A, t) != objects {
		t.Errorf("the ranks taken back left the KG\n%s\nand not\n%s", pgingestrig.GrdContent(k.A, t), before)
	}
}

// [REQ-771] [REQ-114] [REQ-479]
func TestPrkTheValueOfASourceThatWasStoppedOrReadInPartOrIsDisabledStillWinsWhenAnotherSourceComputesEverything(t *testing.T) {
	planA, planB := prkPlans(t, -1, -1)
	k := pgingestrig.PrkNew(t, planA, planB, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, k.Va, prkTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, k.Vb, prkTextsB, 1))
	part := pgingestrig.PgiTexts{"ds_rk": prkTextsA["ds_rk"], "ds_vm": prkTextsA["ds_vm"]} // the servers are not given
	everything := func(n int, what string) {
		t.Helper()
		k.B.E.Exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, k.B.Ref.SrcNo)
		l, res := pgingestrig.PrkGo(k.Vb, t, prkTextsB, n, nil)
		if pgingestrig.PrkOK(t, what, res); pgingestrig.GrdCounts(k.B, t, l.No, "identify,full") != "true" || prkServers(k.A, t) != "M9 SV7" {
			t.Errorf("%s: the other source computed everything %s and the servers are %s", what, pgingestrig.GrdCounts(k.B, t, l.No, "identify,full"), prkServers(k.A, t))
		}
	}
	// a run of the first source that the service stops (a dataset is not read whole)
	if _, res := pgingestrig.PrkGo(k.Va, t, part, 2, pgingestrig.PrkService(k.A, t)); res.End.Code != string(ingest.CodeGuardStop) {
		t.Fatalf("the run that left the servers out came out as %+v", res.End)
	}
	everything(3, "after a stopped run")
	// a run of the first source that applies without its servers: they were not read, so their records stay open
	_, res := pgingestrig.PrkGo(k.Va, t, part, 4, pgingestrig.GrdSafeguard(k.A, t, ingest.CommandLinePolicy))
	if pgingestrig.PrkOK(t, "the run that left the servers out", res); len(res.Report.Datasets) != 2 {
		t.Errorf("the servers were not left out: %+v", res.Report.Datasets)
	}
	everything(5, "after a run that read in part")
	// the first source stopped in the definitions: its open records keep their place
	disabled := pgingestrig.PgiPlan(t, strings.Replace(pgingestrig.RclSourceA, `"adapter":"file"`, `"disabled":true,"adapter":"file"`, 1), pgingestrig.RclMappingA)
	pgingestrig.PrkServe(&k, t, disabled, planB)
	everything(6, "with the first source disabled")
}

// prkRules writes the number of the rules of the computation the source of the setup applied last by.
func prkRules(s *pgingestrig.RdfSetup, t *testing.T, n int) {
	t.Helper()
	s.E.Exec(t, `UPDATE source_state SET `+pgschema.ColAppliedRules+` = $2 WHERE src_no = $1`, s.Ref.SrcNo, n)
}

// prkRulesOf is the number of the rules of the computation the source of the setup applied last by.
func prkRulesOf(s *pgingestrig.RdfSetup, t *testing.T) int {
	t.Helper()
	return s.E.Count(t, `SELECT `+pgschema.ColAppliedRules+` FROM source_state WHERE src_no = $1`, s.Ref.SrcNo)
}

// prkProblems is a digest of the problems of the records of the KG.
func prkProblems(s *pgingestrig.RdfSetup, t *testing.T) string {
	t.Helper()
	return s.E.Text(t, fmt.Sprintf(`SELECT count(*) || ':' || md5(coalesce(string_agg(x::text, '|' ORDER BY x::text), '')) FROM "s_%d".%s x`, s.Ref.KGNo, pgschema.TableRecordProblem))
}

// [REQ-773]
func TestPrkOtherRulesOfTheComputationStopTheServiceForAReasonOfTheirOwnAndTheRunAcceptedComputesEverythingAndChangesNothing(t *testing.T) {
	steps := dfiParitySteps()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	if prkRulesOf(s, t) != 0 {
		t.Fatalf("a source that never applied applied by the rules %d", prkRulesOf(s, t))
	}
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	pgingestrig.GrdGo(v, t, steps[0], pgingestrig.GrdAt(0), nil)
	_, res := pgingestrig.GrdGo(v, t, steps[1], pgingestrig.GrdAt(1), nil)
	if pgingestrig.PrkOK(t, "the second run", res); prkRulesOf(s, t) != ingest.ComputationRules {
		t.Fatalf("the source applied by the rules %d", prkRulesOf(s, t))
	}
	// an older program applied last: the definitions are the same, the rules are not
	prkRules(s, t, 1)
	problems, kept := prkProblems(s, t), grdPermanent(s, t)
	l, res := pgingestrig.GrdGo(v, t, steps[1], pgingestrig.GrdAt(2), pgingestrig.PrkService(s, t))
	if res.End.Code != string(ingest.CodeGuardStop) || pgingestrig.GrdCounts(s, t, l.No, "guard") != `[{"code": "computation_rules_changed", "stop": true}]` {
		t.Fatalf("a run of other rules came out as %+v: %s", res.End, pgingestrig.GrdCounts(s, t, l.No, "guard"))
	}
	if after := grdPermanent(s, t); after != kept {
		t.Errorf("the stopped run changed what is kept:\n%s\n%s", kept, after)
	}
	l, res = pgingestrig.GrdGo(v, t, steps[1], pgingestrig.GrdAt(2), pgingestrig.PrkService(s, t, ingest.GuardRulesChanged))
	pgingestrig.PrkOK(t, "the run accepted", res)
	if pgingestrig.GrdCounts(s, t, l.No, "marks,rules_changed") != "true" || pgingestrig.GrdCounts(s, t, l.No, "marks,set_changed") != "false" || pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "true" ||
		pgingestrig.GrdCounts(s, t, l.No, "identify,recheck") != "" {
		t.Errorf("the run of other rules read the marks %s, computed everything %s and made the problems again %q", pgingestrig.GrdCounts(s, t, l.No, "marks"),
			pgingestrig.GrdCounts(s, t, l.No, "identify,full"), pgingestrig.GrdCounts(s, t, l.No, "identify,recheck"))
	}
	// a KG of one source computed by the new rules is what it was: no row of difference, the same problems, and the rules are the program's
	if res.Report.Diff.Rows != 0 || prkProblems(s, t) != problems || prkRulesOf(s, t) != ingest.ComputationRules {
		t.Errorf("the run of other rules has %d rows, the problems %s (were %s), the rules %d", res.Report.Diff.Rows, prkProblems(s, t), problems, prkRulesOf(s, t))
	}
	// and the next run is an ordinary one
	l, res = pgingestrig.GrdGo(v, t, steps[1], pgingestrig.GrdAt(3), pgingestrig.PrkService(s, t))
	if pgingestrig.PrkOK(t, "the next run", res); pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "" {
		t.Errorf("the run after the rules were applied computed everything again")
	}
}

// [REQ-773]
func TestPrkOtherRulesAndOtherDefinitionsGiveBothReasonsAndTheCommandLineLetsOtherRulesGo(t *testing.T) {
	steps := dfiParitySteps()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, pgingestrig.RclMappingA))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	pgingestrig.GrdGo(v, t, steps[0], pgingestrig.GrdAt(0), nil)
	prkRules(s, t, 1)
	w := pgingestrig.FlwServerOf(s, t, "server-a", map[int64]*ingest.Plan{s.Ref.SrcNo: pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire)})
	for _, c := range []struct {
		accept      []string
		rules, defs bool
	}{{nil, true, true}, {[]string{ingest.GuardRulesChanged}, false, true}, {[]string{ingest.GuardDefinitionsChanged}, true, false}} {
		want := fmt.Sprintf(`[{"code": "computation_rules_changed", "stop": %t}, {"code": "definitions_changed", "stop": %t}]`, c.rules, c.defs)
		l, res := pgingestrig.GrdGo(w, t, steps[1], pgingestrig.GrdAt(1), pgingestrig.PrkService(s, t, c.accept...))
		if res.End.Code != string(ingest.CodeGuardStop) || pgingestrig.GrdCounts(s, t, l.No, "guard") != want {
			t.Errorf("accepting %v: the run came out as %+v: %s", c.accept, res.End, pgingestrig.GrdCounts(s, t, l.No, "guard"))
		}
	}
	_, res := pgingestrig.GrdGo(w, t, steps[1], pgingestrig.GrdAt(1), pgingestrig.PrkService(s, t, ingest.GuardRulesChanged, ingest.GuardDefinitionsChanged))
	pgingestrig.PrkOK(t, "the run that accepts both", res)
	// the command line does not stop for other rules, and computes everything
	prkRules(s, t, 1)
	l, res := pgingestrig.GrdGo(w, t, steps[2], pgingestrig.GrdAt(2), pgingestrig.GrdSafeguard(s, t, ingest.CommandLinePolicy))
	if pgingestrig.PrkOK(t, "the command line", res); pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "true" || prkRulesOf(s, t) != ingest.ComputationRules {
		t.Errorf("the command line computed everything %s and applied by the rules %d", pgingestrig.GrdCounts(s, t, l.No, "identify,full"), prkRulesOf(s, t))
	}
}

// [REQ-770]
func TestPrkARecordOfASourceTheDefinitionsNoLongerHaveLeavesTheObjectsItStandsUnderAsTheyAre(t *testing.T) {
	planA, planB := prkPlans(t, -1, -1)
	k := pgingestrig.PrkNew(t, planA, planB, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, k.Va, prkTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, k.Vb, prkTextsB, 1))
	objects, before := prkObjects(k.A, t), pgingestrig.GrdContent(k.A, t)
	// the second source is taken out of the definitions (its records are still in the KG): the first source's next run computes everything
	pgingestrig.PrkServe(&k, t, planA, nil)
	l, res := pgingestrig.PrkGo(k.Va, t, prkTextsA, 2, nil)
	pgingestrig.PrkOK(t, "the run without the second source", res)
	if pgingestrig.GrdCounts(k.A, t, l.No, "identify,full") != "true" {
		t.Errorf("the run without the second source did not compute everything")
	}
	// what the run makes of what the second source's records stand under is written down here as it is now (ADR-0148, the known limit, which
	// taking a source off decides): a record of a source that has no plan cannot be read, so the objects it stands under (the server both
	// sources give and the one only the second gives) are left as they are and counted as unreadable, and the link only the second source's
	// record made (M9 in the rack) is not made again and is closed
	if got := pgingestrig.GrdCounts(k.A, t, l.No, "recompute,counts,unreadable"); got != "2" || pgingestrig.GrdCounts(k.A, t, l.No, "recompute,counts,left") != "2" {
		t.Errorf("the objects of the second source's records were counted as %s", pgingestrig.GrdCounts(k.A, t, l.No, "recompute,counts"))
	}
	var kept []string
	for _, line := range strings.Split(before, "\n") {
		if !strings.HasPrefix(line, "l ") || strings.Contains(line, prkRef(k.A, t, "SV7")) {
			kept = append(kept, line)
		}
	}
	if got := prkObjects(k.A, t); got != objects || pgingestrig.GrdContent(k.A, t) != strings.Join(kept, "\n") || prkServers(k.A, t) != "M9 SV7" {
		t.Errorf("the run without the second source left\n%s\nof\n%s", pgingestrig.GrdContent(k.A, t), before)
	}
}

// prkRef is the id of the object of the name.
func prkRef(s *pgingestrig.RdfSetup, t *testing.T, name string) string {
	t.Helper()
	return s.E.Text(t, fmt.Sprintf(`SELECT ref FROM "s_%d".object WHERE name = $1`, s.Ref.KGNo), name)
}
