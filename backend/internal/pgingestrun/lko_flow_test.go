package pgingestrun

import (
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"sort"
	"strings"
	"testing"
	"time"
)

// lkoRanked is the definition of a source with the rank given (a negative rank leaves the field out).
func lkoRanked(src string, rank int) string {
	if rank < 0 {
		return src
	}
	return strings.Replace(src, `"adapter":"file"`, fmt.Sprintf(`"rank":%d,"adapter":"file"`, rank), 1)
}

// lkoTwo is a KG with the two sources of the links attached with the ranks given (the second one finds the rack and the server the first
// makes, rclMappingB), the second attached first when bFirst, so that its number is the smaller one.
func lkoTwo(t *testing.T, rankA, rankB int, bFirst bool) pgingestrig.RclKnown {
	t.Helper()
	planA, planB := pgingestrig.PgiPlan(t, lkoRanked(pgingestrig.RclSourceA, rankA), pgingestrig.RclMappingA), pgingestrig.PgiPlan(t, lkoRanked(pgingestrig.RclSourceB, rankB), pgingestrig.RclMappingB)
	var a, b *pgingestrig.RdfSetup
	if bFirst {
		b = pgingestrig.RdfNew(t, planB)
		a = &pgingestrig.RdfSetup{E: b.E, Kg: b.Kg, Plan: planA, Ref: b.E.Attach(t, b.Kg, planA)}
	} else {
		a = pgingestrig.RdfNew(t, planA)
		b = &pgingestrig.RdfSetup{E: a.E, Kg: a.Kg, Plan: planB, Ref: a.E.Attach(t, a.Kg, planB)}
	}
	return pgingestrig.RclKnown{A: a, B: b, Plans: map[int64]*ingest.Plan{a.Ref.SrcNo: a.Plan, b.Ref.SrcNo: b.Plan}}
}

// lkoReasons is the reasons of the conflicts of the links of the run, as dataset/key: reason.
func lkoReasons(s *pgingestrig.RdfSetup, t *testing.T) []string {
	t.Helper()
	return pgingestrig.ExpList(s.E, t, fmt.Sprintf(`SELECT d.dataset_id || '/' || c.key || ': ' || p.reason FROM "s_%[1]d".calc_problem p JOIN "s_%[1]d".calc_record c ON c.rid = p.rid
		JOIN source_dataset d ON d.dataset_no = c.dataset_no WHERE p.kind = '%[2]s' AND p.reason LIKE '%[3]s%%' ORDER BY 1`, s.Ref.KGNo, pgschema.ProblemSourceConflict, pgingestrig.RclConflictReason))
}

// lkoStepOutcome runs the first source (the server SV7 in the rack at 3) and then the second (the mount M7 of the same server in the same
// rack at 5) up to their links, with pages of the size given, and gives what the run of the second made: the links staged, the references
// of the ends, the problems and their reasons, and whether a record that was used for a link on a page lost it to one of a later page.
func lkoStepOutcome(k pgingestrig.RclKnown, t *testing.T, lines int) (string, pgingestrig.RclLink, bool) {
	t.Helper()
	la := pgingestrig.RclPrepare(k.A, t, pgingestrig.RclTextsA([]string{"RA,RK1"}, []string{"SV7,Zorvane,sn7,RK1,3,on"}, []string{"u1"}), pgingestrig.RclAt(0), true)
	if n := pgingestrig.RclDo(k.A, t, la, k.Plans, lines).Links; n != 1 {
		t.Fatalf("%d links in the run of the first source", n)
	}
	pgingestrig.RcpApply(k.A, t)
	k.A.RdfSettle(t, la)
	lb, _ := pgingestrig.IdnPipeline(k.B, t, pgingestrig.RclTextsB([]string{"RA,RK1"}, []string{"M7,Zorvane,sn7,RK1,5"}), pgingestrig.RclAt(1), 0)
	pgingestrig.RcpExpand(k.B, t, lb, true)
	pgingestrig.RclObjects(k.B, t, lb, k.Plans, pgingestrig.RclAt(1).UTC().Format(time.RFC3339), 0)
	displaced := false
	k.B.E.St.RclSeen = func(_ *sql.Tx, what, _ string, _ []any) {
		if strings.HasPrefix(what, "make the references of the records that are not used any more") {
			displaced = true
		}
	}
	counts := pgingestrig.RclDo(k.B, t, lb, k.Plans, lines)
	k.B.E.St.RclSeen = nil
	got := pgingestrig.RclStaged(k.B, t)
	if len(got) != 1 || counts.Links != 1 || counts.Lost != 1 || counts.Carried == 0 || counts.Conflicts != 1 {
		t.Fatalf("the links: %s (%+v)", pgingestrig.RclText(got), counts)
	}
	var link pgingestrig.RclLink
	for _, g := range got {
		link = g
	}
	out := pgingestrig.RclText(got) + "\n" + strings.Join(pgingestrig.RclRefs(k.B, t), "\n") + "\n" + strings.Join(pgingestrig.RclProblems(k.B, t), " ") + "\n" + strings.Join(lkoReasons(k.B, t), "\n")
	return out, link, displaced
}

