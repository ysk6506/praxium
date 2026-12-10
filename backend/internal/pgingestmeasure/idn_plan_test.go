package pgingestmeasure

import (
	"database/sql"
	"flag"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

var idnRows = flag.Int("idn.rows", 30_000, "records of the source the measurement identifies")

var idnSize = flag.Int("idn.size", 0, "rows of a unit of the measurement (0 is the default)")

const idnPlanSmallRecords = 7_000

const idnPlanLargeRecords = 21_000

const idnHotSmallRecords = 3_000

const idnHotLargeRecords = 9_000

// idnRowsGiven reports whether the command line set -idn.rows, which is what turns the measurement on.
func idnRowsGiven() bool {
	given := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "idn.rows" {
			given = true
		}
	})
	return given
}

// idnPlaceRows is the rows of the places of n records: a site for every two thousand records and a building for every thousand, floors and rooms, a rack and a tag for each.
func idnPlaceRows(n int, withNew bool, tag func(i int) string) string {
	var b strings.Builder
	b.WriteString(pgingestrig.IdnSite)
	rows := n
	if withNew {
		rows = n + n/100
	}
	// the records that are new in the second run are one in a hundred and one of the places they are in, so that no place has more of
	// them the larger the source is
	for i, made := 0, 0; made < rows; i++ {
		if !withNew && i%101 == 100 {
			continue
		}
		made++
		fmt.Fprintf(&b, "%d,S%d,B%d,F%d,R%d,K%d,%s\n", i, i/2000, i/1000, i/500, i/100, i, tag(i))
	}
	return b.String()
}

// idnScaled runs the identification of a source of n records, then of the same source with one record in ten changed (its tag, the
// alias of its rack) and one in a hundred new, and gives what the second run read and how long it took.
func idnScaled(t *testing.T, n, size int, explain bool) (map[string]*pgingestrig.IdnRead, time.Duration, ingest.IdentifyCounts) {
	t.Helper()
	return idnScaledWith(t, n, size, explain, idnPlaceRows)
}

// idnScaledWith is idnScaled with the rows of the source made by rows (the records, whether the second run has the new ones, the tag).
func idnScaledWith(t *testing.T, n, size int, explain bool, rows func(int, bool, func(int) string) string) (map[string]*pgingestrig.IdnRead, time.Duration, ingest.IdentifyCounts) {
	t.Helper()
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.IdnMapping))
	texts := func(rows string) pgingestrig.PgiTexts {
		return pgingestrig.PgiTexts{"ds_places": rows, "ds_servers": pgingestrig.PgiServers[:strings.Index(pgingestrig.PgiServers, "\n")+1], "ds_vms": ""}
	}
	run := func(rows string, at time.Time) (ingest.RunLease, ingest.IdentifyCounts) {
		began := pgingestrig.IdnNow.Now()
		l := s.E.Open(t, s.Kg, s.Plan.Source.ID, "server-a")
		if _, err := s.E.St.Receive(s.E.Ctx, l, ingest.Intake{Reader: texts(rows), Plan: s.Plan, Options: ingest.PageOptions{MaxRows: 1000}}); err != nil {
			t.Fatal(err)
		}
		if _, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, l, s.RdfStart(at, size)); err != nil {
			t.Fatal(err)
		}
		t.Logf("received and compared: %v", pgingestrig.IdnNow.Now().Sub(began))
		keys := ingest.NewPlanKeys(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan})
		counts, err := ingest.RunIdentify(s.E.Ctx, s.E.St, l, pgingestrig.IdnStart(s, size, 1), keys)
		if err != nil {
			t.Fatal(err)
		}
		return l, counts
	}
	if !explain {
		clock := &idnClock{spent: map[string]time.Duration{}, plans: map[string]string{}}
		s.E.St.IdentSeen = clock.idnHook
		defer func() {
			s.E.St.IdentSeen = nil
			t.Log(clock.idnReport())
		}()
	}
	l1, _ := run(rows(n, false, func(i int) string { return "T" + strconv.Itoa(i) }), pgingestrig.RdfT0)
	mark := pgingestrig.IdnNow.Now()
	pgingestrig.IdnApply(s, t)
	t.Logf("apply: %v", pgingestrig.IdnNow.Now().Sub(mark))
	mark = pgingestrig.IdnNow.Now()
	s.RdfSettle(t, l1)
	t.Logf("settle: %v", pgingestrig.IdnNow.Now().Sub(mark))
	mark = pgingestrig.IdnNow.Now()
	s.E.Exec(t, `VACUUM ANALYZE`)
	t.Logf("vacuum: %v", pgingestrig.IdnNow.Now().Sub(mark))
	plans := &pgingestrig.IdnPlans{Most: map[string]*pgingestrig.IdnRead{}}
	if explain {
		s.E.St.IdentSeen = plans.IdnHook
		defer func() { s.E.St.IdentSeen = nil }()
	}
	tag := func(i int) string {
		if i%10 == 0 {
			return "U" + strconv.Itoa(i)
		}
		return "T" + strconv.Itoa(i)
	}
	start := pgingestrig.IdnNow.Now()
	_, counts := run(rows(n, true, tag), pgingestrig.RdfT0.Add(time.Hour))
	return plans.Most, pgingestrig.IdnNow.Now().Sub(start), counts
}

