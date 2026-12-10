package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"reflect"
	"testing"
	"time"
)

func rdfCover() map[string]ingest.Coverage {
	return map[string]ingest.Coverage{"ds_places": ingest.CoverageComplete, "ds_servers": ingest.CoverageComplete}
}

// rdfReference is what one bucket gives, which the other cuts are held to.
func rdfReference(t *testing.T) string {
	t.Helper()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	rdfSeedFates(t, s)
	l := s.RdfComputing(t, "server-a", rdfCover())
	if rep := s.RdfRun(t, l, s.RdfStart(rdfNow, 0)); rep.Buckets != 1 {
		t.Fatalf("%+v", rep)
	}
	return s.RdfDump(t)
}

// [REQ-782]
func TestRdfWhatIsMadeDoesNotDependOnHowTheWorkIsCutIntoBuckets(t *testing.T) {
	want := rdfReference(t)
	last := 1
	for _, rows := range []int{5, 2, 1} {
		s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
		rdfSeedFates(t, s)
		l := s.RdfComputing(t, "server-a", rdfCover())
		rep := s.RdfRun(t, l, s.RdfStart(rdfNow, rows))
		if rep.Buckets < last || rep.Buckets < 2 {
			t.Errorf("%d rows to a bucket: %d buckets, and %d before with more rows to a bucket", rows, rep.Buckets, last)
		}
		last = rep.Buckets
		if got := s.RdfDump(t); got != want {
			t.Errorf("%d rows to a bucket:\n%s\nwant\n%s", rows, got, want)
		}
		if c := rep.Counts[0]; c.Starting != 9 || c.Added != 2 || c.Unseen != 3 {
			t.Errorf("%d rows to a bucket: %+v", rows, c)
		}
		// the run record keeps one line to a dataset however many buckets there are, not a line to every bucket
		if n := s.E.Count(t, `SELECT jsonb_array_length(counts->'raw_diff'->'totals') FROM sync_run WHERE run_no = $1`, l.No); n != len(rep.Counts) {
			t.Errorf("%d rows to a bucket: the run keeps %d lines of what the buckets made, for %d datasets", rows, n, len(rep.Counts))
		}
		if n := s.E.Count(t, `SELECT count(*) FROM sync_run WHERE run_no = $1 AND counts->'raw_diff' ? 'parts'`, l.No); n != 0 {
			t.Errorf("%d rows to a bucket: the run keeps a line to every bucket", rows)
		}
	}
}

// [REQ-782]
func TestRdfTheBucketsAreRangesOfDatasetAndKeyThatFollowOneAnotherAndTheLastHasNoEnd(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	rdfSeedFates(t, s)
	l := s.RdfComputing(t, "server-a", rdfCover())
	if _, err := s.E.St.BeginRawDiff(s.E.Ctx, l, s.RdfStart(rdfNow, 1)); err != nil {
		t.Fatal(err)
	}
	var prev *pgingest.RawDiffKey
	for part := 0; part < 100; part++ {
		b, err := s.E.St.DiffRawBucket(s.E.Ctx, l, part)
		if err != nil {
			t.Fatal(err)
		}
		var counts []byte
		if err := s.E.Admin.QueryRowContext(s.E.Ctx, `SELECT counts FROM sync_run WHERE run_no = $1`, l.No).Scan(&counts); err != nil {
			t.Fatal(err)
		}
		state, err := pgingest.StateOf(counts)
		if err != nil {
			t.Fatal(err)
		}
		if b.Last != state.Done || b.Last != (state.Lo == nil) {
			t.Fatalf("bucket %d: last %t, done %t, next start %+v", part, b.Last, state.Done, state.Lo)
		}
		if b.Last {
			if part < 3 {
				t.Fatalf("%d buckets for rows of a size of 1", part+1)
			}
			if _, err := s.E.St.DiffRawBucket(s.E.Ctx, l, part+1); !pgingestrig.PgiCodeIs(err, ingest.CodeRunStage) {
				t.Fatalf("a bucket after the last: %v", err)
			}
			return
		}
		if prev != nil && (state.Lo.DatasetNo < prev.DatasetNo || (state.Lo.DatasetNo == prev.DatasetNo && state.Lo.Key <= prev.Key)) {
			t.Fatalf("bucket %d ends at %+v, which is not past %+v", part, state.Lo, prev)
		}
		prev = state.Lo
	}
	t.Fatal("the buckets do not end")
}