// [REQ-769] [REQ-870] [REQ-766]
func TestLkoTheSameLinkOfTwoSourcesIsMadeByTheSourceFirstInTheOrderAndTheOtherRecordIsUnresolvedAndToldWhyWhateverTheNumbersAndPages(t *testing.T) {
	displaced := 0
	for _, c := range []struct {
		name         string
		rankA, rankB int
		winner       string // the reference of the record that makes the link, and the problem of the one that loses
		position     string
		lost, reason string
	}{
		{"one rank", -1, -1, "src_rcl_a/ds_sv/SV7", `"v":3`, "link_conflict/ds_mt/M7",
			"ds_mt/M7: the link MOUNTED_IN from SV7 to RA is made again by l_mounted (dataset ds_sv, row SV7) with other attributes: {position_u=5 fact} here, " +
				"{position_u=3 fact, face=front assumed} there; the one there is used, as its source src_rcl_a comes first in the order of the sources " +
				"(both have the rank 0 and src_rcl_a is before src_rcl_b by its id) and the attributes are not merged"},
		{"the second source first by its rank", 1, 0, "src_rcl_b/ds_mt/M7", `"v":5`, "link_conflict/ds_sv/SV7",
			"ds_sv/SV7: the link MOUNTED_IN from SV7 to RA is made again by l_mount_b (dataset ds_mt, row M7) with other attributes: {position_u=3 fact, face=front assumed} here, " +
				"{position_u=5 fact} there; the one there is used, as its source src_rcl_b comes first in the order of the sources (its rank 0 is before the rank 1 of src_rcl_a) " +
				"and the attributes are not merged"},
	} {
		want := ""
		for _, run := range []struct {
			bFirst bool
			lines  int
		}{{false, 1}, {true, 0}} {
			k := lkoTwo(t, c.rankA, c.rankB, run.bFirst)
			got, link, flipped := lkoStepOutcome(k, t, run.lines)
			if flipped {
				displaced++
			}
			if want == "" {
				want = got
			} else if got != want {
				t.Errorf("%s: with the second source put first %v and pages of %d the run made\n%s\nand not\n%s", c.name, run.bFirst, run.lines, got, want)
			}
			if !strings.Contains(link.SourceRefs, c.winner) || strings.Count(link.SourceRefs, "/") != 2 || !strings.Contains(strings.ReplaceAll(link.Doc, " ", ""), c.position) {
				t.Errorf("%s: the link is %s", c.name, link.RclText())
			}
			winRef, loseRef := "ds_sv/SV7/2/0/"+link.Ref, "ds_mt/M7/2/1/-"
			if c.rankB == 0 {
				winRef, loseRef = "ds_mt/M7/2/0/"+link.Ref, "ds_sv/SV7/2/1/-"
			}
			if refs := strings.Join(pgingestrig.RclRefs(k.B, t), "\n"); !strings.Contains(refs, winRef) || !strings.Contains(refs, loseRef) {
				t.Errorf("%s: the references:\n%s", c.name, refs)
			}
			if problems := strings.Join(pgingestrig.RclProblems(k.B, t), " "); problems != c.lost {
				t.Errorf("%s: the problems are %v, want %s", c.name, problems, c.lost)
			}
			if reasons := strings.Join(lkoReasons(k.B, t), "\n"); reasons != c.reason {
				t.Errorf("%s: the reason is\n%s\nwant\n%s", c.name, reasons, c.reason)
			}
		}
	}
	// the ends of the two records come in one order whatever the ranks (the sources are put to the KG in one order for the pages of one), so
	// with pages of one the record of a later page takes the link from the one of an earlier page in one of the two cases
	if displaced == 0 {
		t.Error("no run had the record of a later page take the link from the record an earlier page used")
	}
}

