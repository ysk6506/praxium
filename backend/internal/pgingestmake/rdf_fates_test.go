package pgingestmake

import (
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"strconv"
	"testing"
	"time"
)

// rdfNow is the time of the run of the fates test: the first waits below are counted at it.
var rdfNow = pgingestrig.RdfT0.Add(48*time.Hour + 30*time.Minute + 500*time.Millisecond)

// rdfSeedFates keeps and receives the rows of one dataset so that every fate of a key is in it once.
func rdfSeedFates(t *testing.T, s *pgingestrig.RdfSetup) {
	t.Helper()
	const ds = "ds_places"
	s.RdfPutRaw(t,
		pgingestrig.RdfRaw{Dataset: ds, Key: "same", Content: "v1", Fate: pgschema.FateUsed}, pgingestrig.RdfRaw{Dataset: ds, Key: "changed", Content: "v1", Fate: pgschema.FateUsed},
		pgingestrig.RdfRaw{Dataset: ds, Key: "gone1", Content: "v1", Fate: pgschema.FateUsed},          // not shown for the first time
		pgingestrig.RdfRaw{Dataset: ds, Key: "gone2", Content: "v1", Fate: pgschema.FateUsed},          // not shown for the third time, and the first was long ago
		pgingestrig.RdfRaw{Dataset: ds, Key: "gone3", Content: "v1", Fate: pgschema.FateUsed},          // not shown for the third time, and the first was not long ago
		pgingestrig.RdfRaw{Dataset: ds, Key: "back", Content: "v1", Fate: pgschema.FateUsed},           // was not shown and is shown again
		pgingestrig.RdfRaw{Dataset: ds, Key: "held", Content: "v1", Fate: pgschema.FateFiltered},       // filtered, for the second run
		pgingestrig.RdfRaw{Dataset: ds, Key: "freed", Content: "v1", Fate: pgschema.FateFiltered},      // filtered, for the third run and long enough
		pgingestrig.RdfRaw{Dataset: ds, Key: "unheld", Content: "v1", Fate: pgschema.FateFiltered},     // was filtered and is shown whole again
		pgingestrig.RdfRaw{Dataset: ds, Key: "dup", Content: "v1", Fate: pgschema.FateUsed},            // has two rows now
		pgingestrig.RdfRaw{Dataset: ds, Key: "undup", Content: "v1", Fate: pgschema.FateUsed},          // had two rows and has one
		pgingestrig.RdfRaw{Dataset: ds, Key: "gonef", Content: "v1", Fate: pgschema.FateFiltered},      // filtered, not shown now, and the third run of it that is long enough
		pgingestrig.RdfRaw{Dataset: ds, Key: "goneclosed", Content: "v1", Fate: pgschema.FateFiltered}, // filtered, and not shown for the third time, which closes it
	)
	s.RdfPutWaits(t,
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "gone2", Kind: pgschema.WaitUnseen, Runs: 2, First: pgingestrig.RdfT0.Add(2 * time.Hour), Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "gone3", Kind: pgschema.WaitUnseen, Runs: 2, First: pgingestrig.RdfT0.Add(40 * time.Hour), Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "back", Kind: pgschema.WaitUnseen, Runs: 1, First: pgingestrig.RdfT0.Add(40 * time.Hour), Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "held", Kind: pgschema.WaitFiltered, Runs: 1, First: pgingestrig.RdfT0.Add(47 * time.Hour), Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "freed", Kind: pgschema.WaitFiltered, Runs: 2, First: pgingestrig.RdfT0.Add(2 * time.Hour), Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "unheld", Kind: pgschema.WaitFiltered, Runs: 1, First: pgingestrig.RdfT0.Add(2 * time.Hour), Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "gone1", Kind: pgschema.WaitFiltered, Runs: 1, First: pgingestrig.RdfT0.Add(2 * time.Hour), Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "gonef", Kind: pgschema.WaitFiltered, Runs: 2, First: pgingestrig.RdfT0.Add(2 * time.Hour), Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "goneclosed", Kind: pgschema.WaitFiltered, Runs: 1, First: pgingestrig.RdfT0.Add(2 * time.Hour), Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "goneclosed", Kind: pgschema.WaitUnseen, Runs: 2, First: pgingestrig.RdfT0.Add(2 * time.Hour), Expired: false},
	)
	s.E.Exec(t, `INSERT INTO "s_`+rdfItoa(s.Ref.KGNo)+`".record_problem (src_no, dataset_no, key, def_no, field, kind, reason) VALUES ($1, $2, 'undup', NULL, '', 'duplicate_key', 'an old one')`, s.Ref.SrcNo, s.RdfNo(ds))
	s.RdfPutStage(t,
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 0, Key: "same", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 1, Key: "changed", Content: "v2", Kind: pgschema.ReceiveChanged, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 2, Key: "new", Content: "v1", Kind: pgschema.ReceiveNew, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 3, Key: "back", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 4, Key: "held", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: true},
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 5, Key: "freed", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: true},
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 6, Key: "unheld", Content: "v1", Kind: pgschema.ReceiveChanged, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 7, Key: "dup", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 1, Row: 0, Key: "dup", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 1, Row: 1, Key: "undup", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 1, Row: 2, Key: "twice", Content: "v1", Kind: pgschema.ReceiveNew, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 1, Row: 3, Key: "twice", Content: "v2", Kind: pgschema.ReceiveNew, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 2, Row: 4, Key: "twice", Content: "v3", Kind: pgschema.ReceiveNew, Filtered: false},
	)
	// the row of the problems of a page is no record
	s.E.Exec(t, `INSERT INTO `+pgingestrig.PgiTable(s.Ref, pgschema.TableStageRecord)+` (src_no, dataset_no, page, row_no, key, change_kind, problems) VALUES ($1, $2, 0, -1, '', 2, '[]')`, s.Ref.SrcNo, s.RdfNo(ds))
}

