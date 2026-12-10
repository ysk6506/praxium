package pgingestrun

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"sort"
	"strings"
	"testing"
)

var sloTextsA = pgingestrig.RclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK1,3,on"}, []string{"u1"})

var sloTextsB = pgingestrig.RclTextsB([]string{"RB,RK2"}, []string{"M7,Zorvane,sn7,RK2,5"})

// the second source without the mount of sn7, so that its record closes
var sloTextsBGone = pgingestrig.RclTextsB([]string{"RB,RK2"}, nil)

// sloRacks is the racks the servers of the KG are mounted in, with the references of the sources of each link, a line each.
func sloRacks(s *pgingestrig.RdfSetup, t *testing.T) string {
	t.Helper()
	return s.E.Text(t, fmt.Sprintf(`SELECT COALESCE(string_agg(b.name || ' ' || l.source_refs::text, E'\n' ORDER BY b.name), '') FROM "s_%[1]d".link l
		JOIN "s_%[1]d".object b ON b.obj_no = l.dst WHERE b.name LIKE 'R%%'`, s.Ref.KGNo))
}

// sloProblems is the cardinality problems of the records of the KG, as dataset/key: what decided (the words after the reason of the old flow).
func sloProblems(s *pgingestrig.RdfSetup, t *testing.T) string {
	t.Helper()
	return s.E.Text(t, fmt.Sprintf(`SELECT COALESCE(string_agg(d.dataset_id || '/' || p.key || ': ' || p.reason, E'\n' ORDER BY d.dataset_id, p.key), '')
		FROM "s_%[1]d".%[2]s p JOIN source_dataset d ON d.dataset_no = p.dataset_no WHERE p.kind = '%[3]s'`, s.Ref.KGNo, pgschema.TableRecordProblem, pgschema.ProblemCardinality))
}

// sloDecided is the reason of the cardinality of the mount M7 or the server SV7 when the other source's rack keeps the place.
func sloDecided(server, lost, kept, why string) string {
	return "the link MOUNTED_IN from " + server + " to " + lost + " would break the cardinality N:1, so it was not made (the object already has such a link from another row); " +
		"the link from " + server + " to " + kept + " keeps the place, as " + why
}

// [REQ-778] [REQ-001] [REQ-479]
func TestSloTheRackTwoSourcesSayIsTheOneOfTheSourceFirstInTheOrderWhicheverWasReceivedFirstAndTheOtherRecordIsToldWhy(t *testing.T) {
	rankFirst := "its source src_rcl_a comes first in the order of the sources (its rank 0 is before the rank 1 of src_rcl_b)"
	for _, c := range []struct {
		name         string
		rankA, rankB int
		orders       []bool // the second source received first
		racks        string
		problem      string
	}{
		{"the first source by its rank", 0, 1, []bool{false, true}, `RA ["src_rcl_a/ds_sv/SV7"]`, "ds_mt/M7: " + sloDecided("SV7", "RB", "RA", rankFirst)},
		// the second source received first: its link the KG had goes for the first source's, the source of one rank first by its id
		{"one rank: the first source by its id", -1, -1, []bool{true}, `RA ["src_rcl_a/ds_sv/SV7"]`,
			"ds_mt/M7: " + sloDecided("SV7", "RB", "RA", "its source src_rcl_a comes first in the order of the sources (both have the rank 0 and src_rcl_a is before src_rcl_b by its id)")},
		// the first source received first: its link the KG had goes for the second source's
		{"the second source by its rank", 1, 0, []bool{false}, `RB ["src_rcl_b/ds_mt/M7"]`,
			"ds_sv/SV7: " + sloDecided("M7", "RA", "RB", "its source src_rcl_b comes first in the order of the sources (its rank 0 is before the rank 1 of src_rcl_a)")},
	} {
		planA, planB := pgingestrig.PrkPlans(t, c.rankA, c.rankB)
		for _, bFirst := range c.orders {
			k := pgingestrig.PrkNew(t, planA, planB, bFirst)
			first, second, textsFirst, textsSecond := k.Va, k.Vb, sloTextsA, sloTextsB
			if bFirst {
				first, second, textsFirst, textsSecond = k.Vb, k.Va, sloTextsB, sloTextsA
			}
			pgingestrig.PrkOK(t, c.name+": the source received first", pgingestrig.PrkRun(t, first, textsFirst, 0))
			if racks := sloRacks(k.A, t); strings.Count(racks, "\n") != 0 || racks == "" {
				t.Fatalf("%s: after the first run the racks are %q", c.name, racks)
			}
			res := pgingestrig.PrkRun(t, second, textsSecond, 1)
			pgingestrig.PrkOK(t, c.name+": the source received second", res)
			if got := sloRacks(k.A, t); got != c.racks {
				t.Errorf("%s (the second source first %v): the racks are\n%s\nwant %s", c.name, bFirst, got, c.racks)
			}
			if got := sloProblems(k.A, t); got != c.problem {
				t.Errorf("%s (the second source first %v): the problems are\n%s\nwant\n%s", c.name, bFirst, got, c.problem)
			}
			// where the link the KG had loses, the run closes it and its record is the one told
			if res.Report.Isolate.Cardinality != 1 {
				t.Errorf("%s (the second source first %v): %d links lost a place", c.name, bFirst, res.Report.Isolate.Cardinality)
			}
		}
	}
}

