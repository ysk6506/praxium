package pgingestrig

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

// rclOperatingPlan is a hook that asks each statement how it went in the plan the server chooses (EXPLAIN ANALYZE in a savepoint that is
// rolled back) and keeps, for each statement, the most a unit read of each table into p. Unlike idnHook it leaves the planner as it is: the
// joins and the reads of whole tables a small table invites are what this world holds (with a table of a few pages the planner read the
// bindings from the start for each end, the square of the ends, which rclRowsPerEnd catches).
func RclOperatingPlan(p *IdnPlans) func(tx *sql.Tx, what, query string, args []any) {
	return func(tx *sql.Tx, what, query string, args []any) {
		if strings.HasPrefix(strings.TrimSpace(query), "SET ") {
			return
		}
		if _, err := tx.Exec("SAVEPOINT rcl_plan"); err != nil {
			panic(err)
		}
		defer func() {
			if _, err := tx.Exec("ROLLBACK TO SAVEPOINT rcl_plan"); err != nil {
				panic(err)
			}
		}()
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
}
