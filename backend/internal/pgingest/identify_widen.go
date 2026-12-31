package pgingest

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The records that share a key with a record of the run are records of the run (ADR-0266 decision 9): a refusal and a join are told only of records the run reads. The
// records of the run are read a range at a time and each adds the records that hold one of its keys, which are read in their turn, so no unit reads more than its range and
// what shares a key with it. A record the run was given starts this with a key that has no line in the index (a key that is nobody's has none: who claims it is judged again),
// or with a record of two keys or more that is not kept with it (which may join): a key with a line that a record of one key gives joins nothing, and every record under
// one parent has such a key.
// Only keys without a parent are followed here.

// widenFromSQL are the keys of the records of a range the run was given that have no line or are new to a record that can join.
const widenFromSQL = "SELECT DISTINCT k.type_no, k.sig_hash FROM {rec} c CROSS JOIN LATERAL (SELECT y.type_no, y.sig_hash, y.feed_no FROM {key} y " +
	"WHERE y.rid = c.rid AND y.anc_types IS NULL AND NOT y.held OFFSET 0) k WHERE c.rid > $1 AND c.rid <= $2 " +
	"AND (NOT EXISTS (SELECT 1 FROM {okey} l WHERE l.type_no = k.type_no AND l.ctx_no = 0 AND l.sig_hash = k.sig_hash) " +
	"OR (EXISTS (SELECT 1 FROM {key} o WHERE o.rid = c.rid AND o.feed_no = k.feed_no AND o.sig_hash <> k.sig_hash) " +
	"AND NOT EXISTS (SELECT 1 FROM {rkey} x WHERE x.src_no = c.src_no AND x.dataset_no = c.dataset_no AND x.key = c.key AND x.feed_no = k.feed_no AND x.sig_hash = k.sig_hash)))"

// widenOldSQL are the kept keys of the records of a range that they give no more (a changed or closed record): what they shared them with is judged again without them, so
// that a key that was nobody's goes back to the one that is left to claim it.
const widenOldSQL = "SELECT y.type_no, y.sig_hash FROM {rec} c CROSS JOIN LATERAL (SELECT y.type_no, y.sig_hash, y.feed_no FROM {rkey} y " +
	"WHERE y.src_no = c.src_no AND y.dataset_no = c.dataset_no AND y.key = c.key AND y.anc_types IS NULL OFFSET 0) y WHERE c.rid > $1 AND c.rid <= $2 " +
	"AND NOT EXISTS (SELECT 1 FROM {key} k WHERE k.rid = c.rid AND k.feed_no = y.feed_no AND k.sig_hash = y.sig_hash) " +
	"AND (EXISTS (SELECT 1 FROM {rkey} o WHERE o.src_no = c.src_no AND o.dataset_no = c.dataset_no AND o.key = c.key AND o.feed_no = y.feed_no AND o.sig_hash <> y.sig_hash) " +
	"OR NOT EXISTS (SELECT 1 FROM {okey} l WHERE l.type_no = y.type_no AND l.ctx_no = 0 AND l.sig_hash = y.sig_hash))"

// widenOnSQL are the kept keys of the records of a range that were added.
const widenOnSQL = "SELECT DISTINCT k.type_no, k.sig_hash FROM {rec} c CROSS JOIN LATERAL (SELECT y.type_no, y.sig_hash FROM {rkey} y " +
	"WHERE y.src_no = c.src_no AND y.dataset_no = c.dataset_no AND y.key = c.key AND y.anc_types IS NULL OFFSET 0) k WHERE c.rid > $1 AND c.rid <= $2"

// widenSQL adds the records that hold a key of seed.
const widenSQL = "WITH seed AS MATERIALIZED ({seed}), u AS (SELECT DISTINCT x.src_no, x.dataset_no, x.key FROM seed s CROSS JOIN LATERAL (SELECT y.src_no, y.dataset_no, y.key " +
	"FROM {rkey} y WHERE y.type_no = s.type_no AND y.sig_hash = s.sig_hash AND y.anc_types IS NULL AND y.src_no = ANY({sources}) OFFSET 0) x) " +
	"INSERT INTO {rec} (src_no, dataset_no, key, fields, raw_hash, decl_rev, opened_seq, fate, why) " +
	"SELECT w.src_no, w.dataset_no, w.key, w.fields, w.raw_hash, w.decl_rev, w.opened_seq, w.fate, {UNSOLVED} FROM u " +
	"CROSS JOIN LATERAL (SELECT z.* FROM {raw} z WHERE z.src_no = u.src_no AND z.dataset_no = u.dataset_no AND z.key = u.key OFFSET 0) w " +
	"JOIN {ds} d ON d.dataset_no = w.dataset_no AND d.decl_rev = w.decl_rev " +
	"WHERE NOT EXISTS (SELECT 1 FROM {rec} c WHERE c.src_no = u.src_no AND c.dataset_no = u.dataset_no AND c.key = u.key) ON CONFLICT (src_no, dataset_no, key) DO NOTHING"

// widenRange adds the records that share a key with a record of the range (lo, hi], starting from the keys of seed.
func (r *identRun) widenRange(ctx context.Context, tx *sql.Tx, seed string, lo, hi int64) error {
	query := r.q(strings.NewReplacer("{rkey}", r.t(pgschema.TableRecordKey), "{raw}", r.t(pgschema.TableRawRecord), "{ds}", pgschema.TableSourceDataset,
		"{sources}", r.planSources(), "{UNSOLVED}", strconv.Itoa(int(whyUnresolved))).Replace(strings.Replace(widenSQL, "{seed}", seed, 1)))
	added, err := r.exec(ctx, tx, "add the records that share a key with a changed one", query, lo, hi)
	r.st.Widened += added
	r.st.Counts.Seeded += added
	return err
}

// widen is a unit that looks, for a range of the records the run has added, for the records that share a key with them, and says whether there was such a range.
func (r *identRun) widen(ctx context.Context, tx *sql.Tx) (bool, error) {
	st := r.st
	st.Wide = max(st.Wide, st.Cur2)
	if st.Widened == 0 {
		return false, nil
	}
	last, err := r.scanInt(ctx, tx, "read the last record", "SELECT max(rid) FROM "+r.t(pgschema.TableCalcRecord))
	if err != nil || int64(last) <= st.Wide {
		return false, err
	}
	hi := min(st.Wide+int64(st.Size), int64(last))
	if err := r.widenRange(ctx, tx, widenOnSQL, st.Wide, hi); err != nil {
		return false, err
	}
	st.Wide = hi
	return true, nil
}