// [REQ-769]
func TestLkoTheWindowOfTheDatabaseOrdersTheRecordsOfALinkAsGoDoesAndItsLastIsTheOneGoChooses(t *testing.T) {
	if !strings.Contains(pgingest.RclConflictsSQL, pgingest.RclWhoSources+" WINDOW w AS (PARTITION BY x.ref ORDER BY "+pgingest.RclWhoOrder+")") {
		t.Fatal("the statement of the conflicts of the links does not order the records by the order this test holds")
	}
	e := pgingestrig.PgiOpen(t)
	e.Exec(t, `CREATE TABLE lko_who (rid bigint, src_no int, def_no int, held boolean, dataset_no int, key text)`)
	rng := kernel.NewSeededRng(11)
	keys := []string{"a", "B", "b", "a\x1fb", "é", "Z9", "aa"}
	for round := 0; round < 8; round++ {
		// four sources numbered 1 to 4 in an order (places) of their own, and ranks the words of the statement would say
		places := []int{0, 1, 2, 3}
		for i := len(places) - 1; i > 0; i-- {
			j := int(rng.Uint64() % uint64(i+1))
			places[i], places[j] = places[j], places[i]
		}
		var cands []ingest.LinkCandidate
		var rids, srcs, defs, helds, dss, ks []string
		seen := map[ingest.LinkOrder]bool{}
		for rid := int64(1); rid <= 40; rid++ {
			src := int64(1 + rng.Uint64()%4)
			o := ingest.LinkOrder{Place: places[src-1], SrcNo: src, Def: int(rng.Uint64() % 2), Held: rng.Uint64()%3 == 0, DatasetNo: int64(1 + rng.Uint64()%2),
				Key: keys[rng.Uint64()%uint64(len(keys))]}
			if seen[o] {
				continue // no two records have one order
			}
			seen[o] = true
			cands = append(cands, ingest.LinkCandidate{Row: ingest.LinkRow{Ref: "l1", Def: o.Def}, Who: ingest.LinkWho{Rid: rid, Order: o}})
			rids, srcs, defs = append(rids, fmt.Sprint(rid)), append(srcs, fmt.Sprint(src)), append(defs, fmt.Sprint(o.Def))
			helds, dss, ks = append(helds, fmt.Sprint(o.Held)), append(dss, fmt.Sprint(o.DatasetNo)), append(ks, o.Key)
		}
		e.Exec(t, `TRUNCATE lko_who`)
		e.Exec(t, `INSERT INTO lko_who SELECT * FROM unnest($1::text::bigint[], $2::text::int[], $3::text::int[], $4::text::boolean[], $5::text::int[], $6::text::text[])`,
			pgingest.TextArray(rids), pgingest.TextArray(srcs), pgingest.TextArray(defs), pgingest.TextArray(helds), pgingest.TextArray(dss), pgingest.TextArray(ks))
		var nos, at, ranks []string
		for src := 1; src <= 4; src++ {
			nos, at, ranks = append(nos, fmt.Sprint(src)), append(at, fmt.Sprint(places[src-1])), append(ranks, fmt.Sprint(places[src-1]/2))
		}
		// the statement's own words for the join and the order; $1 and $2 are the range of the links, which this table has no column for
		got := lkoQuery(e, t, `SELECT x.rid FROM lko_who x `+pgingest.RclWhoSources+` WHERE $1::text = $2::text ORDER BY `+pgingest.RclWhoOrder, "", "", pgingest.TextArray(nos), pgingest.TextArray(at), pgingest.TextArray(ranks))
		goOrder := append([]ingest.LinkCandidate{}, cands...)
		sort.Slice(goOrder, func(i, j int) bool { return goOrder[i].Who.Order.Before(goOrder[j].Who.Order) })
		var want []int64
		for _, c := range goOrder {
			want = append(want, c.Who.Rid)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("round %d (places %v): the database orders the records\n%v\nand Go\n%v", round, places, got, want)
		}
		if el := ingest.ElectLinks(nil, cands); len(el.Wins) != 1 || el.Wins[0].Who.Rid != got[len(got)-1] {
			t.Errorf("round %d: Go chooses %+v and the last of the database is %d", round, el.Wins, got[len(got)-1])
		}
	}
}

