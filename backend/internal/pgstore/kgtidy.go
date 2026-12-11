package pgstore

import (
	"context"
	"database/sql"
	"strings"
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

// tidyCounts are what a store has cleaned: the cleanings that were done after a large apply, those that failed, and the statements they took
// (tests read them: a KG has hundreds of tables, most of them empty).
type tidyCounts struct {
	done, failed, statements atomic.Int64
}

// tidyAfterBigApply cleans the tables of the KG when an apply that was done had more than one chunk.
func (s *Store) tidyAfterBigApply(ctx context.Context, a *kgAccess, out graph.StagedProgress) {
	if out.State != graph.StagedDone || out.ChunkCount < bigApplyChunks {
		return
	}
	if err := s.tidyTables(ctx, a); err != nil {
		s.tidy.failed.Add(1)
		return
	}
	s.tidy.done.Add(1)
}

// tidyBatch is how many tables that have no page one statement cleans.
const tidyBatch = 200

// tidyTables vacuums and analyzes every table of the storage schema of the KG (ADR-0211). A table that has pages (or, for a
// partitioned one, a partition that has) is cleaned by a statement of its own, so that the time limit of the bulk role holds for
// each. The tables that have no page, which are most of the hundreds of a KG (a type with no objects) and take no time, are cleaned
// together, tidyBatch to a statement, which is one round trip for each of them before.
func (s *Store) tidyTables(ctx context.Context, a *kgAccess) error {
	schema := a.rec.Schema()
	var full, empty []string
	err := a.sh.tx(ctx, RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT c.relname, CASE c.relkind WHEN 'r' THEN pg_relation_size(c.oid) > 0
				ELSE EXISTS (SELECT 1 FROM pg_partition_tree(c.oid) t WHERE t.isleaf AND pg_relation_size(t.relid) > 0) END
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relkind IN ('r', 'p') AND NOT c.relispartition ORDER BY c.relname`, schema)
		if err != nil {
			return dbErr(err, "list the tables to clean")
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var name string
			var pages bool
			if err := rows.Scan(&name, &pages); err != nil {
				return dbErr(err, "read a table to clean")
			}
			if pages {
				full = append(full, a.t(name))
			} else {
				empty = append(empty, a.t(name))
			}
		}
		return dbErr(rows.Err(), "list the tables to clean")
	})
	if err != nil {
		return err
	}
	for _, table := range full {
		if err := s.tidyStatement(ctx, a, table); err != nil {
			return err
		}
	}
	for len(empty) > 0 {
		n := min(tidyBatch, len(empty))
		if err := s.tidyStatement(ctx, a, strings.Join(empty[:n], ", ")); err != nil {
			return err
		}
		empty = empty[n:]
	}
	return nil
}

// tidyStatement vacuums and analyzes the tables, a list of names that are already qualified, in one statement.
func (s *Store) tidyStatement(ctx context.Context, a *kgAccess, tables string) error {
	s.tidy.statements.Add(1)
	return a.sh.pool.ExecOutsideTx(ctx, pgconn.RoleBulk, "VACUUM (ANALYZE) "+tables)
}
