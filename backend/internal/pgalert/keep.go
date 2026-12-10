package pgalert

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
)

// What the store forgets (alert.Keeper, ADR-0219). The occurrences, members, silences and hand-overs of an issue go with it by their foreign keys, so an issue
// is the unit of a batch; a batch is a few hundred issues, and each is its own transaction.

var _ alert.Keeper = (*Store)(nil)

const (
	// forgetBatch is how many issues one transaction deletes.
	forgetBatch = 500
	// pruneBatches is how many batches one call of Prune does.
	pruneBatches = 200
)

// KGsKept implements alert.Keeper.
func (s *Store) KGsKept(ctx context.Context) ([]string, error) {
	var out []string
	err := s.do(ctx, "list the KGs the alerts hold", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT kg_id FROM alert_issue`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var kg string
			if err := rows.Scan(&kg); err != nil {
				return err
			}
			out = append(out, kg)
		}
		return rows.Err()
	})
	slices.Sort(out)
	return out, err
}

// batches runs a statement that deletes at most forgetBatch issues (its last argument is the limit) until it deletes fewer, or max batches were run.
func (s *Store) batches(ctx context.Context, max int, query string, args ...any) (int64, bool, error) {
	var total int64
	for i := 0; max == 0 || i < max; i++ {
		if err := ctx.Err(); err != nil {
			return total, false, err
		}
		var n int64
		err := s.do(ctx, "forget issues of the alerts", func(tx *sql.Tx) error {
			res, e := tx.ExecContext(ctx, query, append(append([]any(nil), args...), forgetBatch)...)
			if e != nil {
				return e
			}
			n, e = res.RowsAffected()
			return e
		})
		if err != nil {
			return total, false, err
		}
		total += n
		if n < forgetBatch {
			return total, false, nil
		}
	}
	return total, true, nil
}

// ForgetKG implements alert.Keeper.
func (s *Store) ForgetKG(ctx context.Context, kg string) (int64, error) {
	n, _, err := s.batches(ctx, 0, `DELETE FROM alert_issue WHERE issue_id = ANY(ARRAY(SELECT issue_id FROM alert_issue WHERE kg_id = $1 LIMIT $2))`, kg)
	return n, err
}

// Prune implements alert.Keeper: an issue is old when it is resolved and none of its occurrences is open or was resolved after the time.
func (s *Store) Prune(ctx context.Context, resolvedBefore time.Time) (int64, bool, error) {
	return s.batches(ctx, pruneBatches, `DELETE FROM alert_issue WHERE issue_id = ANY(ARRAY(SELECT i.issue_id FROM alert_issue i WHERE i.state = 'resolved'
		AND NOT EXISTS (SELECT 1 FROM alert_occurrence o WHERE o.issue_id = i.issue_id AND (o.resolved_at IS NULL OR o.resolved_at >= $1)) LIMIT $2))`, resolvedBefore.UTC())
}