// [REQ-782]
func TestRdfAServerThatTakesTheRunOverGoesOnFromTheBucketTheRunIsAtAndCountsAtTheTimeTheComparisonBeganAt(t *testing.T) {
	want := rdfReference(t)
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	rdfSeedFates(t, s)
	a := s.RdfComputing(t, "server-a", rdfCover())
	if _, err := s.E.St.BeginRawDiff(s.E.Ctx, a, s.RdfStart(rdfNow, 1)); err != nil {
		t.Fatal(err)
	}
	for part := 0; part < 3; part++ {
		if b, err := s.E.St.DiffRawBucket(s.E.Ctx, a, part); err != nil || b.Last {
			t.Fatalf("%+v %v", b, err)
		}
	}
	s.E.Expire(t, a.No)
	b, err := s.E.St.AcquireRun(s.E.Ctx, a.No, "server-b", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	before := s.RdfDump(t)
	if _, err := s.E.St.DiffRawBucket(s.E.Ctx, a, 3); !pgingestrig.PgiCodeIs(err, ingest.CodeRunLeaseLost) {
		t.Fatalf("the server that woke up late: %v", err)
	}
	if after := s.RdfDump(t); after != before {
		t.Fatal("a bucket of the server that woke up late left something")
	}
	if place, _ := s.E.St.RawDiffPlace(s.E.Ctx, a.No); place.Next != 3 {
		t.Fatalf("%+v", place)
	}
	late := s.RdfStart(rdfNow.Add(100*time.Hour), 99)
	rep, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, b, late)
	if err != nil || rep.Buckets < 4 {
		t.Fatalf("%+v %v", rep, err)
	}
	if got := s.RdfDump(t); got != want {
		t.Errorf("a run that was taken over made something else:\n%s\nwant\n%s", got, want)
	}
}

// [REQ-782]
func TestRdfABucketThatFailsLeavesNothingAndThePlaceStaysAtIt(t *testing.T) {
	want := rdfReference(t)
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	rdfSeedFates(t, s)
	l := s.RdfComputing(t, "server-a", rdfCover())
	s.E.Exec(t, `CREATE FUNCTION rdf_boom() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.key = 'twice' THEN RAISE EXCEPTION 'boom'; END IF; RETURN NEW; END $$`)
	s.E.Exec(t, fmt.Sprintf(`CREATE TRIGGER rdf_boom BEFORE INSERT ON "s_%d".calc_record FOR EACH ROW EXECUTE FUNCTION rdf_boom()`, s.Ref.KGNo))
	if _, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, l, s.RdfStart(rdfNow, 1)); err == nil {
		t.Fatal("the bucket of the key that the trigger refuses was done")
	}
	place, err := s.E.St.RawDiffPlace(s.E.Ctx, l.No)
	if err != nil || !place.Begun || place.Done() {
		t.Fatalf("%+v %v", place, err)
	}
	rep, err := s.E.St.RawDiffReport(s.E.Ctx, l.No)
	if err != nil {
		t.Fatal(err)
	}
	if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_record`, s.Ref.KGNo)); n != rep.Counts[0].Starting {
		t.Errorf("%d records, and the buckets that are done made %d", n, rep.Counts[0].Starting)
	}
	s.E.Exec(t, `DROP TRIGGER rdf_boom ON "s_`+rdfItoa(s.Ref.KGNo)+`".calc_record`)
	if _, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, l, s.RdfStart(rdfNow, 1)); err != nil {
		t.Fatal(err)
	}
	if got := s.RdfDump(t); got != want {
		t.Errorf("a bucket that was done again:\n%s\nwant\n%s", got, want)
	}
}

// [REQ-780]
func TestRdfWhatTheComparisonMadeOfARunIsWhatTheNextRunStartsFrom(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	const ds = "ds_places"
	s.RdfPutRaw(t, pgingestrig.RdfRaw{Dataset: ds, Key: "a", Content: "v1", Fate: pgschema.FateUsed}, pgingestrig.RdfRaw{Dataset: ds, Key: "b", Content: "v1", Fate: pgschema.FateUsed}, pgingestrig.RdfRaw{Dataset: ds, Key: "c", Content: "v1", Fate: pgschema.FateUsed})
	s.RdfPutStage(t, pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 0, Key: "a", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: false}, pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 1, Key: "b", Content: "v2", Kind: pgschema.ReceiveChanged, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 2, Key: "d", Content: "v1", Kind: pgschema.ReceiveNew, Filtered: false})
	cover := map[string]ingest.Coverage{ds: ingest.CoverageComplete}
	l := s.RdfComputing(t, "server-a", cover)
	s.RdfRun(t, l, s.RdfStart(pgingestrig.RdfT0, 0))
	s.RdfSettle(t, l)
	if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM %s`, pgingestrig.PgiTable(s.Ref, pgschema.TableRawRecord))); n != 4 {
		t.Fatalf("%d raw records", n)
	}
	// the second run shows a and d only, and the runs after it show a only
	s.RdfPutStage(t, pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 0, Key: "a", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: false}, pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 1, Key: "d", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: false})
	l2 := s.RdfComputing(t, "server-a", cover)
	rep := s.RdfRun(t, l2, s.RdfStart(pgingestrig.RdfT0.Add(time.Hour), 0))
	if c := rep.Counts[0]; c.Unseen != 2 || c.Deleted != 0 || c.Unchanged != 2 || c.Starting != 0 {
		t.Fatalf("%+v", c)
	}
	s.RdfSettle(t, l2)
	s.RdfPutStage(t, pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 0, Key: "a", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: false})
	l3 := s.RdfComputing(t, "server-a", cover)
	rep = s.RdfRun(t, l3, s.RdfStart(pgingestrig.RdfT0.Add(2*time.Hour), 0))
	if c := rep.Counts[0]; c.Unseen != 3 || c.Deleted != 0 {
		t.Fatalf("%+v", c)
	}
	s.RdfSettle(t, l3)
	s.RdfPutStage(t, pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 0, Key: "a", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: false})
	l4 := s.RdfComputing(t, "server-a", cover)
	rep = s.RdfRun(t, l4, s.RdfStart(pgingestrig.RdfT0.Add(30*time.Hour), 0))
	if c := rep.Counts[0]; c.Deleted != 2 || c.Unseen != 1 || c.Starting != 2 {
		t.Fatalf("a record that was not shown three runs in a row and for a day is closed: %+v", c)
	}
	if waits := s.RdfCalcWaits(t); len(waits) != 3 {
		t.Fatalf("%+v", waits)
	}
}

