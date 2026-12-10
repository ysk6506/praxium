package pgingestrun

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"strings"
	"testing"
)

// hldRacks and hldServers are the rows the tests below start from: two servers in a rack, both shown.
var hldRacks = []string{"RA,RK1"}

func hldServers(flag1 string) []string {
	return []string{"SV1,Zorvane,sn1,RK1,1," + flag1, "SV2,Zorvane,sn2,RK1,2,on"}
}

// hldLinks is the number of links the KG has.
func hldLinks(s *pgingestrig.RdfSetup, t *testing.T) int {
	t.Helper()
	return s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".link`, s.Ref.KGNo))
}

// hldNames is the names of the servers that are alive.
func hldNames(s *pgingestrig.RdfSetup, t *testing.T) string { return prkServers(s, t) }

// [REQ-360]
func TestHldARowARuleFiltersOutIsClosedInTheRunWithItsObjectAndLinkAndNotAfterAWait(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	_, res := pgingestrig.GrdGo(v, t, pgingestrig.RclTextsA(hldRacks, hldServers("on"), []string{"u1"}), pgingestrig.GrdAt(0), nil)
	pgingestrig.PrkOK(t, "the first run", res)
	if got := hldNames(s, t); got != "SV1 SV2" || hldLinks(s, t) != 2 {
		t.Fatalf("the first run made %q and %d links", got, hldLinks(s, t))
	}
	// the rule takes SV1 out: one run later, not after three runs and a day
	_, res = pgingestrig.GrdGo(v, t, pgingestrig.RclTextsA(hldRacks, hldServers("off"), []string{"u1"}), pgingestrig.GrdAt(1), nil)
	pgingestrig.PrkOK(t, "the run after the rule took the row out", res)
	if got := hldNames(s, t); got != "SV2" {
		t.Fatalf("the servers that are alive are %q, SV1 has only a row a rule filters out", got)
	}
	if n := hldLinks(s, t); n != 1 {
		t.Errorf("the KG has %d links, the link of SV1 is closed with it", n)
	}
	// the row is back: the object is made again
	_, res = pgingestrig.GrdGo(v, t, pgingestrig.RclTextsA(hldRacks, hldServers("on"), []string{"u1"}), pgingestrig.GrdAt(2), nil)
	pgingestrig.PrkOK(t, "the run after the rule let the row in", res)
	if got := hldNames(s, t); got != "SV1 SV2" || hldLinks(s, t) != 2 {
		t.Errorf("the servers that are alive are %q, with %d links", got, hldLinks(s, t))
	}
}

// hldNoteMapping is the mapping of the usual source with a feed that gives the name of a server from the serial number of rows a rule
// filters out (the filter given), and is before the feed that makes the servers, so that its value wins where it is written.
func hldNoteMapping(filter string) string {
	feed := `{"id":"f_note","dataset":"r_note","object_type":"PhysicalServer","creates_objects":false,"basis":"observed",` +
		`"attributes":[{"attribute":"name","column":"serial"}],` +
		`"identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]},`
	m := strings.Replace(dfiMappingRetire, `"feeds":[`, `"feeds":[`+feed, 1)
	return strings.Replace(m, `"refinements":[`, `"refinements":[{"id":"r_note","input":"ds_sv","ops":[`+filter+`]},`, 1)
}

const hldKeepAll = `{"op":"filter","column":"flag","in":["on","off"]}`

const hldKeepNon = `{"op":"filter","column":"flag","in":["never"]}`

// [REQ-360] [REQ-643]
func TestHldTheValueOfARowARuleFiltersOutIsNeverWrittenNotInTheFirstRunNorToAnObjectAnotherFeedMade(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, hldNoteMapping(hldKeepNon)))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	texts := pgingestrig.RclTextsA(hldRacks, hldServers("on"), []string{"u1"})
	for n := 0; n < 3; n++ {
		_, res := pgingestrig.GrdGo(v, t, texts, pgingestrig.GrdAt(n), nil)
		pgingestrig.PrkOK(t, fmt.Sprintf("run %d", n), res)
		if got := hldNames(s, t); got != "SV1 SV2" {
			t.Fatalf("run %d: the names are %q, the rows a rule filters out gave the name their serial numbers", n, got)
		}
	}
}

// [REQ-360]
func TestHldAValueARowARuleFiltersOutWroteBeforeIsGoneInTheNextRunWhichComputesEverythingByTheNewRules(t *testing.T) {
	// the rule lets the rows of the note feed in, and the feed gives the serial number as the name of the servers
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, hldNoteMapping(hldKeepAll)))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	texts := pgingestrig.RclTextsA(hldRacks, hldServers("on"), []string{"u1"})
	_, res := pgingestrig.GrdGo(v, t, texts, pgingestrig.GrdAt(0), nil)
	pgingestrig.PrkOK(t, "the first run", res)
	if got := hldNames(s, t); got != "" {
		t.Fatalf("the rows the rule lets in did not give the name: %q", got)
	}
	// the rule takes the rows out, as a program of the earlier rules (which fed such rows) left the KG
	s.E.Exec(t, `UPDATE source_state SET `+pgschema.ColAppliedRules+` = $2 WHERE src_no = $1`, s.Ref.SrcNo, ingest.ComputationRules-1)
	taken := &pgingestrig.RdfSetup{E: s.E, Kg: s.Kg, Plan: pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, hldNoteMapping(hldKeepNon)), Ref: s.Ref}
	l, res := pgingestrig.GrdGo(pgingestrig.FlwServerOf(taken, t, "server-a", nil), t, texts, pgingestrig.GrdAt(1), nil)
	pgingestrig.PrkOK(t, "the next run", res)
	if got := hldNames(s, t); got != "SV1 SV2" || pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "true" || pgingestrig.PrkRulesOf(s, t) != ingest.ComputationRules {
		t.Errorf("the names after the next run are %q (everything computed: %s)", got, pgingestrig.GrdCounts(s, t, l.No, "identify,full"))
	}
}
