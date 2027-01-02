package pgingest

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The ids of the groups of a round (ADR-0266 decision 3, the statements of identify_assign.go): the ranks one after another, each in passes over the groups of the
// round until a pass gives none, and then the ids of the keys of the groups that no candidate stands for.

// rank is a unit of a pass of the rank over a range of groups. A rank with no candidate is passed over.
func (r *identRun) rank(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	if st.Cur == 0 {
		n, err := r.scanInt(ctx, tx, "see whether a rank has candidates", r.q("SELECT count(*) FROM (SELECT 1 FROM {cand} WHERE round_no = {R} AND rank = $1 LIMIT 1) x"), st.Rank)
		if err != nil {
			return err
		}
		if n == 0 {
			return r.nextRank(ctx, tx)
		}
	}
	hi, last, err := r.groupRange(ctx, tx)
	if err != nil {
		return err
	}
	n, err := r.exec(ctx, tx, "give the groups their ids", r.q(takeSQL), st.Cur, hi, st.Rank)
	if err != nil {
		return err
	}
	st.Changed += n
	if !last {
		st.Cur = hi
		return nil
	}
	if st.Changed > 0 {
		st.Cur, st.Changed = 0, 0
		return r.analyze(ctx, tx, pgschema.TableCalcGroup)
	}
	return r.nextRank(ctx, tx)
}

// nextRank goes on to the next rank, and after the last to the new ids.
func (r *identRun) nextRank(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	st.Cur, st.Changed, st.Rank = 0, 0, st.Rank+1
	if st.Rank > rankClosed {
		st.Phase = phaseFresh
		return r.analyze(ctx, tx, pgschema.TableCalcGroup)
	}
	return nil
}

// fresh is a unit of the ids of the keys for the groups of a range that have no id.
func (r *identRun) fresh(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	hi, last, err := r.groupRange(ctx, tx)
	if err != nil {
		return err
	}
	if _, err := r.exec(ctx, tx, "give the new groups their ids", r.q(freshSQL), st.Cur, hi); err != nil {
		return err
	}
	if !last {
		st.Cur = hi
		return nil
	}
	st.Phase, st.Cur = phaseDecide, 0
	return r.analyze(ctx, tx, pgschema.TableCalcGroup)
}
