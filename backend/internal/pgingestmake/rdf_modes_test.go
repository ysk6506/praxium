package pgingestmake

import (
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"reflect"
	"testing"
)

// rdfSeedModes keeps and receives rows in three datasets that the comparison counts differently: one that was read as what was seen,
// one that was left out whole, and one that was read whole and never retires what is gone.
func rdfSeedModes(t *testing.T, s *pgingestrig.RdfSetup) {
	t.Helper()
	const (
		places, servers, vms = "ds_places", "ds_servers", "ds_vms"
	)
	old := pgingestrig.RdfT0
	s.RdfPutRaw(t,
		pgingestrig.RdfRaw{Dataset: places, Key: "s1", Content: "a", Fate: pgschema.FateUsed}, pgingestrig.RdfRaw{Dataset: places, Key: "s2", Content: "a", Fate: pgschema.FateUsed}, pgingestrig.RdfRaw{Dataset: places, Key: "s3", Content: "a", Fate: pgschema.FateUsed},
		pgingestrig.RdfRaw{Dataset: places, Key: "s4", Content: "a", Fate: pgschema.FateFiltered}, pgingestrig.RdfRaw{Dataset: places, Key: "s5", Content: "a", Fate: pgschema.FateUsed},
		pgingestrig.RdfRaw{Dataset: servers, Key: "x1", Content: "a", Fate: pgschema.FateUsed},
		pgingestrig.RdfRaw{Dataset: vms, Key: "v1", Content: "a", Fate: pgschema.FateUsed}, pgingestrig.RdfRaw{Dataset: vms, Key: "v2", Content: "a", Fate: pgschema.FateUsed}, pgingestrig.RdfRaw{Dataset: vms, Key: "v3", Content: "a", Fate: pgschema.FateUsed},
		pgingestrig.RdfRaw{Dataset: vms, Key: "v4", Content: "a", Fate: pgschema.FateFiltered},
	)
	s.RdfPutWaits(t,
		pgingestrig.RdfWaitRow{Dataset: places, Key: "s2", Kind: pgschema.WaitUnseen, Runs: 2, First: old, Expired: false},
		pgingestrig.RdfWaitRow{Dataset: places, Key: "s3", Kind: pgschema.WaitFiltered, Runs: 4, First: old, Expired: false},
		pgingestrig.RdfWaitRow{Dataset: places, Key: "s4", Kind: pgschema.WaitFiltered, Runs: 2, First: old, Expired: false},
		pgingestrig.RdfWaitRow{Dataset: servers, Key: "x1", Kind: pgschema.WaitUnseen, Runs: 1, First: old, Expired: false},
		pgingestrig.RdfWaitRow{Dataset: vms, Key: "v2", Kind: pgschema.WaitUnseen, Runs: 2, First: old, Expired: false},
		pgingestrig.RdfWaitRow{Dataset: vms, Key: "v3", Kind: pgschema.WaitFiltered, Runs: 2, First: old, Expired: false},
		pgingestrig.RdfWaitRow{Dataset: vms, Key: "v4", Kind: pgschema.WaitFiltered, Runs: 5, First: old, Expired: false},
	)
	s.RdfPutStage(t,
		pgingestrig.RdfStaged{Dataset: places, Page: 0, Row: 0, Key: "s1", Content: "a", Kind: pgschema.ReceiveSame, Filtered: false}, pgingestrig.RdfStaged{Dataset: places, Page: 0, Row: 1, Key: "s4", Content: "a", Kind: pgschema.ReceiveSame, Filtered: true},
		pgingestrig.RdfStaged{Dataset: places, Page: 0, Row: 2, Key: "s5", Content: "b", Kind: pgschema.ReceiveChanged, Filtered: false}, pgingestrig.RdfStaged{Dataset: places, Page: 0, Row: 3, Key: "s6", Content: "a", Kind: pgschema.ReceiveNew, Filtered: false},
		pgingestrig.RdfStaged{Dataset: servers, Page: 0, Row: 0, Key: "x1", Content: "b", Kind: pgschema.ReceiveChanged, Filtered: false}, pgingestrig.RdfStaged{Dataset: servers, Page: 0, Row: 1, Key: "x2", Content: "a", Kind: pgschema.ReceiveNew, Filtered: false},
		pgingestrig.RdfStaged{Dataset: vms, Page: 0, Row: 0, Key: "v4", Content: "a", Kind: pgschema.ReceiveSame, Filtered: true},
	)
}

