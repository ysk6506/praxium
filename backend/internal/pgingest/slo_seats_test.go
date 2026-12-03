package pgingest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The check of the cardinality of two sources, made in SQL (ADR-0160): the first source (the fixture's, src_rcl_a, rank 0) and a second
// one put to the KG (src_rcl_b, rank 1). The place of a link the run staged is read from the record the computation of the links chose for
// it (calc_linkwin), and the place of a link of the KG the run does not touch from the records the run does not read that stand under it
// (record_ref, the From side). Every helper here starts with slo.

// sloSide is a source of the world: its number and the dataset its records are of.
type sloSide struct {
	src int64
	ds  int64
}

// sloKG is the fixture with the second source put to the KG, and the run's order of the sources: both, or the first alone.
type sloKG struct {
	f    *isoFix
	a, b sloSide
}

func sloNew(t *testing.T, both bool) *sloKG {
	t.Helper()
	f := isoNewFix(t)
	planB := pgiPlan(t, lkoRanked(rclSourceB, 1), rclMappingB)
	refB := f.s.e.attach(t, f.s.kg, planB)
	plans := map[int64]*ingest.Plan{f.s.ref.SrcNo: f.s.plan}
	if both {
		plans[refB.SrcNo] = planB
	}
	defs, err := json.Marshal(ingest.RecomputeLinkDefsOf(plans))
	if err != nil {
		t.Fatal(err)
	}
	f.s.e.exec(t, `UPDATE sync_run SET counts = jsonb_set(counts, '{recompute_links,defs}', $2::jsonb) WHERE run_no = $1`, f.l.No, string(defs))
	return &sloKG{f: f, a: sloSide{f.s.ref.SrcNo, f.s.rdfNo("ds_sv")}, b: sloSide{refB.SrcNo, refB.Datasets["ds_mt"]}}
}

// sloRecord puts a record of the run of a source and gives its rid.
func (k *sloKG) sloRecord(t *testing.T, by sloSide, key string) int64 {
	t.Helper()
	return int64(k.f.s.e.count(t, k.f.isoQ(`INSERT INTO {k}.calc_record (src_no, dataset_no, key, fields, raw_hash, decl_rev, opened_seq, fate, why)
		SELECT $1, $2, $3, ARRAY[$3], '\x00', d.decl_rev, 1, 0, $4 FROM source_dataset d WHERE d.dataset_no = $2 RETURNING rid`), by.src, by.ds, key, pgschema.CalcWhyChanged))
}

// sloLink puts a link: staged by the record key of a source (the record the computation of the links chose), and in the KG.
func (k *sloKG) sloLink(t *testing.T, ref string, typ int, src, dst string, by sloSide, key string, staged, kg bool) {
	t.Helper()
	f := k.f
	no := int64(1000 + len(f.no))
	f.no[ref] = no
	if staged {
		f.s.e.exec(t, f.isoQ(`INSERT INTO {k}.stage_link (link_no, ref, def_no, type_no, src, dst, grade, basis, content_hash, row_hash) VALUES ($1, $2, 0, $3, $4, $5, 'fact', 'declared', '\x00', '\x00')`),
			no, ref, typ, f.no[src], f.no[dst])
		rid := k.sloRecord(t, by, key)
		f.s.e.exec(t, f.isoQ(`INSERT INTO {k}.calc_linkwin (ref, rid, def_no, src_no, dataset_no, key, held, sig, shown, link_name, def_id, dataset_id, link_no)
			VALUES ($1, $2, 0, $3, $4, $5, false, '', '{}', 'MOUNTED_IN', 'l_mounted', 'ds_sv', $6)`), ref, rid, by.src, by.ds, key, no)
		f.s.e.exec(t, f.isoQ(`INSERT INTO {k}.calc_ref (rid, role, def_no, sub, lookup_hash, target_no, state, retirable) VALUES ($1, $2, 0, 0, '\x01', $3, $4, false)`),
			rid, pgschema.RefRoleLinkFrom, no, pgschema.RefResolved)
	}
	if kg {
		f.s.e.exec(t, f.isoQ(`INSERT INTO {k}.link (link_no, ref, type_no, src, dst, grade, basis, content_hash, row_hash, seq_from) VALUES ($1, $2, $3, $4, $5, 'fact', 'declared', '\x00', '\x00', 1)`),
			no, ref, typ, f.no[src], f.no[dst])
	}
}

// sloStands says the KG's link was made by the record key of a source, which the run does not read.
func (k *sloKG) sloStands(t *testing.T, ref string, by sloSide, key string) {
	t.Helper()
	k.f.s.e.exec(t, k.f.isoQ(`INSERT INTO {k}.record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state, retirable) VALUES ($1, $2, $3, $4, 0, 0, '\x01', $5, $6, false)`),
		by.src, by.ds, key, pgschema.RefRoleLinkFrom, k.f.no[ref], pgschema.RefResolved)
}

// sloWorld puts the cases, in the order given or the reverse one (the numbers of the objects and the links are given in that order).
func sloWorld(t *testing.T, reverse bool) *sloKG {
	t.Helper()
	k := sloNew(t, true)
	m := k.f.m
	objs := []struct {
		ref, where string
		typ        int
	}{
		{"s1", "both", m.server}, {"s2", "both", m.server}, {"s3", "both", m.server}, {"s4", "both", m.server}, {"s5", "both", m.server},
		{"s6", "both", m.server}, {"s7", "both", m.server}, {"s8", "both", m.server}, {"r1", "kg", m.rack}, {"r2", "kg", m.rack},
		{"h1", "both", m.host}, {"h2", "both", m.host},
	}
	type link struct {
		ref, src, dst, key string
		typ                int
		byB, staged, kg    bool
	}
	links := []link{
		// two new links: the first source's, though the other's id is smaller
		{"l-10", "s1", "r2", "kb10", m.mounted, true, true, false}, {"l-11", "s1", "r1", "k11", m.mounted, false, true, false},
		// a link of the KG of the second source the run does not touch holds the place against the first source's new link
		{"l-20", "s2", "r1", "", m.mounted, true, false, true}, {"l-21", "s2", "r2", "k21", m.mounted, false, true, false},
		// a link of the KG of the first source the run does not touch is first in the order against the second source's new link
		{"l-30", "s3", "r1", "", m.mounted, false, false, true}, {"l-31", "s3", "r2", "kb31", m.mounted, true, true, false},
		// a link of the KG of the second source that the run staged again goes for the first source's new link
		{"l-40", "s4", "r1", "kb40", m.mounted, true, true, true}, {"l-41", "s4", "r2", "k41", m.mounted, false, true, false},
		// a link of the KG the records of both sources stand under: the first source's place
		{"l-50", "s5", "r1", "", m.mounted, false, false, true}, {"l-51", "s5", "r2", "kb51", m.mounted, true, true, false},
		// a link of the KG no ingestion made
		{"l-60", "s6", "r1", "", m.mounted, false, false, true}, {"l-61", "s6", "r2", "k61", m.mounted, false, true, false},
		// one to one: the first source's host on s8 is in the middle of the second source's two, which both lose
		{"r-1", "h1", "s7", "kbr1", m.runsOn, true, true, false}, {"r-2", "h1", "s8", "kr2", m.runsOn, false, true, false},
		{"r-3", "h2", "s8", "kbr3", m.runsOn, true, true, false},
	}
	if reverse {
		for i, j := 0, len(objs)-1; i < j; i, j = i+1, j-1 {
			objs[i], objs[j] = objs[j], objs[i]
		}
		for i, j := 0, len(links)-1; i < j; i, j = i+1, j-1 {
			links[i], links[j] = links[j], links[i]
		}
	}
	for _, o := range objs {
		k.f.isoObj(t, o.ref, o.typ, o.where)
	}
	for _, l := range links {
		by := k.a
		if l.byB {
			by = k.b
		}
		k.sloLink(t, l.ref, l.typ, l.src, l.dst, by, l.key, l.staged, l.kg)
	}
	k.sloStands(t, "l-20", k.b, "kb20")
	k.sloStands(t, "l-30", k.a, "k30")
	k.sloStands(t, "l-50", k.b, "kb50")
	k.sloStands(t, "l-50", k.a, "k50")
	return k
}

// sloReasons is what decided for the links that lost, by the key of the record: key: the words after the reason of the old flow.
func sloReasons(f *isoFix, t *testing.T) []string {
	t.Helper()
	return expList(f.s.e, t, f.isoQ(`SELECT c.key || ': ' || split_part(p.reason, '(the object already has such a link from another row); ', 2) FROM {k}.calc_problem p
		JOIN {k}.calc_record c ON c.rid = p.rid WHERE p.kind = 'cardinality' ORDER BY 1`))
}

// [REQ-778]
func TestSloTheCheckReadsTheSourceOfALinkOfTheRunFromItsRecordAndOfALinkOfTheKGFromTheRecordsUnderItAndGoesThroughTheirOrder(t *testing.T) {
	k := sloWorld(t, false)
	counts := k.f.isoRun(t, 0)
	if got := strings.Join(isoTaken(k.f.s, t), " "); got != "3/5/l-10 3/5/l-21 3/5/l-31 3/5/l-40 3/5/l-51 3/5/l-61 3/5/r-1 3/5/r-3" {
		t.Errorf("taken out: %s", got)
	}
	first := "its source src_rcl_a comes first in the order of the sources (its rank 0 is before the rank 1 of src_rcl_b)"
	want := []string{
		"k21: the link from s2 to r1 keeps the place, as the KG has it and the run did not read the record of src_rcl_b that made it",
		"k61: the link from s6 to r1 keeps the place, as the KG has it and no ingestion made it",
		"kb10: the link from s1 to r1 keeps the place, as " + first,
		"kb31: the link from s3 to r1 keeps the place, as " + first,
		"kb40: the link from s4 to r2 keeps the place, as " + first,
		"kb51: the link from s5 to r1 keeps the place, as " + first,
		"kbr1: the link from h1 to s8 keeps the place, as " + first,
		"kbr3: the link from h1 to s8 keeps the place, as " + first,
	}
	if got := sloReasons(k.f, t); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("what decided:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := strings.Join(isoProblems(k.f.s, t), " "); got != "cardinality/ds_mt/kb10 cardinality/ds_mt/kb31 cardinality/ds_mt/kb40 cardinality/ds_mt/kb51 "+
		"cardinality/ds_mt/kbr1 cardinality/ds_mt/kbr3 cardinality/ds_sv/k21 cardinality/ds_sv/k61" {
		t.Errorf("the problems: %s", got)
	}
	if counts.Cardinality != 8 || counts.Problems != 8 {
		t.Errorf("the counts: %+v", counts)
	}
	if broken := isoBroken(k.f.s, t, k.f.m.mounted); len(broken) != 0 {
		t.Errorf("after the step: %v", broken)
	}
	// the order the check went through: the first source's links, then the second's, the links the KG has first in each
	if got := strings.Join(expList(k.f.s.e, t, k.f.isoQ(`SELECT place || '/' || fresh || '/' || ref FROM {k}.calc_seatlink ORDER BY place, fresh, ref`)), " "); got !=
		"0/true/l-11 0/true/l-21 0/true/l-41 0/true/l-61 0/true/r-2 1/false/l-40 1/true/l-10 1/true/l-31 1/true/l-51 1/true/r-1 1/true/r-3" {
		t.Errorf("the order of the check: %s", got)
	}
	// the pages and the numbers of the links hang on nothing of the outcome
	if got := isoSame(t, func(t *testing.T, reverse bool) *isoFix { return sloWorld(t, reverse).f }, []int{1, 0}); got == "" {
		t.Fatal("nothing was compared")
	}
}

// [REQ-778]
func TestSloAServerThatTakesTheRunOverBetweenThePagesOfTheCheckOfTwoSourcesEndsWhereOneThatDidNotStopEnds(t *testing.T) {
	isoResume(t, func(t *testing.T) *isoFix { return sloWorld(t, false).f }, 2)
}

// [REQ-778]
func TestSloARecordOfASourceTheOrderOfTheRunDoesNotHaveStopsTheStepWithAnInternalErrorAndChangesNothing(t *testing.T) {
	run := func(k *sloKG) error {
		_, err := ingest.RunIsolate(k.f.s.e.ctx, k.f.s.e.st, k.f.l, ingest.IsolateStart{Cards: ingest.ExpandCards(k.f.m.reg)}, ingest.NewIsolationMaker(k.f.m.reg))
		return err
	}
	world := func(t *testing.T) *sloKG {
		k := sloNew(t, false) // the run's order has the first source alone
		m := k.f.m
		for _, o := range []string{"s1", "s2"} {
			k.f.isoObj(t, o, m.server, "both")
		}
		k.f.isoObj(t, "r1", m.rack, "kg")
		k.f.isoObj(t, "r2", m.rack, "kg")
		return k
	}
	// a link the run staged by a record of the second source
	k := world(t)
	k.sloLink(t, "l-10", k.f.m.mounted, "s1", "r1", k.b, "kb10", true, false)
	if err := run(k); kernel.CodeOf(err) != kernel.CodeInternal || !strings.Contains(err.Error(), fmt.Sprintf("the source %d", k.b.src)) {
		t.Errorf("a link of the run of a source the order does not have: %v", err)
	}
	if n := k.f.s.e.count(t, k.f.isoQ(`SELECT count(*) FROM {k}.calc_seatlink`)); n != 0 {
		t.Errorf("the refused page wrote %d rows of the order", n)
	}
	// a link of the KG the run does not touch, of a record of the second source, at the place of a link of the run
	k = world(t)
	k.sloLink(t, "l-20", k.f.m.mounted, "s2", "r1", k.a, "", false, true)
	k.sloStands(t, "l-20", k.b, "kb20")
	k.sloLink(t, "l-21", k.f.m.mounted, "s2", "r2", k.a, "k21", true, false)
	if err := run(k); kernel.CodeOf(err) != kernel.CodeInternal || !strings.Contains(err.Error(), fmt.Sprintf("the source %d", k.b.src)) {
		t.Errorf("a link of the KG of a source the order does not have: %v", err)
	}
	if n := k.f.s.e.count(t, k.f.isoQ(`SELECT count(*) FROM {k}.calc_isolated`)); n != 0 {
		t.Errorf("the refused page took %d links out", n)
	}
	// a step whose place has no order (one a program before this one began) is refused before it reads a page
	k = world(t)
	if err := k.f.s.e.st.BeginIsolate(k.f.s.e.ctx, k.f.l, ingest.IsolateStart{Cards: ingest.ExpandCards(k.f.m.reg)}); err != nil {
		t.Fatal(err)
	}
	k.f.s.e.exec(t, `UPDATE sync_run SET counts = counts #- '{isolate,order}' WHERE run_no = $1`, k.f.l.No)
	if _, err := k.f.s.e.st.IsolatePage(k.f.s.e.ctx, k.f.l); kernel.CodeOf(err) != kernel.CodeInternal {
		t.Errorf("a step that began with no order of the sources: %v", err)
	}
}
