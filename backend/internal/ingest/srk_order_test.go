package ingest

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The order of the sources of a KG and what the computation of the objects chooses by it (ADR-0148 decisions 2, 3 and 4, ADR-0150). Every
// helper and type here starts with srk, so that none meets a name of another test file of this folder; they declare no method.

// srkPlan is the plan of the ledger source of the fixtures under another id and rank, with the mapping given.
func srkPlan(t *testing.T, id string, rank int, mapping string) *Plan {
	t.Helper()
	return sxScalePlan(t, strings.Replace(sourceJSON, `"id":"src_ledger"`, fmt.Sprintf(`"id":%q,"rank":%d`, id, rank), 1), mapping)
}

// srkComputer is the computer of the objects of the plans.
func srkComputer(t *testing.T, plans map[int64]*Plan) *ObjectComputer {
	t.Helper()
	var schemes map[string]int
	for _, p := range plans {
		schemes = p.SchemeNumbers()
	}
	return NewObjectComputer(plans, graph.NewContentHasher(sxRegistry(t), graph.NewTestKeyProvider("srk"), graph.KGID{}), RecomputeStart{Seen: rcpSeenAt, Schemes: schemes})
}

// srkFeed is the feed of a plan that reads the dataset, and the number of its type.
func srkFeed(t *testing.T, plan *Plan, dataset string) (int, int) {
	t.Helper()
	for _, fp := range plan.feeds {
		if fp.feed.Dataset == dataset {
			return fp.index, fp.typ.TypeNo
		}
	}
	t.Fatalf("the plan has no feed of %s", dataset)
	return 0, 0
}

// srkServer is a line of a server of a source: the cells are the asset id (its key and name), the serial, the manufacturer, the rack and the
// power state, and one serial and manufacturer is one server whatever the source.
func srkServer(src int64, feed int, key string, seq int64, power string) RecomputeLine {
	return RecomputeLine{Rid: seq, SrcNo: src, DatasetNo: src * 10, Dataset: "ds_servers", Key: key, Fields: []string{key, "sn1", "Zorvane", "RK1", power}, OpenedSeq: seq, Feed: feed}
}

// srkMake makes the one object the lines stand under.
func srkMake(t *testing.T, c *ObjectComputer, typeNo int, lines ...RecomputeLine) (RecomputedObject, []RecomputedProblem) {
	t.Helper()
	out, err := c.Make(RecomputePage{Last: true, Objects: []RecomputeObject{{ObjNo: 1, Ref: "obj-1", TypeNo: typeNo, Name: "old", Lines: lines}}})
	if err != nil || len(out.Objects) != 1 {
		t.Fatalf("the object is not made: %+v %v", out, err)
	}
	return out.Objects[0], out.Problems
}

