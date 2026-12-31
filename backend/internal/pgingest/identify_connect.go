package pgingest

import (
	"context"
	"database/sql"
	"math"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The joins that are refused (ADR-0266 decision 2.4): two groups that have strong keys of one method with other values are two things, so a record that gives a key of each
// loses the later one. The groups are searched in SQL as they are; then, a range of the groups at a time, Go reads only the groups that have two values of a strong key,
// takes away the refused keys and gives the parts of each group their labels.

// badKeysSQL are the keys of the pairs of the groups of a range of labels that have two values of a strong key: added says that a decision gave the key to the pair, not
// its record.
const badKeysSQL = "WITH {feeds}, pl AS (SELECT l.pid, l.label FROM {label} l WHERE l.round_no = {R} AND l.iter = {F} AND l.label > $1 AND l.label <= $2), " +
	"ks AS (SELECT pl.label, s.pid, s.rid, s.feed_no, s.type_no, s.ctx_no, s.sig_hash, o.model_ord, o.strong, " +
	"(s.ctx_no = 0 AND EXISTS (SELECT 1 FROM {key} k WHERE k.rid = s.rid AND k.feed_no = s.feed_no AND k.key_ord = s.key_ord AND k.anc_types IS NULL AND k.sig_hash <> s.sig_hash)) AS added " +
	"FROM pl CROSS JOIN LATERAL (SELECT x.* FROM {slot} x WHERE x.round_no = {R} AND x.pid = pl.pid OFFSET 0) s " +
	"JOIN kord o ON o.src_no = s.src_no AND o.feed_no = s.feed_no AND o.key_ord = s.key_ord), " +
	"bad AS (SELECT DISTINCT label FROM ks WHERE strong AND NOT added GROUP BY label, type_no, model_ord HAVING count(DISTINCT (ctx_no, sig_hash)) > 1) " +
	"SELECT ks.label, ks.pid, ks.type_no || ':' || ks.ctx_no || ':' || encode(ks.sig_hash, 'hex'), ks.model_ord, ks.strong, ks.added FROM ks JOIN bad ON bad.label = ks.label " +
	"ORDER BY ks.label, ks.pid, ks.model_ord, ks.sig_hash"

// refuseSQL takes the key $2 (type, context and signature) away from the pair $1. The pairs are read one by one by their number: a key that many pairs have would read them
// all once for each of them (the + 0 and the || keep the index of the keys out).
const refuseSQL = "WITH u AS (SELECT pid, split_part(k, ':', 1)::smallint AS type_no, split_part(k, ':', 2)::bigint AS ctx_no, decode(split_part(k, ':', 3), 'hex') AS sig_hash " +
	"FROM unnest($1::text::bigint[], $2::text::text[]) AS t(pid, k)), " +
	"at AS (SELECT y.ctid AS at FROM u CROSS JOIN LATERAL (SELECT x.ctid FROM {slot} x WHERE x.round_no = {R} AND x.pid = u.pid AND x.type_no + 0 = u.type_no " +
	"AND x.ctx_no + 0 = u.ctx_no AND x.sig_hash || ''::bytea = u.sig_hash OFFSET 0) y), " +
	"del AS (DELETE FROM {slot} x WHERE x.ctid = ANY(ARRAY(SELECT at FROM at)) RETURNING x.rid, x.feed_no) " +
	"INSERT INTO {prob} (rid, def_no, field, kind, reason) SELECT DISTINCT rid, "

// claimedSQL takes, from the pairs $1 of the parts $2 of the split groups, the object a line of the index gives for a key when the key that made the id of that object
// went to another part: the object is that part's (ADR-0266 decision 3), and the line is written anew for the object the part gets. Parts of other groups share no key.
const claimedSQL = "WITH u AS (SELECT pid, label FROM unnest($1::text::bigint[], $2::text::bigint[]) AS t(pid, label)), " +
	"m AS MATERIALIZED (SELECT u.label, s.at, s.found_no, k.cand_ref FROM u CROSS JOIN LATERAL (SELECT x.ctid AS at, x.rid, x.feed_no, x.key_ord, x.found_no FROM {slot} x " +
	"WHERE x.round_no = {R} AND x.pid = u.pid OFFSET 0) s CROSS JOIN LATERAL (SELECT y.cand_ref FROM {key} y WHERE y.rid = s.rid AND y.feed_no = s.feed_no " +
	"AND y.key_ord = s.key_ord LIMIT 1) k), " +
	"c AS (SELECT DISTINCT m.at FROM m JOIN {obj} o ON o.obj_no = m.found_no JOIN m other ON other.cand_ref = o.ref AND other.label <> m.label) " +
	"UPDATE {slot} s SET found_no = NULL WHERE s.ctid = ANY(ARRAY(SELECT at FROM c))"

const relabelSQL = "UPDATE {label} l SET label = u.label FROM unnest($1::text::bigint[], $2::text::bigint[]) AS u(pid, label) WHERE l.round_no = {R} AND l.iter = {F} AND l.pid = u.pid"

// connect is a unit of a round: the refused joins of the groups of a range of labels.
func (r *identRun) connect(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	var end sql.NullInt64
	endQuery := r.q("SELECT label FROM {label} WHERE round_no = {R} AND iter = {F} AND label > $1 ORDER BY label OFFSET $2 LIMIT 1")
	r.saw(tx, "connect end", endQuery, st.Cur, st.Size)
	err := tx.QueryRowContext(ctx, endQuery, st.Cur, st.Size).Scan(&end)
	last := isNoRows(err)
	if err != nil && !last {
		return dbErr(err, "find the end of the unit")
	}
	hi := int64(math.MaxInt64)
	if !last {
		hi = end.Int64
	}
	groups, err := r.readBad(ctx, tx, st.Cur, hi)
	if err != nil {
		return err
	}
	if len(groups) > 0 {
		if err := r.split(ctx, tx, groups); err != nil {
			return err
		}
	}
	st.Cur = hi
	if last {
		st.Phase, st.Cur = phaseDecide, 0
	}
	return nil
}

func (r *identRun) split(ctx context.Context, tx *sql.Tx, groups []ingest.JoinGroup) error {
	var pids, keys, relabeled, labels []string
	for _, g := range groups {
		refused, parts := ingest.SplitGroup(g)
		for _, x := range refused {
			pids, keys = append(pids, strconv.FormatInt(x.Pair, 10)), append(keys, x.Key)
		}
		for pid, label := range parts {
			relabeled, labels = append(relabeled, strconv.FormatInt(pid, 10)), append(labels, strconv.FormatInt(label, 10))
		}
	}
	if len(pids) == 0 {
		return nil
	}
	query := r.q(refuseSQL + pgschema.ProblemDefFeedSQL("feed_no") + ", '', '" + pgschema.ProblemIdentityConflict +
		"', 'a key of the record names a thing with another value of a strong key: the key was left out' FROM del")
	if _, err := r.exec(ctx, tx, "take away the keys that would join two things", query, textArray(pids), textArray(keys)); err != nil {
		return err
	}
	if _, err := r.exec(ctx, tx, "label the parts of the groups", r.q(relabelSQL), textArray(relabeled), textArray(labels)); err != nil {
		return err
	}
	_, err := r.exec(ctx, tx, "take back the objects of the keys of other groups", r.q(claimedSQL), textArray(relabeled), textArray(labels))
	return err
}

func (r *identRun) readBad(ctx context.Context, tx *sql.Tx, lo, hi int64) ([]ingest.JoinGroup, error) {
	query := r.q(badKeysSQL)
	r.saw(tx, "read the groups with two strong values", query, lo, hi)
	rows, err := tx.QueryContext(ctx, query, lo, hi)
	if err != nil {
		return nil, dbErr(err, "read the groups with two strong values")
	}
	defer func() { _ = rows.Close() }()
	var out []ingest.JoinGroup
	var at int64 = -1
	for rows.Next() {
		var label int64
		var k ingest.JoinKey
		if err := rows.Scan(&label, &k.Pair, &k.Key, &k.Order, &k.Strong, &k.Added); err != nil {
			return nil, dbErr(err, "read a key of a group")
		}
		if label != at {
			out, at = append(out, ingest.JoinGroup{}), label
		}
		out[len(out)-1].Keys = append(out[len(out)-1].Keys, k)
	}
	return out, dbErr(rows.Err(), "read the groups with two strong values")
}

// widenSQL makes the records that share a key with a record of the run whose set of keys is not the one kept records of the run, and on until none is added: a refusal is
// told only of records the run reads (ADR-0266 decision 9). Only a set of two keys or more can join, and only keys that have no parent are followed here.
const widenSQL = "WITH RECURSIVE seed AS (SELECT k.type_no, k.sig_hash FROM {key} k JOIN {rec} c ON c.rid = k.rid WHERE k.anc_types IS NULL AND NOT k.held " +
	"AND EXISTS (SELECT 1 FROM {key} o WHERE o.rid = k.rid AND o.feed_no = k.feed_no AND o.key_ord <> k.key_ord) " +
	"AND NOT EXISTS (SELECT 1 FROM {rkey} x WHERE x.src_no = c.src_no AND x.dataset_no = c.dataset_no AND x.key = c.key AND x.feed_no = k.feed_no AND x.sig_hash = k.sig_hash)), " +
	"near(type_no, sig_hash) AS (SELECT DISTINCT type_no, sig_hash FROM seed UNION SELECT y.type_no, y.sig_hash FROM near n " +
	"JOIN {rkey} x ON x.type_no = n.type_no AND x.sig_hash = n.sig_hash AND x.anc_types IS NULL " +
	"JOIN {rkey} y ON y.src_no = x.src_no AND y.dataset_no = x.dataset_no AND y.key = x.key AND y.feed_no = x.feed_no AND y.anc_types IS NULL), " +
	"u AS (SELECT DISTINCT x.src_no, x.dataset_no, x.key FROM near n JOIN {rkey} x ON x.type_no = n.type_no AND x.sig_hash = n.sig_hash AND x.anc_types IS NULL " +
	"WHERE x.src_no = ANY({sources})) " +
	"INSERT INTO {rec} (src_no, dataset_no, key, fields, raw_hash, decl_rev, opened_seq, fate, why) " +
	"SELECT w.src_no, w.dataset_no, w.key, w.fields, w.raw_hash, w.decl_rev, w.opened_seq, w.fate, {UNSOLVED} FROM u JOIN {raw} w ON w.src_no = u.src_no AND w.dataset_no = u.dataset_no AND w.key = u.key " +
	"JOIN {ds} d ON d.dataset_no = w.dataset_no AND d.decl_rev = w.decl_rev ON CONFLICT (src_no, dataset_no, key) DO NOTHING"

// widen adds the records of widenSQL and says how many it added.
func (r *identRun) widen(ctx context.Context, tx *sql.Tx) (int, error) {
	query := r.q(strings.NewReplacer("{rkey}", r.t(pgschema.TableRecordKey), "{raw}", r.t(pgschema.TableRawRecord), "{ds}", pgschema.TableSourceDataset,
		"{sources}", r.planSources(), "{UNSOLVED}", strconv.Itoa(int(whyUnresolved))).Replace(widenSQL))
	added, err := r.exec(ctx, tx, "add the records that share a key with a changed one", query)
	r.st.Counts.Seeded += added
	return added, err
}