func rdfItoa(n int64) string { return strconv.FormatInt(n, 10) }

// [REQ-780]
func TestRdfEveryFateOfAKeyIsToldAndTheWaitsAreCountedAtTheTimeOfTheRun(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	rdfSeedFates(t, s)
	l := s.RdfComputing(t, "server-a", map[string]ingest.Coverage{"ds_places": ingest.CoverageComplete, "ds_servers": ingest.CoverageComplete})
	rep := s.RdfRun(t, l, s.RdfStart(rdfNow, 0))
	recs := pgingestrig.RdfByKey(s.RdfRecords(t), "ds_places")
	want := map[string]struct {
		why  int16
		page string
		row  string
	}{
		"new":        {pgschema.CalcWhyNew, "0", "2"},
		"changed":    {pgschema.CalcWhyChanged, "0", "1"},
		"back":       {pgschema.CalcWhyReturned, "-", "-"},
		"unheld":     {pgschema.CalcWhyChanged, "0", "6"},
		"dup":        {pgschema.CalcWhyDuplicates, "-", "-"},
		"undup":      {pgschema.CalcWhyDuplicates, "-", "-"},
		"twice":      {pgschema.CalcWhyNew, "2", "4"},
		"gone2":      {pgschema.CalcWhyClosed, "-", "-"},
		"goneclosed": {pgschema.CalcWhyClosed, "-", "-"},
	}
	if len(recs) != len(want) {
		t.Fatalf("%d records: %+v", len(recs), recs)
	}
	for key, w := range want {
		r, ok := recs[key]
		if !ok || r.Why != w.why || r.Page != w.page || r.Row != w.row {
			t.Errorf("%s: %+v, want %+v", key, r, w)
		}
	}
	if r := recs["twice"]; r.Fields != `{v3}` || r.Opened != l.No {
		t.Errorf("the last row of a key that came three times is used, and the run opens it: %+v", r)
	}
	if r := recs["back"]; r.Fields != `{v1}` || r.Opened != 100 || r.Fate != pgschema.FateUsed {
		t.Errorf("a record that is only read again has what the raw record had: %+v", r)
	}
	if r := recs["changed"]; r.Fate != pgschema.FateUsed || recs["unheld"].Fate != pgschema.FateUsed {
		t.Errorf("a changed row that is not filtered is used until the computation says more: %+v", r)
	}
	counts := rep.Counts[0]
	if counts.Dataset != "ds_places" || counts.Added != 2 || counts.Modified != 2 || counts.Unchanged != 6 || counts.Deleted != 2 || counts.Unseen != 3 ||
		counts.Returned != 1 || counts.Duplicates != 3 || counts.Released != 0 || counts.Starting != 9 {
		t.Errorf("%+v", counts)
	}
	rdfCheckFateWaits(t, s)
	probs := s.E.Count(t, `SELECT count(*) FROM "s_`+rdfItoa(s.Ref.KGNo)+`".calc_problem WHERE def_no IS NULL AND kind = 'duplicate_key'`)
	if probs != 2 {
		t.Errorf("a key that is repeated in the batch has the problem once: %d", probs)
	}
}