// [REQ-778] [REQ-772]
func TestSloRanksTurnedRoundGiveTheOtherRackAtTheNextRunAndOnceTheWinnersRecordClosesTheOtherRecordIsReadAgainAndItsRackComesIn(t *testing.T) {
	planA, planB := pgingestrig.PrkPlans(t, 0, 1)
	k := pgingestrig.PrkNew(t, planA, planB, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, k.Va, sloTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, k.Vb, sloTextsB, 1))
	objects := prkObjects(k.A, t)
	// the second source put first by its rank: the run accepted computes everything and the rack is the second source's
	planA1, planB0 := pgingestrig.PrkPlans(t, 1, 0)
	pgingestrig.PrkServe(&k, t, planA1, planB0)
	_, res := pgingestrig.PrkGo(k.Va, t, sloTextsA, 2, pgingestrig.PrkService(k.A, t, ingest.GuardDefinitionsChanged))
	pgingestrig.PrkOK(t, "the run after the ranks changed", res)
	if got := sloRacks(k.A, t); got != `RB ["src_rcl_b/ds_mt/M7"]` || prkObjects(k.A, t) != objects {
		t.Errorf("after the ranks changed the racks are %s, and the objects changed %v", got, prkObjects(k.A, t) != objects)
	}
	fresh := pgingestrig.PrkNew(t, planA1, planB0, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, fresh.Va, sloTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, fresh.Vb, sloTextsB, 1))
	if a, b := pgingestrig.GrdContent(k.A, t), pgingestrig.GrdContent(fresh.A, t); a != b {
		t.Errorf("the KG after the ranks changed is not the one made with them:\n%s\n---\n%s", a, b)
	}
	_, res = pgingestrig.PrkGo(k.Vb, t, sloTextsB, 3, pgingestrig.PrkService(k.B, t, ingest.GuardDefinitionsChanged))
	if pgingestrig.PrkOK(t, "the other source", res); res.Report.Diff.Rows != 0 {
		t.Errorf("the other source's run after the ranks changed has %d rows of difference", res.Report.Diff.Rows)
	}
	// the second source does not show the mount any more: its link stays while its record waits, and the first source's record, which lost
	// the place, is read again by every run (its reference is not solved) and loses again; the run that closes the second source's record
	// reads it again too, and its rack comes in
	n, runs := 4, 0
	for ; n < 10 && strings.Contains(sloRacks(k.A, t), "src_rcl_b"); n, runs = n+1, runs+1 {
		pgingestrig.PrkOK(t, "the second source without the mount", pgingestrig.PrkRun(t, k.Vb, sloTextsBGone, n))
		if got := sloRacks(k.A, t); got != `RB ["src_rcl_b/ds_mt/M7"]` && got != `RA ["src_rcl_a/ds_sv/SV7"]` {
			t.Fatalf("run %d of the second source without the mount: the racks are %q", n, got)
		}
	}
	if got := sloRacks(k.A, t); got != `RA ["src_rcl_a/ds_sv/SV7"]` || sloProblems(k.A, t) != "" || runs < 2 {
		t.Errorf("after %d runs that closed the second source's record the racks are %s and the problems\n%s", runs, got, sloProblems(k.A, t))
	}
}