// [REQ-781] [REQ-646]
func TestRdfADatasetReadAsWhatWasSeenCountsNoAbsenceAndADatasetLeftOutWholeCountsNothingAndADatasetThatNeverRetiresWaitsForNothingAndNoFilteredKeyIsWaitedFor(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	rdfSeedModes(t, s)
	l := s.RdfComputing(t, "server-a", map[string]ingest.Coverage{"ds_places": ingest.CoverageSeenOnly, "ds_servers": ingest.CoverageIncomplete, "ds_vms": ingest.CoverageComplete})
	rep := s.RdfRun(t, l, s.RdfStart(rdfNow, 0, "ds_vms"))
	recs := s.RdfRecords(t)
	got := map[string]int16{}
	for _, r := range recs {
		got[r.Dataset+"/"+r.Key] = r.Why
	}
	want := map[string]int16{
		"ds_places/s5": pgschema.CalcWhyChanged, "ds_places/s6": pgschema.CalcWhyNew,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the records: %v, want %v", got, want)
	}
	waits := s.RdfCalcWaits(t)
	type w struct {
		dataset, key string
		kind         int16
		runs         int
		expired      bool
	}
	var seen []w
	for _, x := range waits {
		seen = append(seen, w{x.Dataset, x.Key, x.Kind, x.Runs, x.Expired})
	}
	wantWaits := []w{
		{"ds_places", "s2", pgschema.WaitUnseen, 2, false},  // not shown, and a read of what is seen does not count it
		{"ds_servers", "x1", pgschema.WaitUnseen, 1, false}, // the dataset was left out whole
		{"ds_vms", "v2", pgschema.WaitUnseen, 2, false},     // the dataset never retires: what was there stays and nothing is added
		// the filtered waits of the seed (s3, s4, v3, v4) are the ones an earlier program wrote: a filtered key is waited for no more (ADR-0170)
	}
	if !reflect.DeepEqual(seen, wantWaits) {
		t.Errorf("the waits:\n got %v\nwant %v", seen, wantWaits)
	}
	by := map[string]ingest.RawDiffCounts{}
	for _, c := range rep.Counts {
		by[c.Dataset] = c
	}
	if c := by["ds_places"]; c.Added != 1 || c.Modified != 1 || c.Unchanged != 2 || c.Deleted != 0 || c.Unseen != 0 || c.Released != 0 {
		t.Errorf("a dataset read as what was seen: %+v", c)
	}
	if c := by["ds_servers"]; c != (ingest.RawDiffCounts{Dataset: "ds_servers"}) {
		t.Errorf("a dataset that is left out whole has no counts: %+v", c)
	}
	if rep.Datasets[0].Coverage != ingest.CoverageSeenOnly || rep.Datasets[1].Coverage != ingest.CoverageIncomplete || !rep.Datasets[0].Retire || rep.Datasets[2].Retire {
		t.Errorf("%+v", rep.Datasets)
	}
}

// [REQ-781] [REQ-646]
func TestRdfADatasetTheReceivingDidNotGiveIsLeftOutWhole(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	s.RdfPutRaw(t, pgingestrig.RdfRaw{Dataset: "ds_places", Key: "p1", Content: "a", Fate: pgschema.FateUsed})
	s.RdfPutWaits(t, pgingestrig.RdfWaitRow{Dataset: "ds_places", Key: "p1", Kind: pgschema.WaitUnseen, Runs: 2, First: pgingestrig.RdfT0, Expired: false})
	l := s.RdfComputing(t, "server-a", map[string]ingest.Coverage{"ds_servers": ingest.CoverageComplete})
	st := s.RdfStart(rdfNow, 0)
	plan, err := s.E.St.BeginRawDiff(s.E.Ctx, l, st)
	if err != nil || len(plan.Datasets) != 3 || plan.Datasets[0].Coverage != ingest.CoverageIncomplete {
		t.Fatalf("%+v %v", plan, err)
	}
	s.RdfRun(t, l, st)
	if ws := s.RdfCalcWaits(t); len(ws) != 1 || ws[0].Runs != 2 || len(s.RdfRecords(t)) != 0 {
		t.Errorf("a dataset that was not received is left as it is: %+v %+v", ws, s.RdfRecords(t))
	}
}