// idnPlanRun is one measurement of the plan tests: what the second run of a source read, and what it counted.
type idnPlanRun struct {
	read   map[string]*pgingestrig.IdnRead
	counts ingest.IdentifyCounts
}

// idnSideBySide runs the four measurements of the plan tests (the places spread and in one place, each with the smaller and the larger
// source) side by side, each on a database of its own, and gives them by name once all four have ended (ADR-0159). They are run by one
// test that runs alone (pgiSerial), so no other test of this unit runs with them. What a statement reads is counted from the plan the
// server gives the statement (EXPLAIN ANALYZE, with the kinds of joins held as in idnHook), and the plan comes from the statistics of
// that database alone, so the four do not change what each other reads.
func idnSideBySide(t *testing.T, size int) map[string]idnPlanRun {
	t.Helper()
	runs := []struct {
		name string
		n    int
		rows func(int, bool, func(int) string) string
	}{
		{"spread small", idnPlanSmallRecords, idnPlaceRows},
		{"spread large", idnPlanLargeRecords, idnPlaceRows},
		{"hot small", idnHotSmallRecords, idnHotRows},
		{"hot large", idnHotLargeRecords, idnHotRows},
	}
	out := make([]idnPlanRun, len(runs))
	t.Run("measurements", func(t *testing.T) {
		for i, r := range runs {
			t.Run(r.name, func(t *testing.T) {
				t.Parallel()
				read, _, counts := idnScaledWith(t, r.n, size, true, r.rows)
				out[i] = idnPlanRun{read: read, counts: counts}
			})
		}
	})
	if t.Failed() {
		t.FailNow()
	}
	got := map[string]idnPlanRun{}
	for i, r := range runs {
		got[r.name] = out[i]
	}
	return got
}