// [REQ-782]
func TestRdfARunThatFindsTheTablesOfTheComputationAnotherRunsHasNotBegunAndDoesTheComparisonAgainFromItsStart(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	rdfSeedFates(t, s)
	a := s.RdfComputing(t, "server-a", rdfCover())
	want, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, a, s.RdfStart(rdfNow, 0))
	if err != nil {
		t.Fatal(err)
	}
	dump := s.RdfDump(t)
	if place, err := s.E.St.RawDiffPlace(s.E.Ctx, a.No); err != nil || !place.Done() {
		t.Fatalf("%+v %v", place, err)
	}
	// the run that is done is asked again and says what it made, without making it again
	if again, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, a, s.RdfStart(rdfNow.Add(time.Hour), 0)); err != nil || !reflect.DeepEqual(again, want) || s.RdfDump(t) != dump {
		t.Fatalf("a run that is done and whose tables are its own: %+v %v", again, err)
	}
	// the run waits for a confirmation and lets go of the gate of the KG; another source of the KG begins its computation: the tables
	// are emptied and are its own
	if err := s.E.St.AdvanceRun(s.E.Ctx, a, ingest.RunComputing, ingest.RunAwaitingConfirmation); err != nil {
		t.Fatal(err)
	}
	if _, err := s.E.St.AttachSource(s.E.Ctx, s.Kg.ID, "src_other", []string{"ds_x"}); err != nil {
		t.Fatal(err)
	}
	b := s.E.Open(t, s.Kg, "src_other", "server-b")
	s.E.Exec(t, `UPDATE sync_run SET counts = '{"receive":{"datasets":[]}}' WHERE run_no = $1`, b.No)
	if err := s.E.St.AdvanceRun(s.E.Ctx, b, ingest.RunReceiving, ingest.RunComputing); err != nil {
		t.Fatal(err)
	}
	if _, err := s.E.St.BeginRawDiff(s.E.Ctx, b, ingest.RawDiffStart{Now: rdfNow, Datasets: []ingest.RawDiffDataset{{Dataset: "ds_x"}}}); err != nil {
		t.Fatal(err)
	}
	if place, err := s.E.St.RawDiffPlace(s.E.Ctx, a.No); err != nil || place.Begun || place.Done() || place.Stage != ingest.RunAwaitingConfirmation {
		t.Fatalf("a run whose tables were emptied by another has not begun: %+v %v", place, err)
	}
	if place, err := s.E.St.RawDiffPlace(s.E.Ctx, b.No); err != nil || !place.Begun {
		t.Fatalf("the run that emptied them has: %+v %v", place, err)
	}
	if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_record`, s.Ref.KGNo)); n != 0 {
		t.Fatalf("%d records of the run that waited are left", n)
	}
	// the run is confirmed, takes the gate again once the other has let go of it, and does the comparison from its start, at the time
	// it was given, and makes what it made
	if err := s.E.St.AdvanceRun(s.E.Ctx, b, ingest.RunComputing, ingest.RunAwaitingConfirmation); err != nil {
		t.Fatal(err)
	}
	if err := s.E.St.AdvanceRun(s.E.Ctx, a, ingest.RunAwaitingConfirmation, ingest.RunComputing); err != nil {
		t.Fatal(err)
	}
	got, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, a, s.RdfStart(rdfNow, 0))
	if err != nil || !reflect.DeepEqual(got, want) || s.RdfDump(t) != dump {
		t.Fatalf("the comparison again: %+v %v", got, err)
	}
	if place, _ := s.E.St.RawDiffPlace(s.E.Ctx, b.No); place.Begun {
		t.Fatalf("the tables are the first run's again: %+v", place)
	}
}