// [REQ-780]
func TestRdfTheComparisonDoesNotBeginForARunThatIsNotComputingOrForAnotherAttempt(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	l := s.E.Open(t, s.Kg, s.Plan.Source.ID, "server-a")
	if _, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, l, s.RdfStart(rdfNow, 0)); !pgingestrig.PgiCodeIs(err, ingest.CodeRunStage) {
		t.Fatalf("a run that is still receiving: %v", err)
	}
	s.E.Exec(t, `UPDATE sync_run SET counts = '{"receive":{"datasets":[]}}' WHERE run_no = $1`, l.No)
	if err := s.E.St.AdvanceRun(s.E.Ctx, l, ingest.RunReceiving, ingest.RunComputing); err != nil {
		t.Fatal(err)
	}
	if _, err := s.E.St.DiffRawBucket(s.E.Ctx, l, 0); !pgingestrig.PgiCodeIs(err, ingest.CodeRunStage) {
		t.Fatalf("a bucket before the comparison began: %v", err)
	}
	late := l
	late.Attempt++
	if _, err := s.E.St.BeginRawDiff(s.E.Ctx, late, s.RdfStart(rdfNow, 0)); !pgingestrig.PgiCodeIs(err, ingest.CodeRunLeaseLost) {
		t.Fatalf("another attempt: %v", err)
	}
	bad := s.RdfStart(rdfNow, 0)
	bad.Datasets = append(bad.Datasets, ingest.RawDiffDataset{Dataset: "ds_nope"})
	if _, err := s.E.St.BeginRawDiff(s.E.Ctx, l, bad); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Fatalf("a dataset the source does not have: %v", err)
	}
	if _, err := s.E.St.BeginRawDiff(s.E.Ctx, l, ingest.RawDiffStart{}); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Fatalf("no time: %v", err)
	}
	if _, err := s.E.St.BeginRawDiff(s.E.Ctx, l, s.RdfStart(rdfNow, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.E.St.DiffRawBucket(s.E.Ctx, l, 1); !pgingestrig.PgiCodeIs(err, ingest.CodeRunStage) {
		t.Fatalf("a bucket that is not the one the run is at: %v", err)
	}
	if place, err := s.E.St.RawDiffPlace(s.E.Ctx, l.No); err != nil || !place.Begun || place.Next != 0 || place.Done() {
		t.Fatalf("%+v %v", place, err)
	}
	if _, err := s.E.St.DiffRawBucket(s.E.Ctx, l, 0); err != nil {
		t.Fatal(err)
	}
	if place, _ := s.E.St.RawDiffPlace(s.E.Ctx, l.No); !place.Done() {
		t.Fatalf("%+v", place)
	}
}

// [REQ-781]
func TestRdfAWordOfCoverageThatIsNotOneOfThreeIsReadAsIncompleteAndALineWithNoWordIsReadByItsCompleteFlag(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	l := s.E.Open(t, s.Kg, s.Plan.Source.ID, "server-a")
	s.E.Exec(t, `UPDATE sync_run SET counts = counts || $2::jsonb WHERE run_no = $1`, l.No, `{"receive":{"datasets":[
		{"dataset":"ds_places","complete":true,"coverage":"everything"},
		{"dataset":"ds_servers","complete":true},
		{"dataset":"ds_vms","complete":false}]}}`)
	if err := s.E.St.AdvanceRun(s.E.Ctx, l, ingest.RunReceiving, ingest.RunComputing); err != nil {
		t.Fatal(err)
	}
	plan, err := s.E.St.BeginRawDiff(s.E.Ctx, l, s.RdfStart(rdfNow, 0))
	if err != nil {
		t.Fatal(err)
	}
	want := []ingest.Coverage{ingest.CoverageIncomplete, ingest.CoverageComplete, ingest.CoverageIncomplete}
	for i, d := range plan.Datasets {
		if d.Coverage != want[i] {
			t.Errorf("%s is read as %s, not %s", d.Dataset, d.Coverage, want[i])
		}
	}
}
