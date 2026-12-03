package ingest

import (
	"strings"
	"testing"
)

// What a person is told decided between the values of the sources (ADR-0148 decision 10, ADR-0154): the end of the sentence of a value that
// lost, the counts of the attributes two sources gave, and the ties of the ranks a definition set has. Every helper here starts with cfv, so
// that none meets a name of another test file of this folder; they declare no method.

// cfvPower is the attribute power_state of the mapping of the fixtures, and the same with a rank.
const cfvPower = `{"attribute":"power_state","column":"power_state"}`

func cfvRanked(rank string) string {
	return strings.Replace(mappingJSON, cfvPower, `{"attribute":"power_state","column":"power_state","rank":`+rank+`}`, 1)
}

// cfvReasonOf is the reason of the source_conflict of a field of a record, or "" when there is none.
func cfvReasonOf(probs []RecomputedProblem, key, field string) string {
	for _, p := range probs {
		if p.Kind == ProblemSourceConflict && p.Key == key && p.Field == field {
			return p.Reason
		}
	}
	return ""
}

// [REQ-774]
func TestCfvTheSentenceOfAValueThatLostSaysWhatDecidedItForEachOfTheReasons(t *testing.T) {
	if cfvRanked("1") == mappingJSON {
		t.Fatal("the mapping has no power state to rank")
	}
	cases := []struct {
		name               string
		ledger, monitor    int
		ledgerMap, monMap  string
		lines              func(feed int) []RecomputeLine
		key, field, ending string
	}{
		{"the rank of the attribute", 1, 2, mappingJSON, cfvRanked("-1"),
			func(feed int) []RecomputeLine {
				return []RecomputeLine{srkServer(7, feed, "SV1", 9, "on"), srkServer(8, feed, "SVB1", 1, "off")}
			},
			"SV1", "power_state", "; decided by the rank of the attribute (-1 before 0)"},
		{"the rank of the source", 1, 2, mappingJSON, mappingJSON,
			func(feed int) []RecomputeLine {
				return []RecomputeLine{srkServer(7, feed, "SV1", 1, "on"), srkServer(8, feed, "SVB1", 9, "off")}
			},
			"SVB1", "power_state", "; decided by the rank of the source (src_ledger of rank 1 before src_monitor of rank 2)"},
		{"the ids of sources of one rank", 3, 3, mappingJSON, mappingJSON,
			func(feed int) []RecomputeLine {
				return []RecomputeLine{srkServer(7, feed, "SV1", 1, "on"), srkServer(8, feed, "SVB1", 9, "off")}
			},
			"SVB1", "power_state", "; decided by the ids of the sources, whose ranks are the same (3): src_ledger before src_monitor; give the sources ranks to decide it"},
		{"the later record of one source", 1, 2, mappingJSON, mappingJSON,
			func(feed int) []RecomputeLine {
				return []RecomputeLine{srkServer(7, feed, "SV1", 1, "on"), srkServer(7, feed, "SV2", 4, "off")}
			},
			"SV1", "power_state", "; decided by the later record of the same source src_ledger"},
		{"the order within one source", 1, 2, mappingJSON, mappingJSON,
			func(feed int) []RecomputeLine {
				return []RecomputeLine{srkServer(7, feed, "SV2", 4, "on"), srkServer(7, feed, "SV1", 4, "off")}
			},
			"SV2", "power_state", "; decided by the order of the feeds, datasets and keys of the same source src_ledger (both records were opened at once)"},
	}
	for _, tc := range cases {
		plans := map[int64]*Plan{7: srkPlan(t, "src_ledger", tc.ledger, tc.ledgerMap), 8: srkPlan(t, "src_monitor", tc.monitor, tc.monMap)}
		c := srkComputer(t, plans)
		feed, typeNo := srkFeed(t, plans[7], "ds_servers")
		lines := tc.lines(feed)
		_, probs := srkMake(t, c, typeNo, lines...)
		reason := cfvReasonOf(probs, tc.key, tc.field)
		if !strings.HasSuffix(reason, tc.ending) {
			t.Errorf("%s: the reason of %s/%s is %q, which does not end with %q", tc.name, tc.key, tc.field, reason, tc.ending)
		}
		// the front of the sentence is as it was: the attribute, the object, the two values, the feeds and the record that won
		if !strings.HasPrefix(reason, "attribute power_state of the object ") || !strings.Contains(reason, " lost to ") || !strings.Contains(reason, "(dataset ds_servers, key ") {
			t.Errorf("%s: the front of the sentence changed: %q", tc.name, reason)
		}
		// the lines read in the other order say the same
		reversed := []RecomputeLine{lines[1], lines[0]}
		if _, again := srkMake(t, c, typeNo, reversed...); cfvReasonOf(again, tc.key, tc.field) != reason {
			t.Errorf("%s: the order of the lines changes the sentence: %q", tc.name, cfvReasonOf(again, tc.key, tc.field))
		}
	}
}

