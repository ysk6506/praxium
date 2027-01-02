package pgingest

import (
	"context"
	"database/sql"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The records that share a key with a record of the run are records of the run (ADR-0266 decision 9): a refusal and a join are told only of records the run reads. The
// records of the run are read a range at a time and each adds the records that hold one of its keys, which are read in their turn, so no unit reads more than its range and
// what shares a key with it. A record the run was given starts this with a key that has no line in the index (a key that is nobody's has none: who claims it is judged again),
// or with a record of two keys or more that is not kept with it (which may join): a key with a line that a record of one key gives joins nothing, and every record under
// one parent has such a key.
// A new record whose pair is calm and whose set of keys an unchanged record gives joins nothing that record does not (identify_scope.go marks it before): it does not
// widen the run, and the object its keys find is one the run does not read the whole of.
// A key is (type, parent, signature): the signature of a key under a parent is the same under every parent, so the records that share it are those under the same one. The
// parent of a key of the run is the object the index has for it now; a parent this run makes has no record kept under it.

// widenFromSQL are the keys of the records ($1) the run was given that have no line or are new to a record that can join.
const widenFromSQL = "SELECT DISTINCT k.type_no, p.ctx_no, k.sig_hash FROM {rec} c CROSS JOIN LATERAL (SELECT y.type_no, y.sig_hash, y.feed_no, y.anc_types, y.anc_sigs FROM {key} y " +
	"WHERE y.rid = c.rid AND NOT y.held OFFSET 0) k{CHAIN} CROSS JOIN LATERAL (SELECT {PARENT} AS ctx_no) p WHERE c.rid = ANY($1::text::bigint[]) AND p.ctx_no IS NOT NULL " +
	"AND ((SELECT true FROM {okey} l WHERE l.type_no = k.type_no AND l.ctx_no = p.ctx_no AND l.sig_hash = k.sig_hash LIMIT 1) IS NULL " +
	"OR ((SELECT true FROM {key} o WHERE o.rid = c.rid AND o.feed_no = k.feed_no AND o.sig_hash <> k.sig_hash LIMIT 1) " +
	"AND (SELECT true FROM {rkey} x WHERE x.src_no = c.src_no AND x.dataset_no = c.dataset_no AND x.key = c.key AND x.feed_no = k.feed_no AND x.sig_hash = k.sig_hash LIMIT 1) IS NULL " +
	"AND (SELECT true FROM {xkey} s WHERE s.kind = {XSET} AND s.key_no = c.rid * 1024 + k.feed_no AND s.key_hash = ''::bytea LIMIT 1) IS NULL) " +
	// a record that is kept with a key that has no line, which may be nobody's, is judged with everything its other keys are shared with: without the records that hold
	// another value of a key the judgement would find one value and give the key back (a record that waits for its key is read again by a run of any source)
	"OR ((SELECT true FROM {key} n WHERE n.rid = c.rid AND n.feed_no = k.feed_no AND n.sig_hash <> k.sig_hash AND NOT n.held AND (SELECT true FROM {okey} l " +
	"WHERE l.type_no = n.type_no AND l.ctx_no = p.ctx_no AND l.sig_hash = n.sig_hash LIMIT 1) IS NULL LIMIT 1) " +
	"AND (SELECT true FROM {rkey} x WHERE x.src_no = c.src_no AND x.dataset_no = c.dataset_no AND x.key = c.key AND x.feed_no = k.feed_no AND x.sig_hash = k.sig_hash LIMIT 1)))"

// widenOldSQL are the kept keys of the records ($1) that they give no more (a changed or closed record): what they shared them with is judged again without them, so
// that a key that was nobody's goes back to the one that is left to claim it.
const widenOldSQL = "SELECT y.type_no, y.ctx_no, y.sig_hash FROM {rec} c CROSS JOIN LATERAL (SELECT y.type_no, y.ctx_no, y.sig_hash, y.feed_no FROM {rkey} y " +
	"WHERE y.src_no = c.src_no AND y.dataset_no = c.dataset_no AND y.key = c.key OFFSET 0) y WHERE c.rid = ANY($1::text::bigint[]) AND y.ctx_no IS NOT NULL " +
	"AND (SELECT true FROM {key} k WHERE k.rid = c.rid AND k.feed_no = y.feed_no AND k.sig_hash = y.sig_hash LIMIT 1) IS NULL " +
	"AND ((SELECT true FROM {rkey} o WHERE o.src_no = c.src_no AND o.dataset_no = c.dataset_no AND o.key = c.key AND o.feed_no = y.feed_no AND o.sig_hash <> y.sig_hash LIMIT 1) " +
	"OR (SELECT true FROM {okey} l WHERE l.type_no = y.type_no AND l.ctx_no = y.ctx_no AND l.sig_hash = y.sig_hash LIMIT 1) IS NULL)"

// widenOnSQL are the kept keys of the records of a range that were added. A record with one key of a feed joins nothing by it beyond those the key brought it in with, so
// only the keys of a feed with two or more are followed: the key of a parent, which every record under it gives, leads to none of them.
const widenOnSQL = "SELECT DISTINCT k.type_no, k.ctx_no, k.sig_hash FROM {rec} c CROSS JOIN LATERAL (SELECT y.type_no, y.ctx_no, y.sig_hash, y.feed_no FROM {rkey} y " +
	"WHERE y.src_no = c.src_no AND y.dataset_no = c.dataset_no AND y.key = c.key OFFSET 0) k WHERE c.rid > $1 AND c.rid <= $2 " +
	"AND (SELECT true FROM {rkey} o WHERE o.src_no = c.src_no AND o.dataset_no = c.dataset_no AND o.key = c.key AND o.feed_no = k.feed_no AND o.sig_hash <> k.sig_hash LIMIT 1)"

// widenSQL are the records that hold a key of seed, and widenFromUSQL their raw records that are not in the run yet.
const (
	widenSQL = "WITH seed AS MATERIALIZED ({seed}), u AS (SELECT DISTINCT x.src_no, x.dataset_no, x.key FROM seed s CROSS JOIN LATERAL (SELECT y.src_no, y.dataset_no, y.key " +
		"FROM {rkey} y WHERE y.type_no = s.type_no AND y.ctx_no = s.ctx_no AND y.sig_hash = s.sig_hash AND y.src_no = ANY({sources}) OFFSET 0) x), "
	widenFromUSQL = "u CROSS JOIN LATERAL (SELECT z.* FROM {raw} z WHERE z.src_no = u.src_no AND z.dataset_no = u.dataset_no AND z.key = u.key OFFSET 0) w"
	widenNewSQL   = "NOT EXISTS (SELECT 1 FROM {rec} c WHERE c.src_no = u.src_no AND c.dataset_no = u.dataset_no AND c.key = u.key)"
)

// widenRange adds the records that share a key with a record of the run, starting from the keys of seed; args say which records the seed reads.
func (r *identRun) widenRange(ctx context.Context, tx *sql.Tx, seed string, args ...any) error {
	// the records are added from the keys the KG keeps: one that keeps none has none to add
	if stored, err := r.hasStored(ctx, tx); !stored || err != nil {
		return err
	}
	chain, parent := "", "0::bigint"
	if r.hasContexts() {
		chain, parent = chainBy(indexedSQL, 1), keyParentSQL()
	}
	seed = strings.NewReplacer("{PARENT}", parent, "{CHAIN}", chain).Replace(seed)
	query := r.q(strings.NewReplacer("{rkey}", r.t(pgschema.TableRecordKey), "{raw}", r.t(pgschema.TableRawRecord),
		"{xkey}", r.t(pgschema.TableCalcXKey), "{XSET}", expNum(xkSettled), "{sources}", r.keySources()).Replace(strings.Replace(widenSQL, "{seed}", seed, 1) +
		r.addRecords(widenFromUSQL, widenNewSQL) + addedSQL))
	added, err := r.added(ctx, tx, "add the records that share a key with a changed one", query, args...)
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
