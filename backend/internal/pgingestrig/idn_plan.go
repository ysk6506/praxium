package pgingestrig

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"sort"
	"strings"
	"testing"
)

var IdnNow = kernel.SystemClock{}

// idnPlace is what a statement read: the rows each relation gave (with the loops counted), the scans in words.
type IdnRead struct {
	Rows  map[string]float64
	Scans []string
}

// idnPlans keeps, for each statement of the run (by what it says it does), the most that one unit of it read.
type IdnPlans struct {
	Most map[string]*IdnRead
	Seen int
}

func (p *IdnPlans) IdnHook(tx *sql.Tx, what, query string, args []any) {
	if strings.HasPrefix(strings.TrimSpace(query), "SET ") {
		return
	}
	if _, err := tx.Exec("SAVEPOINT idn_plan"); err != nil {
		panic(err)
	}
	defer func() {
		if _, err := tx.Exec("ROLLBACK TO SAVEPOINT idn_plan"); err != nil {
			panic(err)
		}
	}()
	// the tables of the test are small enough for a hash or a merge join over a whole table to cost less than an index; the tables of a run
	// of millions of records are read by their indexes, so the plan is asked for the kind that wins there (ADR-0121; the plan of the
	// questions that the statistics give is held by TestIdnTheQuestionsOfARoundAreReadByTheirIndexWithTheStatisticsTheRunGivesThePlanner)
	for _, set := range []string{"SET LOCAL enable_hashjoin = off", "SET LOCAL enable_mergejoin = off", "SET LOCAL enable_seqscan = off"} {
		if _, err := tx.Exec(set); err != nil {
			panic(err)
		}
	}
	var doc []byte
	if err := tx.QueryRow("EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, FORMAT JSON) "+query, args...).Scan(&doc); err != nil {
		panic(fmt.Sprintf("%s: %v", what, err))
	}
	var top []struct{ Plan map[string]any }
	if err := json.Unmarshal(doc, &top); err != nil {
		panic(err)
	}
	read := &IdnRead{Rows: map[string]float64{}}
	var walk func(map[string]any)
	walk = func(node map[string]any) {
		if name, ok := node["Relation Name"].(string); ok {
			actual, _ := node["Actual Rows"].(float64)
			loops, _ := node["Actual Loops"].(float64)
			removed, _ := node["Rows Removed by Filter"].(float64)
			read.Rows[name] += (actual + removed) * loops
			read.Scans = append(read.Scans, fmt.Sprintf("%v on %s", node["Node Type"], name))
		}
		if kids, ok := node["Plans"].([]any); ok {
			for _, k := range kids {
				if m, ok := k.(map[string]any); ok {
					walk(m)
				}
			}
		}
	}
	for _, t := range top {
		walk(t.Plan)
	}
	p.Seen++
	old := p.Most[what]
	if old == nil {
		p.Most[what] = read
		return
	}
	for table, n := range read.Rows {
		if n > old.Rows[table] {
			old.Rows[table] = n
		}
	}
	old.Scans = append(old.Scans, read.Scans...)
}

// idnCheckReads holds what a unit of the second run read, in the larger source, to what the same unit read in the smaller one.
func IdnCheckReads(t TB, small, large map[string]*IdnRead, most, growth float64) {
	t.Helper()
	var whats []string
	for what := range large {
		whats = append(whats, what)
	}
	sort.Strings(whats)
	for _, what := range whats {
		read := large[what]
		for table, n := range read.Rows {
			// a unit reads, for each of its records, the keys of five feeds and the parents of each (up to four): 40 rows a record
			if n > most {
				t.Errorf("%s reads %v rows of %s, more than the %v a unit may read", what, n, table, most)
			}
			if before, ok := small[what]; ok && n > growth*before.Rows[table]+50 {
				t.Errorf("%s reads %v rows of %s in the larger source and %v in the smaller one", what, n, table, before.Rows[table])
			}
		}
		whole := map[string]bool{}
		for _, scan := range read.Scans {
			if table, ok := strings.CutPrefix(scan, "Seq Scan on "); ok && read.Rows[table] > most && !whole[table] {
				whole[table] = true
				t.Errorf("%s reads the whole of %s", what, table)
			}
		}
		if testing.Verbose() {
			var before map[string]float64
			if p, ok := small[what]; ok {
				before = p.Rows
			}
			t.Logf("%s: rows read by a unit, the larger source %v, the smaller one %v", what, read.Rows, before)
		}
	}
}
