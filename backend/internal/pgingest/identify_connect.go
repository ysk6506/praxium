package pgingest

import (
	"context"
	"database/sql"
	"math"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The values that are nobody's (ADR-0266 decision 2.4). The groups are searched in SQL as they are; then, a range of the groups at a time, Go reads only the groups that
// have two values of a strong key, takes away the disputed keys and gives the parts of each group their labels.

// badKeysSQL are the keys of the pairs of the groups of a range of labels that have two values of a strong key, or keys of both sides of a decision of different: added
// says that a decision gave the key to the pair (its place is the one of the key of the pair it stands for), and apart the sides of the decisions of different it is on.
const badKeysSQL = "pl AS (SELECT l.pid, l.label FROM {label} l WHERE l.round_no = {R} AND l.iter = {F} AND l.label > $1 AND l.label <= $2{whole}), " +
	"ks AS (SELECT pl.label, s.pid, s.rid, s.feed_no, s.type_no, s.ctx_no, s.sig_hash, o.model_ord, o.strong, s.key_ord < 0 AS added, {apart} AS apart, {trees} AS trees " +
	"FROM pl CROSS JOIN LATERAL (SELECT x.* FROM {slot} x WHERE x.round_no = {R} AND x.pid = pl.pid OFFSET 0) s " +
	"JOIN kord o ON o.src_no = s.src_no AND o.feed_no = s.feed_no AND o.key_ord = CASE WHEN s.key_ord < 0 THEN -1 - s.key_ord ELSE s.key_ord END), " +
	"two AS (SELECT label FROM ks WHERE strong AND NOT added GROUP BY label, type_no, model_ord HAVING count(DISTINCT (ctx_no, sig_hash)) > 1 " +
	"UNION SELECT ks.label FROM ks CROSS JOIN LATERAL unnest(ks.apart) a(side) GROUP BY ks.label, a.side / 2 HAVING bool_or(a.side % 2 = 0) AND bool_or(a.side % 2 = 1)) " +
	"SELECT ks.label, ks.pid, ks.type_no || ':' || ks.ctx_no || ':' || encode(ks.sig_hash, 'hex'), ks.model_ord, ks.strong, ks.added, ks.apart::text, ks.trees::text FROM ks JOIN two ON two.label = ks.label " +
	"ORDER BY ks.label, ks.pid, ks.model_ord, ks.sig_hash"

// apartSQL are the sides of the decisions of different the key of the slot s is on, by what its record gives.
var apartSQL = "ARRAY(SELECT substr(x.other, 2)::int * 2 + x.side FROM {key} k JOIN {place} x ON x.kind = " + strconv.Itoa(placeBan) + " AND x.type_no = s.type_no " +
	"AND x.raw = k.sig_hash AND x.anc_sigs IS NOT DISTINCT FROM k.anc_sigs WHERE k.rid = s.rid AND k.feed_no = s.feed_no AND k.key_ord = s.key_ord)"

// treesSQL are the trees of the decisions of same the key of the slot s is on, by what its record gives: a slot a decision added is on none, and its pair has another.
var treesSQL = "ARRAY(SELECT x.side::int FROM {key} k JOIN {place} x ON x.kind = " + strconv.Itoa(placeSame) + " AND x.type_no = s.type_no " +
	"AND x.raw = k.sig_hash AND x.anc_sigs IS NOT DISTINCT FROM k.anc_sigs WHERE k.rid = s.rid AND k.feed_no = s.feed_no AND k.key_ord = s.key_ord)"

// atSlotsSQL are the slots of the pairs $1 whose key is $2 (type, context and signature). The pairs are read one by one by their number: a key that many pairs have would
// read them all once for each of them (the + 0 and the || keep the index of the keys out).
const atSlotsSQL = "WITH u AS (SELECT pid, split_part(k, ':', 1)::smallint AS type_no, split_part(k, ':', 2)::bigint AS ctx_no, decode(split_part(k, ':', 3), 'hex') AS sig_hash " +
	"FROM unnest($1::text::bigint[], $2::text::text[]) AS t(pid, k)), " +
	"at AS (SELECT y.ctid AS at FROM u CROSS JOIN LATERAL (SELECT x.ctid FROM {slot} x WHERE x.round_no = {R} AND x.pid = u.pid AND x.type_no + 0 = u.type_no " +
	"AND x.ctx_no + 0 = u.ctx_no AND x.sig_hash || ''::bytea = u.sig_hash OFFSET 0) y) "

// refuseSQL takes the disputed keys away from the pairs, and notes each so that no line of the index is made or kept for it.
const refuseSQL = atSlotsSQL + ", del AS (DELETE FROM {slot} x WHERE x.ctid = ANY(ARRAY(SELECT at FROM at)) RETURNING x.type_no, x.ctx_no, x.sig_hash) " +
	"INSERT INTO {dropped} (type_no, ctx_no, sig_hash, round_no) SELECT DISTINCT type_no, ctx_no, sig_hash, {DISPUTED}::smallint FROM del " +
	"ON CONFLICT (type_no, ctx_no, sig_hash) DO UPDATE SET round_no = excluded.round_no"

// pairsOfSQL are the pairs $1 with their records and feeds, one slot of each.
const pairsOfSQL = "WITH p AS (SELECT y.rid, y.feed_no FROM unnest($1::text::bigint[]) AS t(pid) CROSS JOIN LATERAL (SELECT x.rid, x.feed_no FROM {slot} x " +
	"WHERE x.round_no = {R} AND x.pid = t.pid LIMIT 1) y) "

// disputedRound marks in calc_dropped a key that is nobody's, whose line is taken from the index (diffDisputedSQL).
const disputedRound = -1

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
		st.Phase, st.Cur = r.afterGroups(), 0
	}
	return nil
}