// lkoQuery reads the numbers a query gives, in its order.
func lkoQuery(e *pgingestrig.PgiEnv, t *testing.T, query string, args ...any) []int64 {
	t.Helper()
	rows, err := e.Admin.QueryContext(e.Ctx, query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// lkoLinks is the open links of the KG by the ids of their two ends, with their attributes and the references of their sources.
func lkoLinks(s *pgingestrig.RdfSetup, t *testing.T) string {
	t.Helper()
	return s.E.Text(t, fmt.Sprintf(`SELECT string_agg(a.ref || ' ' || l.type_no || ' ' || b.ref || ' ' || l.doc::text || ' ' || l.source_refs::text, E'\n' ORDER BY a.ref, l.type_no, b.ref)
		FROM "s_%[1]d".link l JOIN "s_%[1]d".object a ON a.obj_no = l.src JOIN "s_%[1]d".object b ON b.obj_no = l.dst`, s.Ref.KGNo))
}

// lkoMount is the attributes and the references of the open link of the server sn7 (made by the record SV7 or M7), or "" when it has none.
func lkoMount(s *pgingestrig.RdfSetup, t *testing.T) string {
	t.Helper()
	return s.E.Text(t, fmt.Sprintf(`SELECT string_agg(l.doc::text || ' ' || l.source_refs::text, E'\n') FROM "s_%d".link l
		WHERE l.source_refs::text LIKE '%%/SV7"%%' OR l.source_refs::text LIKE '%%/M7"%%'`, s.Ref.KGNo))
}

// [REQ-766] [REQ-769]
func TestLkoTheLinkOfTwoSourcesIsTheFirstSourcesWhicheverWasReceivedFirstAndWhenItsRecordClosesTheNextOnesAndThenNone(t *testing.T) {
	planA, planB := prkPlans(t, -1, -1) // one rank: src_rcl_a is first by its id
	ab := pgingestrig.PrkNew(t, planA, planB, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, ab.Va, prkTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, ab.Vb, prkTextsB, 1))
	ba := pgingestrig.PrkNew(t, planA, planB, true)
	pgingestrig.PrkOK(t, "the second source first", pgingestrig.PrkRun(t, ba.Vb, prkTextsB, 0))
	pgingestrig.PrkOK(t, "the first source after it", pgingestrig.PrkRun(t, ba.Va, prkTextsA, 1))
	if a, b := lkoLinks(ab.A, t), lkoLinks(ba.A, t); a != b || a == "" {
		t.Errorf("the order the sources were put and received in changes the links:\n%s\n---\n%s", a, b)
	}
	if got := lkoMount(ab.A, t); !strings.Contains(got, `"v": 3`) || !strings.Contains(got, `["src_rcl_a/ds_sv/SV7"]`) {
		t.Fatalf("the link both sources make is %s", got)
	}
	// the first source does not show the server any more: its record waits and is closed when its time is up, and the link stays all along
	noServer := pgingestrig.RclTextsA([]string{"RA,RK1"}, nil, []string{"u1"})
	n := 2
	for ; n < 8 && strings.Contains(lkoMount(ab.A, t), "src_rcl_a"); n++ {
		pgingestrig.PrkOK(t, "the first source without the server", pgingestrig.PrkRun(t, ab.Va, noServer, n))
		if lkoMount(ab.A, t) == "" {
			t.Fatalf("run %d: the link closed while the second source's record makes it", n)
		}
	}
	if got := lkoMount(ab.A, t); !strings.Contains(got, `"v": 5`) || !strings.Contains(got, `["src_rcl_b/ds_mt/M7"]`) {
		t.Fatalf("after the first source's record closed the link is %s", got)
	}
	// the second source does not show the mount any more: when its record is closed no record makes the link, and it closes
	onlyM9 := pgingestrig.RclTextsB([]string{"RA,RK1"}, []string{"M9,Zorvane,sn9,RK1,6"})
	for m := 0; m < 6 && lkoMount(ab.A, t) != ""; m, n = m+1, n+1 {
		pgingestrig.PrkOK(t, "the second source without the mount", pgingestrig.PrkRun(t, ab.Vb, onlyM9, n))
	}
	if got := lkoMount(ab.A, t); got != "" || !strings.Contains(lkoLinks(ab.A, t), `src_rcl_b/ds_mt/M9`) {
		t.Errorf("after the last record of the link closed the link is %q and the links are\n%s", got, lkoLinks(ab.A, t))
	}
}

// [REQ-772] [REQ-769]
func TestLkoAfterTheRanksChangeTheLinksAreTheOnesAKGMadeWithTheNewRanksHasAndTheRanksTakenBackGiveTheOldOnes(t *testing.T) {
	planA, planB := prkPlans(t, -1, -1)
	k := pgingestrig.PrkNew(t, planA, planB, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, k.Va, prkTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, k.Vb, prkTextsB, 1))
	before := lkoLinks(k.A, t)
	// the second source is put first by its rank: the run accepted computes everything, and the link is its record's
	planA1, planB0 := prkPlans(t, 1, 0)
	pgingestrig.PrkServe(&k, t, planA1, planB0)
	_, res := pgingestrig.PrkGo(k.Va, t, prkTextsA, 2, pgingestrig.PrkService(k.A, t, ingest.GuardDefinitionsChanged))
	pgingestrig.PrkOK(t, "the run after the ranks changed", res)
	if got := lkoMount(k.A, t); !strings.Contains(got, `["src_rcl_b/ds_mt/M7"]`) {
		t.Errorf("after the ranks changed the link is %s", got)
	}
	fresh := pgingestrig.PrkNew(t, planA1, planB0, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, fresh.Va, prkTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, fresh.Vb, prkTextsB, 1))
	if a, b := lkoLinks(k.A, t), lkoLinks(fresh.A, t); a != b {
		t.Errorf("the links after the ranks changed are not the ones made with them:\n%s\n---\n%s", a, b)
	}
	// the other source's next run computes everything and finds nothing to change; the ranks taken back give the links back
	_, res = pgingestrig.PrkGo(k.Vb, t, prkTextsB, 3, pgingestrig.PrkService(k.B, t, ingest.GuardDefinitionsChanged))
	if pgingestrig.PrkOK(t, "the other source", res); res.Report.Diff.Rows != 0 {
		t.Errorf("the other source's run after the ranks changed has %d rows of difference", res.Report.Diff.Rows)
	}
	pgingestrig.PrkServe(&k, t, planA, planB)
	_, res = pgingestrig.PrkGo(k.Va, t, prkTextsA, 4, pgingestrig.PrkService(k.A, t, ingest.GuardDefinitionsChanged))
	if pgingestrig.PrkOK(t, "the run with the ranks taken back", res); lkoLinks(k.A, t) != before {
		t.Errorf("the ranks taken back left the links\n%s\nand not\n%s", lkoLinks(k.A, t), before)
	}
}

