package pgstore

import (
	"context"
	"database/sql"
	"sync/atomic"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The cleaning after a large apply (REQ-622). An apply that took more than one chunk wrote a large part of the tables, so the
// autovacuum would come late and the planner would work from statistics of before. When its last chunk is committed the tables of
// the KG's storage schema are vacuumed and analyzed, outside a transaction (VACUUM cannot run in one) with the limits of the bulk
// role. The apply is over by then: a clean that fails is counted and does not fail it, and the autovacuum does the work later.

// bigApplyChunks is how many chunks an apply has to take to be a large one: a small apply is one chunk.
const bigApplyChunks = 2

// tidied counts the cleanings that were done after a large apply, and tidyFailed those that failed.
var tidied, tidyFailed atomic.Int64

// tidyAfterBigApply cleans the tables of the KG when an apply that was done had more than one chunk.
func (s *Store) tidyAfterBigApply(ctx context.Context, a *kgAccess, out graph.StagedProgress) {
	if out.State != graph.StagedDone || out.ChunkCount < bigApplyChunks {
		return
	}
	if err := s.tidyTables(ctx, a); err != nil {
		tidyFailed.Add(1)
		return
	}
	tidied.Add(1)
}

// tidyTables vacuums and analyzes every table of the storage schema of the KG, one statement for each.
func (s *Store) tidyTables(ctx context.Context, a *kgAccess) error {
	schema := a.rec.Schema()
	var tables []string
	err := a.sh.tx(ctx, RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relkind IN ('r', 'p') AND NOT c.relispartition ORDER BY c.relname`, schema)
		if err != nil {
			return dbErr(err, "list the tables to clean")
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return dbErr(err, "read a table to clean")
			}
			tables = append(tables, name)
		}
		return dbErr(rows.Err(), "list the tables to clean")
	})
	if err != nil {
		return err
	}
	for _, name := range tables {
		if err := a.sh.pool.ExecOutsideTx(ctx, pgconn.RoleBulk, "VACUUM (ANALYZE) "+a.t(name)); err != nil {
			return err
		}
	}
	return nil
}
