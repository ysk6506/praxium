package pgingest

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The joins that are refused (ADR-0266 decision 2.4): two groups that have strong keys of one method with other values are two things, so a record that gives a key of each
// loses the later one before the groups of the round are searched. The groups are still searched in SQL; Go reads only the sets of keys of the records that give two keys or
// more and share one of them with a record that gives another set, so a load whose records share nothing reads no row.

// connectSQL are the CTEs of the sets of keys of the pairs of a round: ks a row for each key of a pair (a key a decision added is not one the record gives), pc the set of
// each pair that has two keys or more, as one text, and cb each set once.
const connectSQL = "ks AS (SELECT s.pid, s.rid, s.feed_no, s.type_no, s.ctx_no, s.sig_hash, o.model_ord, o.strong FROM {slot} s " +
	"JOIN kord o ON o.src_no = s.src_no AND o.feed_no = s.feed_no AND o.key_ord = s.key_ord WHERE s.round_no = {R} AND (s.ctx_no <> 0 OR EXISTS " +
	"(SELECT 1 FROM {key} k WHERE k.rid = s.rid AND k.feed_no = s.feed_no AND k.key_ord = s.key_ord AND (k.sig_hash = s.sig_hash OR k.anc_types IS NOT NULL)))), " +
	"pc AS (SELECT pid, rid, feed_no, string_agg(type_no || ':' || ctx_no || ':' || encode(sig_hash, 'hex') || ':' || model_ord || ':' || strong::int, ',' " +
	"ORDER BY model_ord, sig_hash, ctx_no) AS combo FROM ks GROUP BY pid, rid, feed_no HAVING count(*) > 1), " +
	"cb AS (SELECT DISTINCT combo FROM pc)"

const sharedCombosSQL = "WITH {feeds}, " + connectSQL + ", ck AS (SELECT cb.combo, split_part(e.v, ':', 1) || ':' || split_part(e.v, ':', 2) || ':' || split_part(e.v, ':', 3) AS k " +
	"FROM cb CROSS JOIN LATERAL unnest(string_to_array(cb.combo, ',')) e(v)), " +
	"sh AS (SELECT k FROM ck GROUP BY k HAVING count(*) > 1) " +
	"SELECT DISTINCT ck.combo FROM ck JOIN sh ON sh.k = ck.k ORDER BY ck.combo"

// refuseSQL takes the key $2 away from every pair whose set is $1, and tells the record.
const refuseSQL = "WITH {feeds}, " + connectSQL + ", u AS (SELECT combo, split_part(k, ':', 1)::smallint AS type_no, split_part(k, ':', 2)::bigint AS ctx_no, " +
	"decode(split_part(k, ':', 3), 'hex') AS sig_hash FROM unnest($1::text::text[], $2::text::text[]) AS t(combo, k)), " +
	"hit AS (SELECT pc.pid, pc.rid, pc.feed_no, u.type_no, u.ctx_no, u.sig_hash FROM pc JOIN u ON u.combo = pc.combo), " +
	"del AS (DELETE FROM {slot} x USING hit WHERE x.round_no = {R} AND x.pid = hit.pid AND x.type_no = hit.type_no AND x.ctx_no = hit.ctx_no AND x.sig_hash = hit.sig_hash RETURNING 1) " +
	"INSERT INTO {prob} (rid, def_no, field, kind, reason) SELECT DISTINCT rid, "

// connectKey is one key of a set as the text of connectSQL gives it.
type connectKey struct {
	name  string
	order []byte
	key   ingest.GroupKey
}

// connectRecords reads the sets as the records of the join: the order of the keys is the model's place, then the signature, then the parent.
func connectRecords(combos []string) (records []ingest.GroupRecord, names map[ingest.KeyHash]string) {
	all := map[string]*connectKey{}
	sets := make([][]*connectKey, len(combos))
	for i, combo := range combos {
		for _, part := range strings.Split(combo, ",") {
			f := strings.Split(part, ":")
			name := f[0] + ":" + f[1] + ":" + f[2]
			k := all[name]
			if k == nil {
				sig, _ := hex.DecodeString(f[2])
				ord, _ := strconv.Atoi(f[3])
				order := binary.BigEndian.AppendUint32(nil, uint32(ord))
				k = &connectKey{name: name, order: append(append(order, sig...), name...), key: ingest.GroupKey{Method: f[0] + "/" + f[3], Strong: f[4] == "1"}}
				all[name] = k
			}
			sets[i] = append(sets[i], k)
		}
	}
	sorted := make([]*connectKey, 0, len(all))
	for _, k := range all {
		sorted = append(sorted, k)
	}
	slices.SortFunc(sorted, func(a, b *connectKey) int { return slices.Compare(a.order, b.order) })
	names = map[ingest.KeyHash]string{}
	for i, k := range sorted {
		k.key.Ord = i
		binary.BigEndian.PutUint64(k.key.Sig[:8], uint64(i))
		names[k.key.Sig] = k.name
	}
	for i, set := range sets {
		r := ingest.GroupRecord{ID: combos[i]}
		for _, k := range set {
			r.Keys = append(r.Keys, k.key)
		}
		records = append(records, r)
	}
	return records, names
}

// connect is the unit of a round that refuses the joins, before the groups are searched.
func (r *identRun) connect(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	combos, err := r.readTexts(ctx, tx, "read the sets of keys that share one", r.q(sharedCombosSQL))
	if err != nil {
		return err
	}
	records, names := connectRecords(combos)
	var sets, keys []string
	for _, x := range ingest.RefuseJoins(records) {
		sets, keys = append(sets, x.Record), append(keys, names[x.Key])
	}
	if len(sets) > 0 {
		query := r.q(refuseSQL + pgschema.ProblemDefFeedSQL("feed_no") + ", '', '" + pgschema.ProblemIdentityConflict +
			"', 'a key of the record names a thing with another value of a strong key: the key was left out' FROM hit")
		if _, err := r.exec(ctx, tx, "take away the keys that would join two things", query, textArray(sets), textArray(keys)); err != nil {
			return err
		}
		st.Refused = true
	}
	st.Phase = phaseLabels
	return r.analyze(ctx, tx, pgschema.TableCalcSlot)
}

func (r *identRun) readTexts(ctx context.Context, tx *sql.Tx, what, query string) ([]string, error) {
	r.saw(tx, what, query)
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, dbErr(err, what)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, dbErr(err, what)
		}
		out = append(out, s)
	}
	return out, dbErr(rows.Err(), what)
}

// claimedSQL takes, from the pairs of a group, the object a line of the index gives for a key when the key that made the id of that object is of another group: the object is
// that group's (ADR-0266 decision 3), and the line is written anew for the object the group gets.
const claimedSQL = "UPDATE {slot} s SET found_no = NULL FROM {label} l, {obj} o WHERE s.round_no = {R} AND s.found_no IS NOT NULL AND l.round_no = {R} AND l.iter = {F} " +
	"AND l.pid = s.pid AND o.obj_no = s.found_no AND EXISTS (SELECT 1 FROM {slot} t JOIN {key} k ON k.rid = t.rid AND k.feed_no = t.feed_no AND k.key_ord = t.key_ord " +
	"JOIN {label} m ON m.round_no = {R} AND m.iter = {F} AND m.pid = t.pid WHERE t.round_no = {R} AND k.cand_ref = o.ref AND m.label <> l.label)"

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