// splits are what the groups of a unit are made of: the arrays the statements are given.
type splits struct {
	pids, keys, parted, partedKeys, relabeled, labels, told, bare []string
	contradicted                                                  []int
}

func splitGroups(groups []ingest.JoinGroup) splits {
	var out splits
	num := func(n int64) string { return strconv.FormatInt(n, 10) }
	for _, g := range groups {
		s := ingest.SplitGroup(g)
		out.contradicted = append(out.contradicted, s.Contradicted...)
		for _, x := range s.Refused {
			out.pids, out.keys = append(out.pids, num(x.Pair)), append(out.keys, x.Key)
		}
		for _, x := range s.Parted {
			out.parted, out.partedKeys = append(out.parted, num(x.Pair)), append(out.partedKeys, x.Key)
		}
		for pid, label := range s.Parts {
			out.relabeled, out.labels = append(out.relabeled, num(pid)), append(out.labels, num(label))
		}
		for _, pid := range s.Told {
			out.told = append(out.told, num(pid))
		}
		for _, pid := range s.Bare {
			out.bare = append(out.bare, num(pid))
		}
	}
	return out
}

// partedSQL takes the keys $2 away from the pairs $1: a decision keeps their objects apart from the ones of the pairs. The keys are not nobody's: the other pairs that
// give them keep them.
const partedSQL = atSlotsSQL + "DELETE FROM {slot} x WHERE x.ctid = ANY(ARRAY(SELECT at FROM at))"

