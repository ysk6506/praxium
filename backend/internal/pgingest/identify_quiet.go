package pgingest

import (
	"context"
	"database/sql"
	"strings"
)

// A record that reaches nothing (ADR-0266 decision 9) needs neither the marking of what its changed keys reach (identify_scope.go) nor the widening by its keys
// (identify_widen.go): both only follow another record that holds one of its keys, the other key of a decision, or something besides the record on an object it stands on.
// Most records whose own value of a key changed are like that, so a range looks for the ones that are not first, and the two statements read those alone.

// loudSQL gives the records of the range ($4, $5] that may reach something, as the text of an array. A record is one when a key it gives or gave is under a parent (the
// parent is not looked for here: such a record is judged by the two statements), is the key of a decision or is held by another record, or when an object it stands on
// (the one it is bound to, the ones its keys stand for and make the id of, the one it was under before a merge) has something besides it.
const loudSQL = "WITH " + decisionsSQL + ", " +
	"r AS MATERIALIZED (SELECT c.rid, c.src_no, c.dataset_no, c.key FROM {rec} c WHERE c.rid > $4 AND c.rid <= $5), " +
	"k AS MATERIALIZED (SELECT r.rid, r.src_no, r.dataset_no, r.key, y.type_no, y.sig_hash, y.cand_ref, NULL::bigint AS before_no, y.anc_types IS NOT NULL AS under " +
	"FROM r CROSS JOIN LATERAL (SELECT y.type_no, y.sig_hash, y.cand_ref, y.anc_types FROM {key} y WHERE y.rid = r.rid OFFSET 0) y " +
	"UNION SELECT r.rid, r.src_no, r.dataset_no, r.key, y.type_no, y.sig_hash, y.cand_ref, y.before_no, y.ctx_no IS DISTINCT FROM 0 " +
	"FROM r CROSS JOIN LATERAL (SELECT y.type_no, y.ctx_no, y.sig_hash, y.cand_ref, y.before_no FROM {rkey} y " +
	"WHERE y.src_no = r.src_no AND y.dataset_no = r.dataset_no AND y.key = r.key OFFSET 0) y), " +
	"shared AS MATERIALIZED (SELECT k.rid FROM k WHERE k.under OR (SELECT true FROM dec e WHERE e.type_no = k.type_no AND e.own = k.sig_hash LIMIT 1) " +
	"OR (SELECT true FROM {rkey} x WHERE x.type_no = k.type_no AND x.ctx_no = 0 AND x.sig_hash = k.sig_hash AND (x.src_no, x.dataset_no, x.key) <> (k.src_no, k.dataset_no, k.key) LIMIT 1)), " +
	"o AS (SELECT k.rid, k.src_no, k.dataset_no, k.key, v.obj FROM k CROSS JOIN LATERAL (VALUES " +
	"((SELECT l.obj_no FROM {okey} l WHERE l.type_no = k.type_no AND l.ctx_no = 0 AND l.sig_hash = k.sig_hash LIMIT 1)), " +
	"((SELECT w.obj_no FROM {obj} w WHERE w.ref = k.cand_ref LIMIT 1)), (k.before_no)) v(obj) WHERE v.obj IS NOT NULL AND NOT EXISTS (SELECT 1 FROM shared s WHERE s.rid = k.rid) " +
	"UNION SELECT r.rid, r.src_no, r.dataset_no, r.key, h.obj FROM r CROSS JOIN LATERAL (SELECT x.target_no AS obj FROM {rref} x " +
	"WHERE x.src_no = r.src_no AND x.dataset_no = r.dataset_no AND x.key = r.key AND x.role = {IDENT} AND x.state = {FOUND} AND x.target_no IS NOT NULL OFFSET 0) h) " +
	"SELECT '{' || COALESCE(string_agg(q.rid::text, ','), '') || '}' FROM (SELECT rid FROM shared UNION SELECT o.rid FROM o WHERE {OTHERS}) q"

// loud gives the records of the range (lo, hi] that may reach something, as an array; none is "{}".
func (r *identRun) loud(ctx context.Context, tx *sql.Tx, lo, hi int64) (string, error) {
	query := r.scopeQuery(strings.Replace(loudSQL, "{OTHERS}", othersOnObject("o"), 1))
	const what = "find the records that may reach something"
	args := append(r.decisionArrays(), lo, hi)
	r.saw(tx, what, query, args...)
	var rids string
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&rids); err != nil {
		return "", dbErr(err, what)
	}
	return rids, nil
}