// [REQ-773] [REQ-769]
func TestLkoALinkTheRulesBeforeGaveTheLargerNumberIsTheFirstSourcesInTheRunAcceptedAfterTheStopForTheRules(t *testing.T) {
	// the KG is made where the second source's record is used for the link: what the rules 2 made of two sources of one rank when the
	// second has the larger number (it is put to the KG after the first)
	planA1, planB0 := prkPlans(t, 1, 0)
	k := pgingestrig.PrkNew(t, planA1, planB0, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, k.Va, prkTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, k.Vb, prkTextsB, 1))
	if k.B.Ref.SrcNo <= k.A.Ref.SrcNo || !strings.Contains(lkoMount(k.A, t), `["src_rcl_b/ds_mt/M7"]`) {
		t.Fatalf("the KG of the rules before: the numbers %d and %d, the link %s", k.A.Ref.SrcNo, k.B.Ref.SrcNo, lkoMount(k.A, t))
	}
	// the definitions are of one rank, and the first source is written down as having applied them by the rules 2 (a program before this one)
	planA, planB := prkPlans(t, -1, -1)
	pgingestrig.PrkServe(&k, t, planA, planB)
	set := k.Va.Plans.DefinitionSet()
	k.A.E.Exec(t, `UPDATE source_state SET applied_definition_set = $2, `+pgschema.ColAppliedRules+` = 2 WHERE src_no = $1`, k.A.Ref.SrcNo, set[:])
	l, res := pgingestrig.PrkGo(k.Va, t, prkTextsA, 2, pgingestrig.PrkService(k.A, t))
	if res.End.Code != string(ingest.CodeGuardStop) || pgingestrig.GrdCounts(k.A, t, l.No, "guard") != `[{"code": "computation_rules_changed", "stop": true}]` {
		t.Fatalf("the run of the rules 2 came out as %+v: %s", res.End, pgingestrig.GrdCounts(k.A, t, l.No, "guard"))
	}
	if !strings.Contains(lkoMount(k.A, t), "src_rcl_b") {
		t.Errorf("the stopped run changed the link: %s", lkoMount(k.A, t))
	}
	l, res = pgingestrig.PrkGo(k.Va, t, prkTextsA, 2, pgingestrig.PrkService(k.A, t, ingest.GuardRulesChanged))
	pgingestrig.PrkOK(t, "the run accepted", res)
	if pgingestrig.GrdCounts(k.A, t, l.No, "identify,full") != "true" || prkRulesOf(k.A, t) != ingest.ComputationRules || res.Report.Diff.Rows == 0 {
		t.Errorf("the run accepted computed everything %s, applied by the rules %d, with %d rows of difference", pgingestrig.GrdCounts(k.A, t, l.No, "identify,full"),
			prkRulesOf(k.A, t), res.Report.Diff.Rows)
	}
	// the link is the first source's now, as in a KG made with these definitions by these rules from the start
	fresh := pgingestrig.PrkNew(t, planA, planB, false)
	pgingestrig.PrkOK(t, "the first source", pgingestrig.PrkRun(t, fresh.Va, prkTextsA, 0))
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, fresh.Vb, prkTextsB, 1))
	if got := lkoMount(k.A, t); !strings.Contains(got, `["src_rcl_a/ds_sv/SV7"]`) || lkoLinks(k.A, t) != lkoLinks(fresh.A, t) {
		t.Errorf("after the run of the new rules the links are\n%s\nand made from the start\n%s", lkoLinks(k.A, t), lkoLinks(fresh.A, t))
	}
}