// cfvFields are the fields of the order of the values, in the order they are looked at, each with the step it is.
var cfvFields = []struct {
	step valueStep
	same func(a, b *valueLine) bool
}{
	{stepAttrRank, func(a, b *valueLine) bool { return a.rank == b.rank }},
	{stepPlace, func(a, b *valueLine) bool { return a.place == b.place }},
	{stepOpened, func(a, b *valueLine) bool { return a.openedSeq == b.openedSeq }},
	{stepFeed, func(a, b *valueLine) bool { return a.feed == b.feed }},
	{stepDataset, func(a, b *valueLine) bool { return a.datasetNo == b.datasetNo }},
	{stepKey, func(a, b *valueLine) bool { return a.key == b.key }},
	{stepColumn, func(a, b *valueLine) bool { return a.column == b.column }},
}

// [REQ-774]
func TestCfvTheStepThatDecidedIsTheFirstFieldOfTheOrderThatDiffersAndTheOrderReadsTheSameStep(t *testing.T) {
	lines := rcpLines()
	for _, a := range lines {
		for _, b := range lines {
			want := stepSame
			for _, f := range cfvFields {
				if !f.same(a, b) {
					want = f.step
					break
				}
			}
			step, before := valueOrder(a, b)
			if step != want {
				t.Fatalf("%+v and %+v differ first at %d, and valueOrder says %d", a, b, want, step)
			}
			if before != valueBefore(a, b) || (step == stepSame && before) {
				t.Fatalf("valueOrder and valueBefore disagree on %+v and %+v", a, b)
			}
		}
	}
	// the place of two sources is told by the rank of the sources, or by their ids when the ranks are the same
	a := &valueLine{place: 0, srcRank: 1, srcID: "src_b"}
	b := &valueLine{place: 1, srcRank: 2, srcID: "src_a"}
	c := &valueLine{place: 1, srcRank: 1, srcID: "src_c"}
	if decidedBy(a, b) != decidedSourceRank || decidedBy(a, c) != decidedSourceID {
		t.Errorf("the places: %s %s", decidedBy(a, b), decidedBy(a, c))
	}
}

// [REQ-774]
func TestCfvTheReportCountsTheAttributesTwoSourcesGaveAndTheOnesTheIdsOfTheSourcesDecided(t *testing.T) {
	type counts struct{ multi, byID int }
	run := func(ledger, monitor int, monMap string, lines func(feed int) []RecomputeLine) (counts, []RecomputedProblem) {
		t.Helper()
		plans := map[int64]*Plan{7: srkPlan(t, "src_ledger", ledger, mappingJSON), 8: srkPlan(t, "src_monitor", monitor, monMap)}
		c := srkComputer(t, plans)
		feed, typeNo := srkFeed(t, plans[7], "ds_servers")
		out, err := c.Make(RecomputePage{Last: true, Objects: []RecomputeObject{{ObjNo: 1, Ref: "obj-1", TypeNo: typeNo, Name: "old", Lines: lines(feed)}}})
		if err != nil || len(out.Objects) != 1 {
			t.Fatalf("the object is not made: %+v %v", out, err)
		}
		return counts{out.MultiSource, out.BySourceID}, out.Problems
	}
	// the servers mapping gives asset_id (the name), serial_no, manufacturer and power_state; two sources give all four
	both := func(power string) func(int) []RecomputeLine {
		return func(feed int) []RecomputeLine {
			return []RecomputeLine{srkServer(7, feed, "SV1", 1, "on"), srkServer(8, feed, "SV1", 9, power)}
		}
	}
	got, probs := run(0, 0, mappingJSON, both("on"))
	if got.multi == 0 || got.byID != got.multi || len(probs) != 0 {
		t.Errorf("two sources of one rank that say the same: %+v and the problems %+v", got, probs)
	}
	attrs := got.multi
	if got, _ := run(0, 1, mappingJSON, both("off")); got.multi != attrs || got.byID != 0 {
		t.Errorf("two sources of two ranks: %+v (the ranks decided, not the ids)", got)
	}
	// the rank of one attribute decides it; the ids decide the others
	if got, _ := run(0, 0, cfvRanked("-1"), both("off")); got.multi != attrs || got.byID != attrs-1 {
		t.Errorf("an attribute the rank of the attribute decided: %+v of %d", got, attrs)
	}
	// one source, two records: no attribute of two sources
	one := func(feed int) []RecomputeLine {
		return []RecomputeLine{srkServer(7, feed, "SV1", 1, "on"), srkServer(7, feed, "SV2", 2, "off")}
	}
	if got, _ := run(0, 0, mappingJSON, one); got != (counts{}) {
		t.Errorf("one source: %+v", got)
	}
}

