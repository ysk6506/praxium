package pgingestrig

import (
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"sort"
	"strings"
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
	p.Keep(what, idnExplain(tx, what, query, args, "idn_plan", true))
}

// Keep holds what a unit read of each table to the most that a unit of the same statement read before.
func (p *IdnPlans) Keep(what string, read *IdnRead) {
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

// idnExplain asks for the plan of a statement in a savepoint that is rolled back, and gives the rows that it read of each table. With
// steer the planner is asked for the kind of plan that wins in a table of millions of rows.
func idnExplain(tx *sql.Tx, what, query string, args []any, savepoint string, steer bool) *IdnRead {
	if _, err := tx.Exec("SAVEPOINT " + savepoint); err != nil {
		panic(err)
	}
	defer func() {
		if _, err := tx.Exec("ROLLBACK TO SAVEPOINT " + savepoint); err != nil {
			panic(err)
		}
	}()
	// the tables of the test are small enough for a hash or a merge join over a whole table to cost less than an index; the tables of a run
	// of millions of records are read by their indexes, so the plan is asked for the kind that wins there (ADR-0121; the plan of the
	// questions that the statistics give is held by TestIdnTheQuestionsOfARoundAreReadByTheirIndexWithTheStatisticsTheRunGivesThePlanner)
	if steer {
		for _, set := range []string{"SET LOCAL enable_hashjoin = off", "SET LOCAL enable_mergejoin = off", "SET LOCAL enable_seqscan = off"} {
			if _, err := tx.Exec(set); err != nil {
				panic(err)
			}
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
	for _, t := range top {
		idnWalk(read, t.Plan)
	}
	return read
}

// idnWalk adds the rows that a node of a plan and the nodes under it read to read.
func idnWalk(read *IdnRead, node map[string]any) {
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
				idnWalk(read, m)
			}
		}
	}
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
		idnCheckRows(t, what, read, small[what], most, growth)
		whole := map[string]bool{}
		for _, scan := range read.Scans {
			if table, ok := strings.CutPrefix(scan, "Seq Scan on "); ok && read.Rows[table] > most && !whole[table] {
				whole[table] = true
				t.Errorf("%s reads the whole of %s", what, table)
			}
		}
		if idnVerbose() {
			var before map[string]float64
			if p := small[what]; p != nil {
				before = p.Rows
			}
			t.Logf("%s: rows read by a unit, the larger source %v, the smaller one %v", what, read.Rows, before)
		}
	}
}

// idnCheckRows holds the rows of each table that a unit read to the most a unit may read and to what the same unit read in the smaller source
// (before, which is nil when the smaller source had no such unit).
func idnCheckRows(t TB, what string, read, before *IdnRead, most, growth float64) {
	t.Helper()
	for table, n := range read.Rows {
		// a unit reads, for each of its records, the keys of five feeds and the parents of each (up to four): 40 rows a record
		if n > most {
			t.Errorf("%s reads %v rows of %s, more than the %v a unit may read", what, n, table, most)
		}
		if before != nil && n > growth*before.Rows[table]+50 {
			t.Errorf("%s reads %v rows of %s in the larger source and %v in the smaller one", what, n, table, before.Rows[table])
		}
	}
}

// idnVerbose says whether the test binary was started with -v, as testing.Verbose does (the rig does not import testing).
func idnVerbose() bool {
	f := flag.Lookup("test.v")
	return f != nil && f.Value.String() != "false"
}
