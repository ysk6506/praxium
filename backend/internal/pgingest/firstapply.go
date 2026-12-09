package pgingest

import (
	"context"
	"database/sql"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The first apply of a set that was merged with a high risk grade (REQ-220, REQ-418, ADR-0195). The merge writes a row for each source its change reaches; the
// first run of such a source that uses the set waits for its review, whatever way it was started, until a person confirms it. A source that no row names goes on
// with the new set as before.

// RecordFirstApply notes that the sources are reached by the set of a proposal of the grade (R2 or R3). A source that has a row for the set already keeps it.
func (s *Store) RecordFirstApply(ctx context.Context, setNo int64, sources []string, grade, proposalID string, at time.Time) error {
	if grade != "R2" && grade != "R3" {
		return kernel.Errorf(kernel.CodeInvalidValue, "only the grades R2 and R3 hold a first apply, not %q", grade)
	}
	if len(sources) == 0 {
		return nil
	}
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		for _, src := range sources {
			if _, err := tx.ExecContext(ctx, `INSERT INTO definition_first_apply (set_no, source_id, grade, proposal_id, state, created_at)
				VALUES ($1, $2, $3, $4, 'pending', $5) ON CONFLICT (set_no, source_id) DO NOTHING`, setNo, src, grade, proposalID, at.UTC()); err != nil {
				return dbErr(err, "note the first apply of a set")
			}
		}
		return nil
	})
}

// FirstApplyPending says whether the source waits for the review of its first run with a set of a high grade, and the highest grade of the sets it waits for.
func (s *Store) FirstApplyPending(ctx context.Context, source string) (grade string, pending bool, err error) {
	err = s.read(ctx, func(tx *sql.Tx) error {
		var g sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT max(grade) FROM definition_first_apply WHERE source_id = $1 AND state = 'pending'`, source).Scan(&g); err != nil {
			return dbErr(err, "read the first apply of a source")
		}
		grade, pending = g.String, g.Valid
		return nil
	})
	return grade, pending, err
}

// ConfirmFirstApply ends the wait of the source: its run was confirmed by a person, and it applied the newest set, which has the changes of the older ones.
func (s *Store) ConfirmFirstApply(ctx context.Context, source, by string, at time.Time) error {
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE definition_first_apply SET state = 'confirmed', confirmed_at = $2, confirmed_by = $3 WHERE source_id = $1 AND state = 'pending'`,
			source, at.UTC(), by)
		return dbErr(err, "confirm the first apply of a source")
	})
}