// cfvTiesText is the ties as one text.
func cfvTiesText(ties []RankTie) string {
	var out []string
	for _, x := range ties {
		out = append(out, x.First+"<"+x.Second+"@"+x.Type+"."+x.Attribute)
	}
	return strings.Join(out, " ")
}

// [REQ-775]
func TestCfvTheTiesOfTheRanksAreThePairsOfSourcesThatGiveAnAttributeWithTheSameRanksInTheOrderOfTheIds(t *testing.T) {
	tie := RankTies([]*Plan{srkPlan(t, "src_monitor", 0, mappingJSON), srkPlan(t, "src_ledger", 0, mappingJSON)})
	if len(tie) == 0 {
		t.Fatal("two sources of one rank that give the same attributes have no tie")
	}
	for i, x := range tie {
		if x.First != "src_ledger" || x.Second != "src_monitor" || x.SourceRank != 0 || x.AttrRank != 0 {
			t.Errorf("a tie: %+v", x)
		}
		if i > 0 && (tie[i-1].Type > x.Type || (tie[i-1].Type == x.Type && tie[i-1].Attribute >= x.Attribute)) {
			t.Errorf("the ties are not in the order of the type and the attribute: %s", cfvTiesText(tie))
		}
	}
	if !strings.Contains(cfvTiesText(tie), "src_ledger<src_monitor@PhysicalServer.power_state") {
		t.Errorf("the ties: %s", cfvTiesText(tie))
	}
	// another rank of the source, or of the attribute, is no tie of it
	if got := RankTies([]*Plan{srkPlan(t, "src_ledger", 0, mappingJSON), srkPlan(t, "src_monitor", 1, mappingJSON)}); len(got) != 0 {
		t.Errorf("sources of two ranks: %s", cfvTiesText(got))
	}
	ranked := RankTies([]*Plan{srkPlan(t, "src_ledger", 0, mappingJSON), srkPlan(t, "src_monitor", 0, cfvRanked("1"))})
	if strings.Contains(cfvTiesText(ranked), ".power_state") || len(ranked) != len(tie)-1 {
		t.Errorf("an attribute of two ranks: %s", cfvTiesText(ranked))
	}
	// the feeds of one source are no tie, and one plan has none
	if got := RankTies([]*Plan{srkPlan(t, "src_ledger", 0, mappingJSON)}); len(got) != 0 {
		t.Errorf("one source: %s", cfvTiesText(got))
	}
	// the same plans in any order give the same list; a nil plan gives nothing
	pa, pb, pc := srkPlan(t, "src_a", 0, mappingJSON), srkPlan(t, "src_b", 0, mappingJSON), srkPlan(t, "src_c", 0, mappingJSON)
	want := cfvTiesText(RankTies([]*Plan{pc, pa, pb, nil}))
	for _, order := range [][]*Plan{{pa, pb, pc}, {pa, pc, pb}, {pb, pa, pc}, {pb, pc, pa}, {pc, pb, pa}, {nil, pc, pa, pb}} {
		if got := cfvTiesText(RankTies(order)); got != want {
			t.Fatalf("the order of the plans changes the ties:\n%s\n%s", got, want)
		}
	}
	if !strings.HasPrefix(want, "src_a<src_b@") || !strings.Contains(want, "src_b<src_c@") || !strings.Contains(want, "src_a<src_c@") {
		t.Errorf("three sources of one rank: %s", want)
	}
}
