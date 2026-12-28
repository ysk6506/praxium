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

// The decisions of people in the identification (ADR-0242 decision 3, REQ-1706): a pair that was decided to be two things keeps a record from holding both keys. A pair that
// was decided to be one thing is not read here: the apply of the decision merges the objects (ADR-0265).

// identException is a decision as the place of the identification keeps it: the keys are the hex of their signatures.
type identException struct {
	Type int    `json:"type"`
	A    string `json:"a"`
	B    string `json:"b"`
}

// identExceptionsOf puts the decisions of the start into the place of the run.
func identExceptionsOf(rows []ingest.IdentityException) []identException {
	out := make([]identException, 0, len(rows))
	for _, x := range rows {
		out = append(out, identException{Type: x.TypeNo, A: hex.EncodeToString(x.A[:]), B: hex.EncodeToString(x.B[:])})
	}
	return out
}

// excArrays are the decisions as the text of the arrays a statement unnests (cast there): the type, and the two keys. The keys are hex, so the text of
// a bytea array needs no escaping but the backslash of the hex form.
func (r *identRun) excArrays() (types, as, bs string, n int) {
	var ts, xa, xb []string
	for _, x := range r.st.Exceptions {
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

// exceptionSlots takes from a record of the range of a unit (lo, hi] that holds both keys of a pair that is two things the key that comes later.
func (r *identRun) exceptionSlots(ctx context.Context, tx *sql.Tx, lo, hi int64) error {
	if types, as, bs, n := r.excArrays(); n > 0 {
		if _, err := r.exec(ctx, tx, "keep the keys of the pairs that are two things apart", r.q(cutKeysSQL), lo, hi, types, as, bs); err != nil {
			return err
		}
	}
	return nil
}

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