// [REQ-883]
// The two plan tests of the identification (the places spread, and every record in one place) measure side by side (ADR-0159).
func TestIdnEveryStatementOfAUnitReadsTheRegistryByItsIndexesAndWhatItReadsOfItDoesNotGrowWithTheSource(t *testing.T) {
	const size = 100
	m := idnSideBySide(t, size)
	t.Run("PlacesSpread", func(t *testing.T) {
		small, large, counts := m["spread small"].read, m["spread large"].read, m["spread large"].counts
		if counts.NewObjects == 0 || len(small) < 10 {
			t.Fatalf("%d statements, %+v", len(small), counts)
		}
		pgingestrig.IdnCheckReads(t, small, large, 40*size, 1.5)
		// the statements Go reads with (the questions, the records that have no key) are seen by the same hook, and read by the same bounds
		if _, ok := large["read the questions"]; !ok {
			t.Errorf("the hook did not see the read of the questions: %d statements", len(large))
		}
	})
	// What was TestIdnWhenEveryRecordIsInTheSamePlaceAUnitReadsOfTheRegistryWhatItDidWhenTheyWereInManyAndNoMore, with the same checks.
	t.Run("WhenEveryRecordIsInTheSamePlaceAUnitReadsOfTheRegistryWhatItDidWhenTheyWereInManyAndNoMore", func(t *testing.T) {
		small, large, counts := m["hot small"].read, m["hot large"].read, m["hot large"].counts
		if counts.NewObjects == 0 || len(small) < 10 {
			t.Fatalf("%d statements, %+v", len(small), counts)
		}
		// the records that are new or changed all have the place in common, so they are one group (a tenth of the source) and a unit reads
		// the group: what it reads grows with that group, three times for three times the source, and is not more than a few times its pairs
		// (the known limit of ADR-0108)
		pgingestrig.IdnCheckReads(t, small, large, 8*idnHotLargeRecords/10, 3.5)
	})
}

// idnHotRows is the rows of n records that are all in one room of one floor of one building (one place all of them share), a rack and a
// tag of its own for each.
func idnHotRows(n int, withNew bool, tag func(i int) string) string {
	var b strings.Builder
	b.WriteString(pgingestrig.IdnSite)
	rows := n
	if withNew {
		rows = n + n/100
	}
	for i, made := 0, 0; made < rows; i++ {
		if !withNew && i%101 == 100 {
			continue
		}
		made++
		fmt.Fprintf(&b, "%d,HQ,B0,F0,R0,K%d,%s\n", i, i, tag(i))
	}
	return b.String()
}

// [REQ-883]
// The one measurement: -idn.rows (default 30000) records, one in ten changed and one in a hundred new, with the five levels of context keys.
// It asserts nothing, so it runs only when -idn.rows is given (go test -args -idn.rows=30000).
func TestIdnMeasureTheIdentificationOfARunWithAChangeOfOneInTen(t *testing.T) {
	if !idnRowsGiven() {
		t.Skip("the measurement asserts nothing and runs only when -idn.rows is given (ADR-0108 measures it by hand)")
	}
	n := *idnRows
	_, took, counts := idnScaled(t, n, *idnSize, false)
	t.Logf("%d records, %d changed or new: %v, %+v", n, n/10+n/100, took, counts)
}

// idnClock tells where the time of the units went: the time from one statement to the next is the first one's.
type idnClock struct {
	spent map[string]time.Duration
	plans map[string]string
	last  string
	at    time.Time
}

func (c *idnClock) idnHook(tx *sql.Tx, what, query string, args []any) {
	if _, seen := c.plans[what]; !seen && (what == "copy the keys" || what == "make the slots") {
		var lines []string
		if rows, err := tx.Query("EXPLAIN (COSTS OFF) "+query, args...); err == nil {
			for rows.Next() {
				var line string
				_ = rows.Scan(&line)
				lines = append(lines, line)
			}
			_ = rows.Close()
		}
		c.plans[what] = strings.Join(lines, "\n")
	}
	now := pgingestrig.IdnNow.Now()
	if c.last != "" {
		c.spent[c.last] += now.Sub(c.at)
		if now.Sub(c.at) > 2*time.Second {
			fmt.Printf("slow: %s %v\n", c.last, now.Sub(c.at))
		}
	}
	c.last, c.at = what, now
}

func (c *idnClock) idnReport() string {
	var names []string
	for k := range c.spent {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool { return c.spent[names[i]] > c.spent[names[j]] })
	var b strings.Builder
	for _, k := range names {
		fmt.Fprintf(&b, "%s: %v\n", k, c.spent[k].Round(time.Millisecond))
	}
	for k, p := range c.plans {
		fmt.Fprintf(&b, "plan of %s:\n%s\n", k, p)
	}
	return b.String()
}
