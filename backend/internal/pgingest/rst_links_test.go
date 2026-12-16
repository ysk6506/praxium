package pgingest

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// rstSetup makes the KG of one source with three servers in racks, then does what a restore leaves: the references of the records to the
// links are gone (the records and the KG came from two moments), a link of one server says that another source made it, and a link of
// another says that nothing of an ingestion did.
func rstSetup(t *testing.T) (*rdfSetup, *dfiKG) {
	t.Helper()
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	k := dfiApplierOf(s, t)
	racks := []string{"RA,RK1", "RB,RK2", "RC,RK3"}
	dfiStep(s, t, k, rclTextsA(racks, []string{"SV1,Zorvane,sn1,RK1,1,on", "SV2,Zorvane,sn2,RK1,2,on", "SV3,Zorvane,sn3,RK1,3,on"}, nil), rdfT0, false)
	if n := s.e.count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".link`, s.ref.KGNo)); n != 3 {
		t.Fatalf("the KG has %d links", n)
	}
	return s, k
}

// rstLinkOf is the id of the link that starts at the server of the name (the KG may have more than one when a link was closed and made again).
func rstLinkOf(s *rdfSetup, t *testing.T, name string) []string {
	t.Helper()
	return expList(s.e, t, fmt.Sprintf(`SELECT l.ref FROM "s_%[1]d".link l JOIN "s_%[1]d".object o ON o.obj_no = l.src WHERE o.name = '%[2]s' ORDER BY l.ref`, s.ref.KGNo, name))
}

// After a restore the references of the records to the links of the KG are gone. A full computation of the source closes the links of the source
// that no record of it stands under and that it did not make again, and leaves alone the links of another source and the ones no ingestion made.
//
// [REQ-1610] [REQ-1611]
func TestRstAFullRunClosesTheLinksOfItsSourceThatNoRecordStandsUnderAndLeavesTheOnesOfOthers(t *testing.T) {
	s, k := rstSetup(t)
	kg := s.ref.KGNo
	own, other, none := rstLinkOf(s, t, "SV1"), rstLinkOf(s, t, "SV2"), rstLinkOf(s, t, "SV3")
	s.e.exec(t, fmt.Sprintf(`DELETE FROM "s_%d".record_ref WHERE role = 2`, kg))
	s.e.exec(t, fmt.Sprintf(`UPDATE "s_%d".link SET source_refs = '["another_source/ds/k"]' WHERE ref = '%s'`, kg, other[0]))
	s.e.exec(t, fmt.Sprintf(`UPDATE "s_%d".link SET source_refs = '[]' WHERE ref = '%s'`, kg, none[0]))
	// every server is said to be in the second rack now
	racks := []string{"RA,RK1", "RB,RK2", "RC,RK3"}
	texts := rclTextsA(racks, []string{"SV1,Zorvane,sn1,RK2,1,on", "SV2,Zorvane,sn2,RK2,2,on", "SV3,Zorvane,sn3,RK2,3,on"}, nil)
	l, _ := dfiRunTo(s, t, texts, rdfT0.Add(13*time.Hour), true, 0, 0)
	got := expList(s.e, t, fmt.Sprintf(`SELECT ref FROM "s_%d".ingest_diff WHERE kind = 2 AND change_kind = 2 ORDER BY ref COLLATE "C"`, kg))
	if !slices.Equal(got, own) {
		t.Errorf("the difference closes %v, the link of the source with no record under it is %v (the others %v and %v stay)", got, own, other, none)
	}
	dfiApply(s, t, k, l)
	dfiSettle(s, t, l)
	dfiHead(s, t, k)
	// the server whose link was closed is in the new rack, once; the links of another source and of none are there
	if n := len(rstLinkOf(s, t, "SV1")); n != 1 || slices.Equal(rstLinkOf(s, t, "SV1"), own) {
		t.Errorf("SV1 has the links %v after its old link %v was closed", rstLinkOf(s, t, "SV1"), own)
	}
	if !slices.Equal(rstLinkOf(s, t, "SV2"), other) || !slices.Equal(rstLinkOf(s, t, "SV3"), none) {
		t.Errorf("the links of another source and of none were changed: %v %v", rstLinkOf(s, t, "SV2"), rstLinkOf(s, t, "SV3"))
	}
}

// A run that reads what changed (not everything of its source) leaves a link with no record under it, as it did: it cannot tell the link is
// not held by a record it did not read.
//
// [REQ-1610]
func TestRstARunThatReadsWhatChangedLeavesTheLinkWithNoRecordUnderIt(t *testing.T) {
	s, k := rstSetup(t)
	kg := s.ref.KGNo
	own := rstLinkOf(s, t, "SV1")
	s.e.exec(t, fmt.Sprintf(`DELETE FROM "s_%d".record_ref WHERE role = 2`, kg))
	racks := []string{"RA,RK1", "RB,RK2", "RC,RK3"}
	l, _ := dfiRunTo(s, t, rclTextsA(racks, []string{"SV1,Zorvane,sn1,RK2,1,on", "SV2,Zorvane,sn2,RK1,2,on", "SV3,Zorvane,sn3,RK1,3,on"}, nil), rdfT0.Add(13*time.Hour), false, 0, 0)
	if got := expList(s.e, t, fmt.Sprintf(`SELECT ref FROM "s_%d".ingest_diff WHERE kind = 2 AND change_kind = 2`, kg)); len(got) != 0 {
		t.Errorf("a run of what changed closes %v", got)
	}
	dfiApply(s, t, k, l)
	if got := rstLinkOf(s, t, "SV1"); !slices.Contains(got, own[0]) {
		t.Errorf("the link %v is gone: %v", own, got)
	}
}
