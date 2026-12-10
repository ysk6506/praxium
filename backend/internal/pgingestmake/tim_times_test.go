package pgingestmake

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"strings"
	"testing"
)

// [REQ-977]
func TestTimARunGivesHowLongEachStepTookInTheOrderOfTheSteps(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.RcpVolatileMapping(t)))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	v.Clock.Set(pgingestrig.RdfT0)
	l := pgingestrig.FlwOpen(v, t)
	res, err := pgingestrig.FlwFlowOf(v, pgingestrig.PgiAll()).Run(s.E.Ctx, l, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run ended at %+v: %v", res, err)
	}
	var got []string
	for _, x := range res.Times {
		got = append(got, x.Step)
		if x.Millis < 0 {
			t.Errorf("the step %s took %d ms", x.Step, x.Millis)
		}
	}
	if strings.Join(got, " ") != strings.Join(ingest.TimedSteps, " ") {
		t.Errorf("the steps of the report are %v, not %v", got, ingest.TimedSteps)
	}
	// the same times are read again from the record of the run
	totals, err := s.E.St.RunTotals(s.E.Ctx, l.No)
	if err != nil {
		t.Fatal(err)
	}
	if again := ingest.ReportTimes(totals.Times); len(again) != len(ingest.TimedSteps) {
		t.Errorf("the times read from the record: %v", again)
	}
}

// [REQ-977]
func TestTimTheTimeOfAStepIsAddedUpWhenAServerTakesTheRunOverAndIsKeptOnlyForTheAttemptThatHoldsTheRun(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.RcpVolatileMapping(t)))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	l := pgingestrig.FlwOpen(v, t)
	ctx := s.E.Ctx
	for _, ms := range []int64{40, 2} {
		if err := s.E.St.KeepTime(ctx, l, ingest.StepRead, ms); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.E.St.KeepTime(ctx, l, ingest.StepIdentify, 7); err != nil {
		t.Fatal(err)
	}
	totals, err := s.E.St.RunTotals(ctx, l.No)
	if err != nil {
		t.Fatal(err)
	}
	if totals.Times[ingest.StepRead] != 42 || totals.Times[ingest.StepIdentify] != 7 || len(totals.Times) != 2 {
		t.Errorf("the times of the record: %v", totals.Times)
	}
	stale := l
	stale.Attempt++
	if err := s.E.St.KeepTime(ctx, stale, ingest.StepRead, 1); !pgingestrig.PgiCodeIs(err, ingest.CodeRunLeaseLost) {
		t.Errorf("the time of a step kept by an attempt that does not hold the run: %v", err)
	}
	// the counts the other steps keep are not touched by it
	if _, err := s.E.St.FixRunTime(ctx, l, pgingestrig.RdfT0); err != nil {
		t.Fatal(err)
	}
	if again, err := s.E.St.RunTotals(ctx, l.No); err != nil || again.Times[ingest.StepRead] != 42 || !again.At.Equal(pgingestrig.RdfT0) {
		t.Errorf("the record after the time of the run was written: %+v %v", again, err)
	}
}

// timRefs are n refs of the shape the links have (a prefix and 32 hex digits).
func timRefs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("lnk_%032x", i*7919+1)
	}
	return out
}

// [REQ-978]
func TestTimThePageOfLinksReadsTheHoldersAndTheNumbersByTheIndexOfTheRefsWhateverTheSizeOfThePage(t *testing.T) {
	e := pgingestrig.PgiOpen(t)
	ctx := e.Ctx
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.Admin.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// a table the size the computation of the links of a source of 100 thousand objects has at its end, with the columns the queries read
	const size, asked = 40000, 15000
	exec(`CREATE TABLE tim_win (ref text COLLATE "C" PRIMARY KEY, rid bigint NOT NULL, def_no int NOT NULL, src_no int NOT NULL, dataset_no int NOT NULL, key text NOT NULL,
		held boolean NOT NULL, sig text NOT NULL, shown text NOT NULL, link_name text NOT NULL, def_id text NOT NULL, dataset_id text NOT NULL, link_no bigint NOT NULL)`)
	exec(`CREATE TABLE tim_link (ref text COLLATE "C" PRIMARY KEY, link_no bigint NOT NULL)`)
	exec(`INSERT INTO tim_win SELECT 'lnk_' || lpad(to_hex(i * 7919 + 1), 32, '0'), i, 0, 1, 1, 'k' || i, false, '', '', '', 'd', 'ds', i FROM generate_series(0, $1::int - 1) i`, size)
	exec(`INSERT INTO tim_link SELECT 'lnk_' || lpad(to_hex(i * 7919 + 1), 32, '0'), i FROM generate_series(0, $1::int - 1) i`, size)
	exec(`ANALYZE tim_win`)
	exec(`ANALYZE tim_link`)
	refs := timRefs(asked)
	for name, query := range map[string]string{"holders": pgingest.RclHoldersSQL, "numbers": pgingest.RclRegistrySQL} {
		query = strings.NewReplacer("{win}", "tim_win", "{link}", "tim_link").Replace(query)
		// one lookup by the index of a ref takes microseconds; a list that is parsed again for every row it looks at takes minutes at this
		// size, so the statement is given five seconds (the clock is the server's: the code of a test, too, does not read the wall clock)
		tx, err := e.Admin.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, "SET LOCAL statement_timeout = '5s'"); err != nil {
			t.Fatal(err)
		}
		found, err := tx.QueryContext(ctx, query, pgingest.TextArray(refs))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		n := 0
		for found.Next() {
			n++
		}
		if err := found.Err(); err != nil {
			t.Fatalf("reading %d refs of %d rows for the %s: %v", asked, size, name, err)
		}
		_ = found.Close()
		_ = tx.Rollback()
		if n != asked {
			t.Errorf("the %s read %d rows for %d refs", name, n, asked)
		}
	}
}

// [REQ-978]
func TestTimThePageThatKeepsTheKeysOfTheToSideMeasuresTheTableThatTheNextPageAsks(t *testing.T) {
	s, l := rclAgain(t, rclRich(false))
	counts := pgingestrig.RclDo(s, t, l, pgingestrig.RclPlans(s), 2)
	if counts.Keys == 0 {
		t.Fatalf("the case keeps no keys: %+v", counts)
	}
	k := s.Ref.KGNo
	rows := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_tokey`, k))
	// the size the server has of the table is the size it has, not the one it had when the first page kept its keys (no measure at all, or
	// the autovacuum's, which comes after a minute): a plan on a wrong size read the table for each key of a page
	measured := s.E.Count(t, fmt.Sprintf(`SELECT reltuples::bigint FROM pg_class WHERE oid = '"s_%d".calc_tokey'::regclass`, k))
	if rows == 0 || measured != rows {
		t.Errorf("the table of the keys has %d rows and the server thinks it has %d", rows, measured)
	}
}