func rdfCheckFateWaits(t *testing.T, s *pgingestrig.RdfSetup) {
	t.Helper()
	got := rdfWaitsByKey(s.RdfCalcWaits(t), "ds_places")
	truncated := rdfNow.Truncate(time.Second)
	type w struct {
		kind    int16
		runs    int
		first   time.Time
		expired bool
	}
	want := map[string][]w{
		// a record a rule filters is not waited for (ADR-0170): the waits of the filtered rows that an earlier program wrote (held, freed, and
		// the filtered waits of gone1, gonef and goneclosed in the seed) are not kept
		"gone1": {{pgschema.WaitUnseen, 1, truncated, false}},
		"gone2": {{pgschema.WaitUnseen, 3, pgingestrig.RdfT0.Add(2 * time.Hour), true}},
		"gone3": {{pgschema.WaitUnseen, 3, pgingestrig.RdfT0.Add(40 * time.Hour), false}},
		"gonef": {{pgschema.WaitUnseen, 1, truncated, false}},
		// the record is closed by its absence
		"goneclosed": {{pgschema.WaitUnseen, 3, pgingestrig.RdfT0.Add(2 * time.Hour), true}},
	}
	if len(got) != len(want) {
		t.Fatalf("the waits of the run: %+v", got)
	}
	for key, ws := range want {
		if len(got[key]) != len(ws) {
			t.Errorf("%s: %+v", key, got[key])
			continue
		}
		for i, x := range ws {
			g := got[key][i]
			if g.Kind != x.kind || g.Runs != x.runs || !g.First.Equal(x.first) || g.Expired != x.expired {
				t.Errorf("%s: %+v, want %+v", key, g, x)
			}
		}
	}
}

// [REQ-780] [REQ-646]
func TestRdfAKeyHasOneReasonByOrderOfWeightAndAFilteredKeyIsWaitedForNoMore(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.PgiMappingJSON))
	const ds = "ds_places"
	s.RdfPutRaw(t,
		pgingestrig.RdfRaw{Dataset: ds, Key: "chg_exp", Content: "v1", Fate: pgschema.FateFiltered}, // changed, and still filtered
		pgingestrig.RdfRaw{Dataset: ds, Key: "chg_ret", Content: "v1", Fate: pgschema.FateUsed},     // changed and shown again in the same run
		pgingestrig.RdfRaw{Dataset: ds, Key: "ret_exp", Content: "v1", Fate: pgschema.FateFiltered}, // shown again, and filtered
		pgingestrig.RdfRaw{Dataset: ds, Key: "exp_next", Content: "v1", Fate: pgschema.FateFiltered},
	)
	s.RdfPutWaits(t,
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "chg_exp", Kind: pgschema.WaitFiltered, Runs: 2, First: pgingestrig.RdfT0, Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "chg_ret", Kind: pgschema.WaitUnseen, Runs: 1, First: pgingestrig.RdfT0, Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "ret_exp", Kind: pgschema.WaitUnseen, Runs: 1, First: pgingestrig.RdfT0, Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "ret_exp", Kind: pgschema.WaitFiltered, Runs: 2, First: pgingestrig.RdfT0, Expired: false},
		pgingestrig.RdfWaitRow{Dataset: ds, Key: "exp_next", Kind: pgschema.WaitFiltered, Runs: 5, First: pgingestrig.RdfT0, Expired: true}, // the wait of a filtered row that an earlier program wrote
	)
	s.RdfPutStage(t,
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 0, Key: "chg_exp", Content: "v2", Kind: pgschema.ReceiveChanged, Filtered: true},
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 1, Key: "chg_ret", Content: "v2", Kind: pgschema.ReceiveChanged, Filtered: false},
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 2, Key: "ret_exp", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: true},
		pgingestrig.RdfStaged{Dataset: ds, Page: 0, Row: 3, Key: "exp_next", Content: "v1", Kind: pgschema.ReceiveSame, Filtered: true},
	)
	l := s.RdfComputing(t, "server-a", map[string]ingest.Coverage{ds: ingest.CoverageComplete})
	rep := s.RdfRun(t, l, s.RdfStart(rdfNow, 0))
	recs := pgingestrig.RdfByKey(s.RdfRecords(t), ds)
	want := map[string]int16{"chg_exp": pgschema.CalcWhyChanged, "chg_ret": pgschema.CalcWhyChanged, "ret_exp": pgschema.CalcWhyReturned}
	if len(recs) != len(want) {
		t.Fatalf("the records: %+v", recs)
	}
	for key, why := range want {
		if recs[key].Why != why {
			t.Errorf("%s: the reason is %d, not %d", key, recs[key].Why, why)
		}
	}
	// a row a rule filters is not waited for, whatever its content does (ADR-0170): no wait of that kind is kept or made, the wait for the
	// absence of ret_exp is the one that gives its reason, and nothing is let go of
	for _, w := range s.RdfCalcWaits(t) {
		if w.Kind == pgschema.WaitFiltered {
			t.Errorf("a wait for a filtered key is kept: %+v", w)
		}
	}
	if c := rep.Counts[0]; c.Released != 0 || c.Returned != 2 || c.Modified != 2 || c.Starting != 3 {
		t.Errorf("what is shown again is counted whatever the reason of the record is, and nothing is let go of: %+v", c)
	}
}