func (r *identRun) split(ctx context.Context, tx *sql.Tx, groups []ingest.JoinGroup) error {
	s := splitGroups(groups)
	r.st.noteAgainst(s.contradicted)
	r.st.Disputed = r.st.Disputed || len(s.keys) > 0
	if len(s.pids) == 0 && len(s.parted) == 0 {
		return nil
	}
	if err := r.noteUnclaimed(ctx, tx, s); err != nil {
		return err
	}
	// what is told and left of the pairs is read from their slots before the keys are taken away
	told := pairsOfSQL + "INSERT INTO {prob} (rid, def_no, field, kind, reason) SELECT DISTINCT rid, " + pgschema.ProblemDefFeedSQL("feed_no") + ", '', '" +
		pgschema.ProblemIdentityConflict + "', $2::text FROM p"
	steps := []struct {
		what, query string
		args        []any
	}{
		{"tell the records of the disputed keys", told, []any{textArray(s.told), pgschema.ReasonDisputedKey}},
		{"tell the records of the keys of two things", told, []any{textArray(s.parted), "the record holds keys of two objects that a person decided are two things: the later key was left out"}},
		{"leave the records that have no key left", pairsOfSQL + refUnresolved("p"), []any{textArray(s.bare)}},
		{"take away the disputed keys", strings.ReplaceAll(refuseSQL, "{DISPUTED}", strconv.Itoa(disputedRound)), []any{textArray(s.pids), textArray(s.keys)}},
		{"take away the keys of two things", partedSQL, []any{textArray(s.parted), textArray(s.partedKeys)}},
		{"label the parts of the groups", relabelSQL, []any{textArray(s.relabeled), textArray(s.labels)}},
		{"take back the objects of the keys of other groups", claimedSQL, []any{textArray(s.relabeled), textArray(s.labels)}},
	}
	for _, step := range steps {
		if _, err := r.exec(ctx, tx, step.what, r.q(step.query), step.args...); err != nil {
			return err
		}
	}
	return nil
}

// badQuery is badKeysSQL over the groups the round decides: a group that it leaves (decideRange) is a piece of a group, and the parts of a piece would be decided under
// labels nothing says are left.
func (r *identRun) badQuery() string {
	neighbors := r.st.LeftRound > 0 && r.st.LeftRound < r.st.Round
	ctes, whole := "", ""
	if r.st.Unsettled || neighbors {
		ctes, whole = leftSQL(r.st.Unsettled, neighbors), " AND l.label NOT IN (SELECT label FROM gone)"
	}
	apart, trees := "'{}'::int[]", "'{}'::int[]"
	if r.st.Places > 0 {
		apart, trees = apartSQL, treesSQL
	}
	return r.q("WITH {feeds}, " + ctes + strings.NewReplacer("{whole}", whole, "{apart}", apart, "{trees}", trees).Replace(badKeysSQL))
}

func (r *identRun) readBad(ctx context.Context, tx *sql.Tx, lo, hi int64) ([]ingest.JoinGroup, error) {
	query := r.badQuery()
	r.saw(tx, "read the groups with two strong values", query, lo, hi)
	rows, err := tx.QueryContext(ctx, query, lo, hi)
	if err != nil {
		return nil, dbErr(err, "read the groups with two strong values")
	}
	defer func() { _ = rows.Close() }()
	var out []ingest.JoinGroup
	var at int64 = -1
	for rows.Next() {
		label, k, err := scanJoinKey(rows)
		if err != nil {
			return nil, err
		}
		if label != at {
			out, at = append(out, ingest.JoinGroup{}), label
		}
		out[len(out)-1].Keys = append(out[len(out)-1].Keys, k)
	}
	return out, dbErr(rows.Err(), "read the groups with two strong values")
}

func scanJoinKey(rows *sql.Rows) (int64, ingest.JoinKey, error) {
	var label int64
	var k ingest.JoinKey
	var apart, trees string
	err := rows.Scan(&label, &k.Pair, &k.Key, &k.Order, &k.Strong, &k.Added, &apart, &trees)
	if err != nil {
		return 0, k, dbErr(err, "read a key of a group")
	}
	if k.Apart, err = numbersOf(apart, "read a side of a decision"); err != nil {
		return 0, k, err
	}
	k.Trees, err = numbersOf(trees, "read a tree of the decisions")
	return label, k, err
}

// numbersOf are the numbers of the text of an array of the database.
func numbersOf(text, what string) ([]int, error) {
	parts, err := parseTextArray(text)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, kernel.Wrap(kernel.CodeInternal, err, what)
		}
		out = append(out, n)
	}
	return out, nil
}
