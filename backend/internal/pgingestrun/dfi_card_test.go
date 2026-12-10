package pgingestrun

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"slices"
	"strings"
	"testing"
	"time"
)

// dfiShouldClose is the links of the KG the run did not stage that do not stay (written apart from the step: the isolation did not take them
// out, no end of them retires, and a record the run does not read stands under them or none does), by their ids.
func dfiShouldClose(s *pgingestrig.RdfSetup, t *testing.T) []string {
	t.Helper()
	return pgingestrig.ExpList(s.E, t, fmt.Sprintf(`SELECT k.ref FROM "s_%[1]d".link k WHERE NOT EXISTS (SELECT 1 FROM "s_%[1]d".stage_link l WHERE l.link_no = k.link_no) AND NOT (
		NOT EXISTS (SELECT 1 FROM "s_%[1]d".calc_isolated i WHERE i.kind = 2 AND i.entity_no = k.link_no)
		AND NOT EXISTS (SELECT 1 FROM "s_%[1]d".calc_object c WHERE c.obj_no IN (k.src, k.dst) AND c.why = 4 AND NOT EXISTS (SELECT 1 FROM "s_%[1]d".stage_object x WHERE x.obj_no = c.obj_no))
		AND (EXISTS (SELECT 1 FROM "s_%[1]d".record_ref f WHERE f.role = 2 AND f.target_no = k.link_no AND f.state = 0
				AND NOT EXISTS (SELECT 1 FROM "s_%[1]d".calc_record c WHERE c.src_no = f.src_no AND c.dataset_no = f.dataset_no AND c.key = f.key))
			OR NOT EXISTS (SELECT 1 FROM "s_%[1]d".record_ref f WHERE f.role = 2 AND f.target_no = k.link_no AND f.state = 0))) ORDER BY k.ref COLLATE "C"`, s.Ref.KGNo))
}

// [REQ-962] [REQ-778]
func TestDfiTheLinksTheDifferenceClosesAreTheOnesTheCheckOfTheCardinalityLetsGoWhateverTheSourceOfTheirRecords(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	k := dfiApplierOf(s, t)
	racks := []string{"RA,RK1", "RB,RK2", "RC,RK3"}
	steps := [][]string{
		// SV1 and SV1b are one server that two racks are said for; so are SV3, SV3b and SV3c
		{"SV1,Zorvane,sn1,RK1,1,on", "SV1b,Zorvane,sn1,RK2,2,on", "SV3,Zorvane,sn3,RK3,4,on", "SV3b,Zorvane,sn3,RK1,5,on", "SV3c,Zorvane,sn3,RK2,6,on"},
		// the record whose link the KG has says another rack; another record of the server says nothing new
		{"SV1,Zorvane,sn1,RK3,1,on", "SV1b,Zorvane,sn1,RK2,2,on", "SV3,Zorvane,sn3,RK3,4,on", "SV3b,Zorvane,sn3,RK1,5,on", "SV3c,Zorvane,sn3,RK2,7,on"},
		// the record that had the place says the rack another record says; a record that lost says another
		{"SV1,Zorvane,sn1,RK2,1,on", "SV1b,Zorvane,sn1,RK2,2,on", "SV3,Zorvane,sn3,RK2,4,on", "SV3b,Zorvane,sn3,RK3,5,on", "SV3c,Zorvane,sn3,RK2,7,on"},
		// a record is not seen any more (its link stays until the record is closed, three runs later)
		{"SV1,Zorvane,sn1,RK2,1,on", "SV1b,Zorvane,sn1,RK2,2,on", "SV3,Zorvane,sn3,RK2,4,on", "SV3b,Zorvane,sn3,RK3,5,on"},
	}
	closed := 0
	for n, servers := range steps {
		at := pgingestrig.RdfT0.Add(time.Duration(n) * 13 * time.Hour)
		l, counts := dfiRunTo(s, t, pgingestrig.RclTextsA(racks, servers, nil), at, false, 0, 0)
		dfiShape(s, t, counts, 0)
		want := dfiShouldClose(s, t)
		got := pgingestrig.ExpList(s.E, t, fmt.Sprintf(`SELECT ref FROM "s_%d".ingest_diff WHERE kind = 2 AND change_kind = 2 ORDER BY ref COLLATE "C"`, s.Ref.KGNo))
		if !slices.Equal(got, want) {
			t.Errorf("step %d: the difference closes %v and the links that do not stay are %v", n, got, want)
		}
		closed += len(got)
		dfiApply(s, t, k, l)
		dfiSettle(s, t, l)
		dfiHead(s, t, k)
		// every server is mounted in one rack at most
		if two := pgingestrig.ExpList(s.E, t, fmt.Sprintf(`SELECT src::text FROM "s_%d".link GROUP BY src HAVING count(*) > 1`, s.Ref.KGNo)); len(two) > 0 {
			t.Errorf("step %d: the servers %v are mounted twice:\n%s", n, two, dfiKGText(s, t))
		}
	}
	if closed < 2 {
		t.Errorf("the runs closed %d links", closed)
	}
	if got := dfiKGText(s, t); !strings.Contains(got, "l ") {
		t.Errorf("the KG has no link:\n%s", got)
	}
	// two sources (ADR-0160): the second source's link is in the KG, and the run of the first, first in the order, reads its record again and
	// stages it again; the check of the cardinality takes it out for the first source's link, and the difference closes it and nothing else
	planA, planB := pgingestrig.PrkPlans(t, 0, 1)
	two := pgingestrig.PrkNew(t, planA, planB, true)
	pgingestrig.PrkOK(t, "the second source", pgingestrig.PrkRun(t, two.Vb, sloTextsB, 0))
	plans := map[int64]*ingest.Plan{two.A.Ref.SrcNo: planA, two.B.Ref.SrcNo: planB}
	at := pgingestrig.GrdAt(1)
	l, _ := pgingestrig.IdnPipeline(two.A, t, sloTextsA, at, 0)
	pgingestrig.RcpExpand(two.A, t, l, false)
	pgingestrig.RclObjects(two.A, t, l, plans, at.UTC().Format(time.RFC3339), 0)
	pgingestrig.RclDo(two.A, t, l, plans, 0)
	isoDo(two.A, t, l, plans, 0)
	counts := dfiDo(two.A, t, l, 0, 0)
	dfiShape(two.A, t, counts, 0)
	pushed := pgingestrig.ExpList(two.A.E, t, fmt.Sprintf(`SELECT i.ref FROM "s_%[1]d".calc_isolated i JOIN "s_%[1]d".link k ON k.link_no = i.entity_no WHERE i.kind = %[2]d AND i.phase = %[3]d`,
		two.A.Ref.KGNo, pgschema.DiffKindLink, pgschema.IsolatePhaseCard))
	got := pgingestrig.ExpList(two.A.E, t, fmt.Sprintf(`SELECT ref FROM "s_%d".ingest_diff WHERE kind = 2 AND change_kind = 2 ORDER BY ref COLLATE "C"`, two.A.Ref.KGNo))
	if want := dfiShouldClose(two.A, t); len(pushed) != 1 || !slices.Equal(got, want) || !slices.Equal(got, pushed) {
		t.Errorf("of two sources the check took out the link of the KG %v, the difference closes %v and the links that do not stay are %v", pushed, got, want)
	}
}
