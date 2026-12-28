package pgingest

import (
	"context"
	"database/sql"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The decisions of people in the identification (ADR-0242 decision 3, REQ-1706): a pair that was decided to be one thing adds an edge between two keys to the search for the
// groups, as two keys of one record do (the apply records the merge the edge stands for, graph.KeyJoin); a pair that was decided to be two things keeps a record from holding both keys. The slots a unit makes are the keys of its records, so
// the edge is a slot more: a record that holds one key of a pair of keys that are one thing is given the other key too, and the two records that held one each share a key now.

// identException is a decision as the place of the identification keeps it: the keys are the hex of their signatures.
type identException struct {
	Type int    `json:"type"`
	A    string `json:"a"`
	B    string `json:"b"`
	Same bool   `json:"same,omitempty"`
	// Pref are the keys of the object that stays (ingest.IdentityException.Prefer).
	Pref []string `json:"pref,omitempty"`
}

// identExceptionsOf puts the decisions of the start into the place of the run.
func identExceptionsOf(rows []ingest.IdentityException) []identException {
	out := make([]identException, 0, len(rows))
	for _, x := range rows {
		e := identException{Type: x.TypeNo, A: hex.EncodeToString(x.A[:]), B: hex.EncodeToString(x.B[:]), Same: x.Same}
		for _, p := range x.Prefer {
			e.Pref = append(e.Pref, hex.EncodeToString(p[:]))
		}
		out = append(out, e)
	}
	return out
}

// excArrays are the decisions of one verdict as the text of the arrays a statement unnests (cast there): the type, and the two keys. The keys are hex, so the text of
// a bytea array needs no escaping but the backslash of the hex form.
func (r *identRun) excArrays(same bool) (types, as, bs string, n int) {
	var ts, xa, xb []string
	for _, x := range r.st.Exceptions {
		if x.Same != same {
			continue
		}
		if _, errA := hex.DecodeString(x.A); errA != nil {
			continue
		}
		if _, errB := hex.DecodeString(x.B); errB != nil {
			continue
		}
		ts, xa, xb = append(ts, strconv.Itoa(x.Type)), append(xa, `"\\x`+x.A+`"`), append(xb, `"\\x`+x.B+`"`)
	}
	return "{" + strings.Join(ts, ",") + "}", "{" + strings.Join(xa, ",") + "}", "{" + strings.Join(xb, ",") + "}", len(ts)
}

// exceptionSlots adds the slots the decisions make in the range of records a unit has made its slots for (lo, hi]: the keys of the pairs that are one thing, and the loss of
// the key of a pair that is two things from a record that holds both.
func (r *identRun) exceptionSlots(ctx context.Context, tx *sql.Tx, lo, hi int64) error {
	if len(r.st.Exceptions) == 0 {
		return nil
	}
	if types, as, bs, n := r.excArrays(true); n > 0 {
		if _, err := r.exec(ctx, tx, "join the keys of the pairs that are one thing", r.q(joinKeysSQL), lo, hi, types, as, bs); err != nil {
			return err
		}
	}
	if types, as, bs, n := r.excArrays(false); n > 0 {
		if _, err := r.exec(ctx, tx, "keep the keys of the pairs that are two things apart", r.q(cutKeysSQL), lo, hi, types, as, bs); err != nil {
			return err
		}
	}
	return nil
}

// joinKeysSQL gives every record of the range that holds a key of a pair that is one thing the other key as well (a slot of the same record and feed, the place in the
// index the other key has, as every slot does). The slots are found by the keys of the pairs, by the index of the keys of the slots of the round, each key once. When the
// two keys stand for two objects already, no edge is made: the identification merges no objects, the job that applies the decisions does (ADR-0265).
const joinKeysSQL = "WITH dir AS (SELECT t.type_no, t.ka AS own, t.kb AS other FROM unnest($3::bigint[], $4::bytea[], $5::bytea[]) t(type_no, ka, kb) UNION " +
	"SELECT t.type_no, t.kb, t.ka FROM unnest($3::bigint[], $4::bytea[], $5::bytea[]) t(type_no, ka, kb)), " +
	"hit AS (SELECT s.rid, s.src_no, s.feed_no, s.pid, s.key_ord, s.type_no, s.found_no AS own_no, d.other FROM dir d" +
	" CROSS JOIN LATERAL (SELECT x.rid, x.src_no, x.feed_no, x.pid, x.key_ord, x.type_no, x.found_no FROM {slot} x WHERE x.round_no = {R} AND x.type_no = d.type_no AND x.ctx_no = 0 AND x.sig_hash = d.own" +
	" AND x.rid > $1 AND x.rid <= $2 OFFSET 0) s), " +
	"found AS (SELECT hit.*, " + "COALESCE((SELECT o.obj_no FROM {okey} o WHERE o.type_no = hit.type_no AND o.ctx_no = 0 AND o.sig_hash = hit.other), " +
	"(SELECT n.obj_no FROM {newkey} n WHERE n.type_no = hit.type_no AND n.ctx_no = 0 AND n.sig_hash = hit.other)) AS f FROM hit) " +
	"INSERT INTO {slot} (rid, src_no, feed_no, pid, key_ord, type_no, ctx_no, sig_hash, round_no, found_no) " +
	"SELECT DISTINCT found.rid, found.src_no, found.feed_no, found.pid, found.key_ord, found.type_no, 0, found.other, {R}, found.f FROM found" +
	" WHERE NOT EXISTS (SELECT 1 FROM {slot} y WHERE y.round_no = {R} AND y.pid = found.pid AND y.type_no = found.type_no AND y.ctx_no = 0 AND y.sig_hash = found.other)" +
	" AND (found.own_no IS NULL OR found.f IS NULL OR found.own_no = found.f)" +
	" AND (found.f IS NOT NULL OR NOT EXISTS (SELECT 1 FROM {dropped} z WHERE z.type_no = found.type_no AND z.ctx_no = 0 AND z.sig_hash = found.other))"

// cutKeysSQL takes away, from a record of the range that holds both keys of a pair that is two things, the key that comes later (the later of its keys by the order the model
// puts them in, then the smaller signature), and tells the record that it holds keys of two objects: the report is a fixed sentence, which names no value.
var cutKeysSQL = "WITH dd AS (SELECT t.type_no, t.ka, t.kb FROM unnest($3::bigint[], $4::bytea[], $5::bytea[]) t(type_no, ka, kb)), " +
	"twin AS (SELECT s.rid, s.src_no, s.feed_no, s.pid, d.type_no, d.ka, d.kb, s.key_ord AS ko_a, u.key_ord AS ko_b FROM dd d" +
	" CROSS JOIN LATERAL (SELECT x.rid, x.src_no, x.feed_no, x.pid, x.key_ord FROM {slot} x WHERE x.round_no = {R} AND x.type_no = d.type_no AND x.ctx_no = 0 AND x.sig_hash = d.ka" +
	" AND x.rid > $1 AND x.rid <= $2 OFFSET 0) s" +
	" CROSS JOIN LATERAL (SELECT y.key_ord FROM {slot} y WHERE y.round_no = {R} AND y.pid = s.pid AND y.type_no = d.type_no AND y.ctx_no = 0 AND y.sig_hash = d.kb LIMIT 1) u), " +
	"gone AS (SELECT DISTINCT pid, type_no, CASE WHEN ko_a > ko_b OR (ko_a = ko_b AND ka > kb) THEN ka ELSE kb END AS sig FROM twin), " +
	"del AS (DELETE FROM {slot} x USING gone WHERE x.round_no = {R} AND x.pid = gone.pid AND x.type_no = gone.type_no AND x.ctx_no = 0 AND x.sig_hash = gone.sig RETURNING 1) " +
	"INSERT INTO {prob} (rid, def_no, field, kind, reason) SELECT DISTINCT rid, " + pgschema.ProblemDefFeedSQL("feed_no") + ", '', '" + pgschema.ProblemIdentityConflict +
	"', 'the record holds keys of two objects that a person decided are two things: the later key was left out' FROM twin"

// preferSQL is the keys of the objects that stay, as an array a statement compares the signature of a key with: among the keys of a group that stand first by the order of the
// model, the one of the object that stays gives the id of the object the group is made as (an empty array when no decision names one).
func (r *identRun) preferSQL() string {
	var hs []string
	for _, x := range r.st.Exceptions {
		for _, p := range x.Pref {
			if _, err := hex.DecodeString(p); err == nil && len(p) == 32 {
				hs = append(hs, "decode('"+p+"', 'hex')")
			}
		}
	}
	if len(hs) == 0 {
		return "ARRAY[]::bytea[]"
	}
	return "ARRAY[" + strings.Join(hs, ", ") + "]::bytea[]"
}