// [REQ-778] [REQ-773]
func TestSloAKGWhereTheLinkTheKGHadKeptTheEndIsStoppedForTheRules3AndTheRunAcceptedTakesTheRackOfTheSourceFirstInTheOrder(t *testing.T) {
	// the KG the rules 3 made of the second source received first: its link kept the end whatever the order of the sources. It is made
	// here with the second source first in the order, which gives the same KG.
	planA1, planB0 := pgingestrig.PrkPlans(t, 1, 0)
	k := pgingestrig.PrkNew(t, planA1, planB0, true)
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, k.Vb, sloTextsB, 0))
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, k.Va, sloTextsA, 1))
	if got := sloRacks(k.A, t); got != `RB ["src_rcl_b/ds_mt/M7"]` {
		t.Fatalf("the KG of the rules before: %s", got)
	}
	// the definitions put the first source first, and the first source is written down as having applied them by the rules 3
	planA, planB := pgingestrig.PrkPlans(t, 0, 1)
	pgingestrig.PrkServe(&k, t, planA, planB)
	set := k.Va.Plans.DefinitionSet()
	k.A.E.Exec(t, `UPDATE source_state SET applied_definition_set = $2, `+pgschema.ColAppliedRules+` = 3 WHERE src_no = $1`, k.A.Ref.SrcNo, set[:])
	l, res := pgingestrig.PrkGo(k.Va, t, sloTextsA, 2, pgingestrig.PrkService(k.A, t))
	if res.End.Code != string(ingest.CodeGuardStop) || pgingestrig.GrdCounts(k.A, t, l.No, "guard") != `[{"code": "computation_rules_changed", "stop": true}]` {
		t.Fatalf("the run of the rules 3 came out as %+v: %s", res.End, pgingestrig.GrdCounts(k.A, t, l.No, "guard"))
	}
	if got := sloRacks(k.A, t); got != `RB ["src_rcl_b/ds_mt/M7"]` {
		t.Errorf("the stopped run changed the rack: %s", got)
	}
	l, res = pgingestrig.PrkGo(k.Va, t, sloTextsA, 2, pgingestrig.PrkService(k.A, t, ingest.GuardRulesChanged))
	pgingestrig.PrkOK(t, "the run accepted", res)
	if pgingestrig.GrdCounts(k.A, t, l.No, "identify,full") != "true" || pgingestrig.PrkRulesOf(k.A, t) != ingest.ComputationRules || ingest.ComputationRules != 5 || res.Report.Isolate.Cardinality != 1 {
		t.Errorf("the run accepted computed everything %s, applied by the rules %d, %d links lost a place", pgingestrig.GrdCounts(k.A, t, l.No, "identify,full"),
			pgingestrig.PrkRulesOf(k.A, t), res.Report.Isolate.Cardinality)
	}
	fresh := pgingestrig.PrkNew(t, planA, planB, true)
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, fresh.Vb, sloTextsB, 0))
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, fresh.Va, sloTextsA, 1))
	if got := sloRacks(k.A, t); got != `RA ["src_rcl_a/ds_sv/SV7"]` || pgingestrig.GrdContent(k.A, t) != pgingestrig.GrdContent(fresh.A, t) {
		t.Errorf("after the run of the rules 4 the KG is\n%s\nand made from the start\n%s", pgingestrig.GrdContent(k.A, t), pgingestrig.GrdContent(fresh.A, t))
	}
}

// sloMount is a record of the random case: its id, the serial of its server and the rack (1 to 3) it says.
type sloMount struct {
	id, serial string
	rack       int
}

// sloRows is the rows of the records of a source (the first source's have a flag), and sloWant the rack each server is in by the rule: the
// first source's when it has the server, else the second's (each source has one record of a serial), as the reference of the record and
// the name of the rack.
func sloRows(mounts []sloMount, flag string) []string {
	var out []string
	for _, m := range mounts {
		out = append(out, fmt.Sprintf("%s,Zorvane,%s,RK%d,1%s", m.id, m.serial, m.rack, flag))
	}
	return out
}

