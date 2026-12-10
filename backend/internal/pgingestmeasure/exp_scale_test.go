package pgingestmeasure

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
)

// the statements that read what the records share, by what they say they do: all eight of the rules that read
var expSharedWhats = []string{
	"the objects the records were bound to", "the records that made the links that start at an object to retire", "the records that made the links that end at an object to retire",
	"the records that read an end key the records had", "the records that read an end key the records give", "the records of the links that compete for a start",
	"the records of the links that compete for an end", "the objects that claim the same identifiers",
}

// expReadsInto adds up, for each statement of the expansion (by what it says it does), the rows it read in every unit: the rows each
// relation gave, with the loops counted. The statement is run in a savepoint that is rolled back, and then runs for good.
func expReadsInto(total map[string]float64) func(tx *sql.Tx, what, query string, args []any) {
	return func(tx *sql.Tx, what, query string, args []any) {
		if _, err := tx.Exec("SAVEPOINT exp_plan"); err != nil {
			panic(err)
		}
		defer func() {
			if _, err := tx.Exec("ROLLBACK TO SAVEPOINT exp_plan"); err != nil {
				panic(err)
			}
		}()
		// the tables of the test are a few pages, which a scan reads whole each time; the tables of a run of millions of records are read by
		// their indexes, so the plan is asked for the indexes where there are some (a table without the index is still scanned)
		if _, err := tx.Exec("SET LOCAL enable_seqscan = off"); err != nil {
			panic(err)
		}
		var doc []byte
		if err := tx.QueryRow("EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, FORMAT JSON) "+query, args...).Scan(&doc); err != nil {
			panic(fmt.Sprintf("%s: %v", what, err))
		}
		var top []struct{ Plan map[string]any }
		if err := json.Unmarshal(doc, &top); err != nil {
			panic(err)
		}
		var walk func(map[string]any)
		walk = func(node map[string]any) {
			if _, ok := node["Relation Name"].(string); ok {
				actual, _ := node["Actual Rows"].(float64)
				loops, _ := node["Actual Loops"].(float64)
				removed, _ := node["Rows Removed by Filter"].(float64)
				total[what] += (actual + removed) * loops
			}
			if kids, ok := node["Plans"].([]any); ok {
				for _, k := range kids {
					if m, ok := k.(map[string]any); ok {
						walk(m)
					}
				}
			}
		}
		for _, p := range top {
			walk(p.Plan)
		}
	}
}

// expRowsRead is the rows each statement of the expansion read in all its units, for a unit of size records.
func expRowsRead(t *testing.T, m, size int) (map[string]float64, ingest.ExpandCounts) {
	t.Helper()
	s, l := pgingestrig.ExpShared(t, m)
	total := map[string]float64{}
	s.E.St.ExpTest = &pgingest.ExpHook{Seen: expReadsInto(total)}
	counts, err := ingest.RunExpand(s.E.Ctx, s.E.St, l, ingest.ExpandStart{Rows: size, Cards: pgingestrig.ExpCards(), Feeds: pgingestrig.ExpFeeds(s)})
	if err != nil {
		t.Fatal(err)
	}
	return total, counts
}

// [REQ-899]
func TestExpWhatManyRecordsOfARunShareIsReadOnceForAUnitSoTheRowsReadGoWithTheNumberOfRecords(t *testing.T) {
	const m = 100
	// a unit of fifty records is smaller than the records that share what is read, and one unit holds everything
	for _, size := range []int{50, 100 * m} {
		small, counts := expRowsRead(t, m, size)
		big, bigCounts := expRowsRead(t, 3*m, size)
		if counts.KeyRecords != 2*m || counts.LimitRecords != 2*m || counts.RetireRecords != 2*m || counts.ClaimObjects != m || counts.Retiring != 1 || counts.OldObjects != 3 {
			t.Errorf("a unit of %d, %d records: %+v", size, m, counts)
		}
		if bigCounts.KeyRecords != 6*m || bigCounts.LimitRecords != 6*m || bigCounts.RetireRecords != 6*m || bigCounts.ClaimObjects != 3*m || bigCounts.Retiring != 1 || bigCounts.OldObjects != 3 {
			t.Errorf("a unit of %d, %d records: %+v", size, 3*m, bigCounts)
		}
		for _, what := range expSharedWhats {
			a, b := small[what], big[what]
			t.Logf("a unit of %d, %s: %d records %.0f rows, %d records %.0f rows", size, what, m, a, 3*m, b)
			if a < m || b < 3*m {
				t.Errorf("a unit of %d, %s: read %.0f and %.0f rows, fewer than the records that share what is read", size, what, a, b)
			}
			if b > 3.4*a {
				t.Errorf("a unit of %d, %s: %.0f rows for %d records and %.0f for %d: more than three times as many", size, what, a, m, b, 3*m)
			}
		}
	}
}
