package pgobserve

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// What the store forgets (observe.Keeper, ADR-0219): the rows of a KG that is gone and the rows that are older than the retention. The tables grow without
// bound and a KG is not a foreign key of them (a KG is deleted in steps and the rows would go in one statement, longer than a transaction may take), so a
// delete is a chain of batches, each its own transaction and well inside the limits of the applier (ADR-0209).

var _ observe.Keeper = (*Store)(nil)

const (
	// forgetBatch is how many rows one transaction deletes.
	forgetBatch = 10000
	// pruneBatches is how many batches one call of Prune does: 500 of them are five million rows, and a call that stops there says that there may be more.
	pruneBatches = 500
)

// kgTables are the tables of the store that have the id of a KG.
var kgTables = []string{"metric_point", "health_state", "health_transition", "objective_judgement"}

// KGsKept implements observe.Keeper. The id of a KG leads the key of every table, so the ids are found by hopping from one to the next and not by reading the
// rows.
func (s *Store) KGsKept(ctx context.Context) ([]string, error) {
	seen := map[string]bool{}
	for _, table := range kgTables {
		err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
			rows, err := tx.QueryContext(ctx, `WITH RECURSIVE k AS (SELECT min(kg_id) AS kg FROM `+table+`
				UNION ALL SELECT (SELECT min(kg_id) FROM `+table+` WHERE kg_id > k.kg) FROM k WHERE k.kg IS NOT NULL) SELECT kg FROM k WHERE kg IS NOT NULL`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var kg string
				if err := rows.Scan(&kg); err != nil {
					return err
				}
				seen[kg] = true
			}
			return rows.Err()
		})
		if err != nil {
			return nil, pgconn.DBErr(err, "list the KGs the observability holds")
		}
	}
	out := make([]string, 0, len(seen))
	for kg := range seen {
		out = append(out, kg)
	}
	slices.Sort(out)
	return out, nil
}

// batches runs a statement that deletes at most forgetBatch rows (its $1.. are args, the last argument being the limit it is given) until it deletes fewer,
// or max batches were run (0 is no limit). It says how many rows it deleted and whether it stopped for the limit of batches.
func (s *Store) batches(ctx context.Context, max int, query string, args ...any) (int64, bool, error) {
	var total int64
	for i := 0; max == 0 || i < max; i++ {
		if err := ctx.Err(); err != nil {
			return total, false, err
		}
		var n int64
		err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
			res, e := tx.ExecContext(ctx, query, append(append([]any(nil), args...), forgetBatch)...)
			if e != nil {
				return e
			}
			n, e = res.RowsAffected()
			return e
		})
		if err != nil {
			return total, false, pgconn.DBErr(err, "forget rows of the observability")
		}
		total += n
		if n < forgetBatch {
			return total, false, nil
		}
	}
	return total, true, nil
}

// ForgetKG implements observe.Keeper.
func (s *Store) ForgetKG(ctx context.Context, kg string) (int64, error) {
	var total int64
	for _, table := range kgTables {
		n, _, err := s.batches(ctx, 0, `DELETE FROM `+table+` WHERE ctid = ANY(ARRAY(SELECT ctid FROM `+table+` WHERE kg_id = $1 LIMIT $2))`, kg)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// Prune implements observe.Keeper. Each kind of row is cut at its own age by the index of its time; the transitions the alerts have not done are kept.
func (s *Store) Prune(ctx context.Context, now time.Time, keep observe.Retention, doneThrough int64) (int64, bool, error) {
	type cut struct {
		query string
		args  []any
		span  time.Duration
	}
	cuts := []cut{
		{`DELETE FROM metric_point WHERE ctid = ANY(ARRAY(SELECT ctid FROM metric_point WHERE window_start < $1 AND window_kind <> 'version' ORDER BY window_start LIMIT $2))`, nil, keep.Signals},
		{`DELETE FROM metric_point WHERE ctid = ANY(ARRAY(SELECT ctid FROM metric_point WHERE window_start < $1 AND window_kind = 'version' ORDER BY window_start LIMIT $2))`, nil, keep.Quality},
		{`DELETE FROM health_transition WHERE seq = ANY(ARRAY(SELECT seq FROM health_transition WHERE at < $1 AND seq <= $2 ORDER BY at LIMIT $3))`, []any{doneThrough}, keep.Transitions},
		{`DELETE FROM objective_judgement WHERE ctid = ANY(ARRAY(SELECT ctid FROM objective_judgement WHERE at < $1 ORDER BY at LIMIT $2))`, nil, keep.Judgements},
	}
	var total int64
	more := false
	for _, c := range cuts {
		if c.span <= 0 {
			continue
		}
		args := append([]any{micro(now.Add(-c.span))}, c.args...)
		n, stopped, err := s.batches(ctx, pruneBatches, c.query, args...)
		total += n
		more = more || stopped
		if err != nil {
			return total, more, err
		}
	}
	return total, more, nil
}