func sloWant(a, b []sloMount) string {
	var out []string
	inA := map[string]bool{}
	for _, m := range a {
		inA[m.serial] = true
		out = append(out, fmt.Sprintf(`R%c ["src_rcl_a/ds_sv/%s"]`, 'A'+m.rack-1, m.id))
	}
	for _, m := range b {
		if !inA[m.serial] {
			out = append(out, fmt.Sprintf(`R%c ["src_rcl_b/ds_mt/%s"]`, 'A'+m.rack-1, m.id))
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// sloRacksSorted is sloRacks a line each in the order of the lines.
func sloRacksSorted(s *pgingestrig.RdfSetup, t *testing.T) string {
	t.Helper()
	lines := strings.Split(sloRacks(s, t), "\n")
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// [REQ-778] [REQ-970] [REQ-634]
func TestSloAfterRandomChangesOfTwoSourcesEveryServerHasTheRackOfTheSourceFirstInTheOrderAndTheComputationOfEverythingChangesNothing(t *testing.T) {
	rng := kernel.NewSeededRng(41)
	pick := func(n int) int { return int(rng.Uint64() % uint64(n)) }
	planA, planB := pgingestrig.PrkPlans(t, 0, 1)
	k := pgingestrig.PrkNew(t, planA, planB, false)
	racks := []string{"RA,RK1", "RB,RK2", "RC,RK3"}
	a := []sloMount{{"SV1", "sn1", 1}}
	b := []sloMount{{"M1", "sn1", 2}, {"M2", "sn2", 3}}
	// a serial the source has no record of (one of the other's, or a new one)
	other := func(own, theirs []sloMount) string {
		has := map[string]bool{}
		for _, m := range own {
			has[m.serial] = true
		}
		for _, m := range theirs {
			if !has[m.serial] && pick(2) == 0 {
				return m.serial
			}
		}
		return fmt.Sprintf("sn%d", 10+len(own)+len(theirs))
	}
	textsA := func() pgingestrig.PgiTexts { return pgingestrig.RclTextsA(racks, sloRows(a, ",on"), []string{"u1"}) }
	textsB := func() pgingestrig.PgiTexts { return pgingestrig.RclTextsB(racks, sloRows(b, "")) }
	cut := 0
	var gotA, gotB []sloMount // the records each source's last run received
	for n := 0; n < 6; n++ {
		switch pick(4) {
		case 0:
			a[pick(len(a))].rack = 1 + pick(3)
		case 1:
			b[pick(len(b))].rack = 1 + pick(3)
		case 2:
			a = append(a, sloMount{fmt.Sprintf("SV%d", len(a)+1), other(a, b), 1 + pick(3)})
		default:
			b = append(b, sloMount{fmt.Sprintf("M%d", len(b)+1), other(b, a), 1 + pick(3)})
		}
		v, texts := k.Va, textsA()
		if n%2 == 0 {
			gotA = append([]sloMount(nil), a...)
		} else {
			v, texts, gotB = k.Vb, textsB(), append([]sloMount(nil), b...)
		}
		res := pgingestrig.PrkRun(t, v, texts, n)
		pgingestrig.PrkOK(t, fmt.Sprintf("run %d", n), res)
		cut += res.Report.Isolate.Cardinality
		if got, want := sloRacksSorted(k.A, t), sloWant(gotA, gotB); got != want {
			t.Fatalf("after run %d the racks are\n%s\nwant\n%s", n, got, want)
		}
	}
	// I2: the computation of everything of the same records (the first source's last files) changes nothing and finds the same problems
	problems := sloProblems(k.A, t)
	k.A.E.Exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, k.A.Ref.SrcNo)
	l, res := pgingestrig.PrkGo(k.Va, t, pgingestrig.RclTextsA(racks, sloRows(gotA, ",on"), []string{"u1"}), 6, nil)
	pgingestrig.PrkOK(t, "the computation of everything", res)
	if pgingestrig.GrdCounts(k.A, t, l.No, "identify,full") != "true" || res.Report.Diff.Rows != 0 || sloProblems(k.A, t) != problems {
		t.Errorf("the computation of everything (%s) has %d rows of difference, and the problems\n%s\nwere\n%s", pgingestrig.GrdCounts(k.A, t, l.No, "identify,full"),
			res.Report.Diff.Rows, sloProblems(k.A, t), problems)
	}
	if cut == 0 || problems == "" {
		t.Errorf("the case took %d links out and has the problems %q", cut, problems)
	}
}

// [REQ-778]
func TestSloAServerThatTakesTheComputationOfTheLinksOverWithAnotherOrderOfTheSourcesIsRefused(t *testing.T) {
	k := pgingestrig.LkoTwo(t, 0, 1, false)
	la := pgingestrig.RclPrepare(k.A, t, sloTextsA, pgingestrig.RclAt(0), true)
	ctx, st := k.A.E.Ctx, k.A.E.St
	start := pgingestrig.RclStart(k.Plans, 1)
	if err := st.BeginRecomputeLinks(ctx, la, start); err != nil {
		t.Fatal(err)
	}
	// the same sources in the other order: the ranks turned round
	turned := map[int64]*ingest.Plan{k.A.Ref.SrcNo: pgingestrig.PgiPlan(t, pgingestrig.LkoRanked(pgingestrig.RclSourceA, 1), pgingestrig.RclMappingA), k.B.Ref.SrcNo: pgingestrig.PgiPlan(t, pgingestrig.LkoRanked(pgingestrig.RclSourceB, 0), pgingestrig.RclMappingB)}
	next := pgingestrig.RclTakeOver(k.A, t, la, "server-b")
	if _, err := ingest.RunRecomputeLinks(ctx, st, next, pgingestrig.RclStart(turned, 1), pgingestrig.RclMaker(t, k.A, turned)); kernel.CodeOf(err) != kernel.CodeConflict {
		t.Errorf("a server with another order of the sources took the run over: %v", err)
	}
	if counts, err := ingest.RunRecomputeLinks(ctx, st, next, start, pgingestrig.RclMaker(t, k.A, k.Plans)); err != nil || counts.Links != 1 {
		t.Errorf("the server with the order the run began with: %+v %v", counts, err)
	}
}