// srkLosers is the keys and fields of the source_conflict problems, as "key/field", sorted.
func srkLosers(probs []RecomputedProblem) string {
	var out []string
	for _, p := range probs {
		if p.Kind == ProblemSourceConflict {
			out = append(out, p.Key+"/"+p.Field)
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// [REQ-766]
func TestSrkTheOrderOfTheSourcesIsTheRankAndThenTheIdAndNeverTheNumberOfTheSource(t *testing.T) {
	plans := map[int64]*Plan{
		3: srkPlan(t, "src_c", 0, mappingJSON),
		5: srkPlan(t, "src_a", 2, mappingJSON),
		8: srkPlan(t, "src_b", 0, mappingJSON),
		9: srkPlan(t, "src_ab", 2, mappingJSON),
	}
	byID := func(places map[int64]int, ps map[int64]*Plan) string {
		ids := make([]string, len(places))
		for no, at := range places {
			ids[at] = ps[no].Source.ID
		}
		return strings.Join(ids, " ")
	}
	const want = "src_b src_c src_a src_ab"
	if got := byID(sourcePlaces(plans), plans); got != want {
		t.Fatalf("the order of the sources is %s, not %s", got, want)
	}
	// the same definitions put to the KG in another order: other numbers, the same order
	swapped := map[int64]*Plan{1: plans[9], 2: plans[8], 4: plans[5], 6: plans[3]}
	if got := byID(sourcePlaces(swapped), swapped); got != want {
		t.Errorf("the order of the sources put to the KG in another order is %s", got)
	}
	b, err := NewPlanBundle(plans)
	if err != nil {
		t.Fatal(err)
	}
	places := b.SourcePlaces()
	if byID(places, plans) != want || len(places) != 4 {
		t.Errorf("the bundle orders the sources %v", places)
	}
	places[3] = 99
	if b.SourcePlaces()[3] == 99 {
		t.Error("the order of the bundle is not a copy")
	}
	// plans no bundle has (none, or two of one id) still give every source a place of its own: the number decides between them
	odd := sourcePlaces(map[int64]*Plan{4: plans[5], 2: plans[5], 7: nil})
	if odd[7] != 0 || odd[2] != 1 || odd[4] != 2 {
		t.Errorf("the places of plans that are not a bundle's: %v", odd)
	}
}

// [REQ-767] [REQ-766]
func TestSrkTheValueOfTheSourceFirstInOrderWinsOverARecordOfAnotherSourceOpenedLaterWhateverTheNumbers(t *testing.T) {
	for _, nos := range [][2]int64{{7, 8}, {8, 7}} {
		first, second := nos[0], nos[1]
		plans := map[int64]*Plan{first: srkPlan(t, "src_ledger", 1, mappingJSON), second: srkPlan(t, "src_monitor", 2, mappingJSON)}
		c := srkComputer(t, plans)
		feed, typeNo := srkFeed(t, plans[first], "ds_servers")
		a := srkServer(first, feed, "SV1", 1, "on")
		b := srkServer(second, feed, "SVB1", 9, "off") // changed after the ledger's record: the later record, of the source that is second
		obj, probs := srkMake(t, c, typeNo, a, b)
		if obj.Name != "SV1" || srkLosers(probs) != "SVB1/asset_id SVB1/power_state" {
			t.Errorf("sources %v: the object is %q and the values that lost are %q", nos, obj.Name, srkLosers(probs))
		}
		for _, p := range probs {
			if p.SrcNo != second {
				t.Errorf("sources %v: a problem of the source that won: %+v", nos, p)
			}
		}
		// every order of the lines makes the same row
		again, _ := srkMake(t, c, typeNo, b, a)
		if again.RowHash != obj.RowHash || again.ContentHash != obj.ContentHash {
			t.Errorf("sources %v: the order of the lines changes the object", nos)
		}
		// the record of the first source is closed: the other's value wins and the object stands
		if alone, _ := srkMake(t, c, typeNo, b); alone.Name != "SVB1" {
			t.Errorf("sources %v: with the first source's record closed the object is %q", nos, alone.Name)
		}
	}
}

// [REQ-766] [REQ-767]
func TestSrkSourcesOfOneRankAreOrderedByTheirIdsAndTheNumbersDoNotMatter(t *testing.T) {
	var names []string
	for _, nos := range [][2]int64{{7, 8}, {8, 7}} {
		plans := map[int64]*Plan{nos[0]: srkPlan(t, "src_monitor", 0, mappingJSON), nos[1]: srkPlan(t, "src_ledger", 0, mappingJSON)}
		c := srkComputer(t, plans)
		feed, typeNo := srkFeed(t, plans[nos[0]], "ds_servers")
		obj, probs := srkMake(t, c, typeNo, srkServer(nos[0], feed, "SVM1", 9, "off"), srkServer(nos[1], feed, "SVL1", 1, "on"))
		names = append(names, obj.Name+" "+srkLosers(probs))
	}
	if names[0] != "SVL1 SVM1/asset_id SVM1/power_state" || names[1] != names[0] {
		t.Errorf("sources of one rank chose %v (src_ledger is before src_monitor by its id)", names)
	}
}

// [REQ-767] [REQ-765]
func TestSrkTheRankOfAnAttributeComesBeforeTheOrderOfTheSourcesAndMayBeBelowZero(t *testing.T) {
	power := `{"attribute":"power_state","column":"power_state"}`
	monitorFirst := strings.Replace(mappingJSON, power, `{"attribute":"power_state","column":"power_state","rank":-1}`, 1)
	ledgerLater := strings.Replace(mappingJSON, power, `{"attribute":"power_state","column":"power_state","rank":1}`, 1)
	if monitorFirst == mappingJSON || ledgerLater == mappingJSON {
		t.Fatal("the mapping has no power state to rank")
	}
	if _, err := ParseMapping(strings.NewReader(monitorFirst)); err != nil {
		t.Fatalf("a rank of an attribute below 0 is refused: %v", err)
	}
	for name, maps := range map[string][2]string{"the monitor writes -1": {mappingJSON, monitorFirst}, "the ledger writes 1": {ledgerLater, mappingJSON}} {
		plans := map[int64]*Plan{7: srkPlan(t, "src_ledger", 1, maps[0]), 8: srkPlan(t, "src_monitor", 2, maps[1])}
		c := srkComputer(t, plans)
		feed, typeNo := srkFeed(t, plans[7], "ds_servers")
		obj, probs := srkMake(t, c, typeNo, srkServer(7, feed, "SV1", 9, "on"), srkServer(8, feed, "SVB1", 1, "off"))
		// the name is the ledger's (the order of the sources), the power state the monitor's (the rank of the attribute)
		if obj.Name != "SV1" || srkLosers(probs) != "SV1/power_state SVB1/asset_id" {
			t.Errorf("%s: the object is %q and the values that lost are %q", name, obj.Name, srkLosers(probs))
		}
	}
}

// [REQ-767]
func TestSrkWithinOneSourceTheRecordOpenedLastStillWinsAndARecordOfASourceLaterInOrderDoesNot(t *testing.T) {
	plans := map[int64]*Plan{7: srkPlan(t, "src_ledger", 1, mappingJSON), 8: srkPlan(t, "src_monitor", 2, mappingJSON)}
	c := srkComputer(t, plans)
	feed, typeNo := srkFeed(t, plans[7], "ds_servers")
	old, later := srkServer(7, feed, "SV1", 1, "on"), srkServer(7, feed, "SV2", 2, "on")
	obj, probs := srkMake(t, c, typeNo, old, srkServer(8, feed, "SVB1", 9, "off"), later)
	if obj.Name != "SV2" || srkLosers(probs) != "SV1/asset_id SVB1/asset_id SVB1/power_state" {
		t.Errorf("the object is %q and the values that lost are %q", obj.Name, srkLosers(probs))
	}
}

// srkClaimOf is the claim a line makes of its first identifier, as the line itself gives it.
func srkClaimOf(t *testing.T, c *ObjectComputer, ln RecomputeLine) RecomputeClaim {
	t.Helper()
	r, ok := c.readLine(&ln)
	if !ok {
		t.Fatal("the line cannot be read")
	}
	formed, _ := r.pr.formAll(r.pf, r.row)
	var sp StagePage
	if err := r.pr.claims(&sp, 0, r.pf, formed, rowView{row: r.row}); err != nil || len(sp.Claims) == 0 {
		t.Fatalf("the line makes no claim: %v", err)
	}
	return RecomputeClaim{Scheme: c.schemes[sp.Claims[0].Scheme], Hash: sp.Claims[0].ValueHash}
}

// [REQ-768] [REQ-766]
func TestSrkTheIdentifierOfAnObjectIsTheOneOfTheSourceFirstInOrderAndNotOfTheRecordOpenedLast(t *testing.T) {
	for _, nos := range [][2]int64{{7, 8}, {8, 7}} {
		first, second := nos[0], nos[1]
		plans := map[int64]*Plan{first: srkPlan(t, "src_ledger", 1, mappingJSON), second: srkPlan(t, "src_monitor", 2, mappingJSON)}
		c := srkComputer(t, plans)
		feed, typeNo := srkFeed(t, plans[first], "ds_vms")
		vm := func(src int64, key, uuid string, seq int64) RecomputeLine {
			return RecomputeLine{Rid: seq, SrcNo: src, DatasetNo: src * 10, Dataset: "ds_vms", Key: key, Fields: []string{uuid, "vm-" + key, "2"}, OpenedSeq: seq, Feed: feed}
		}
		a, b := vm(first, "a", "u-ledger", 1), vm(second, "b", "u-monitor", 9)
		a.Won, b.Won = []RecomputeClaim{srkClaimOf(t, c, a)}, []RecomputeClaim{srkClaimOf(t, c, b)}
		for _, lines := range [][]RecomputeLine{{a, b}, {b, a}} {
			obj, _ := srkMake(t, c, typeNo, lines...)
			if len(obj.Idents) != 1 || obj.Idents[0].Value != "u-ledger" {
				t.Errorf("sources %v: the identifiers are %+v", nos, obj.Idents)
			}
		}
	}
}
