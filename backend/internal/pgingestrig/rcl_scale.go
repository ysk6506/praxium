package pgingestrig

import (
	"database/sql"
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
		p.Keep(what, idnExplain(tx, what, query, args, "rcl_plan", false))
	}
}
