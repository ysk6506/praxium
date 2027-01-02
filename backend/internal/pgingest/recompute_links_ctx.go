package pgingest

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The phase context of the computation of the links (ADR-0138): the links the contexts of the records declare. A key of a record that
// begins with a context names its parent, which the identification found by the keys of the parents (calc_key's anc_types and anc_sigs, the
// way the rounds find it: chainSQL). After the identification, the index and the keys the run bound give the same parent again, so the phase
// reads it the same way and gives the record an end of the From side of the context's definition (ingest.RecomputeLinkDef with Context). The
// key of the end is the parent itself (rclCtxKey): the phase from makes the link to it like any other, and the steps after (the isolation,
// the difference, the cleaning, the expansion by the references) read the end, the reference and the link as the ones of a link definition.
// A record that the run only reads again has the end its reference keeps (the phase ends carries it), which names the same parent.

// rclCtxKey is the key of the end of a context's link: a first byte that says whether the keys of the record gave one parent (0) or more
// than one (1), seven bytes of 0, and the number of the parent (the smallest of them) in eight bytes, as the 16 bytes a key of an end has.
// p is the number and several the condition that there is more than one.
func rclCtxKey(p, several string) string {
	return "(decode(CASE WHEN " + several + " THEN '01' ELSE '00' END || '00000000000000', 'hex') || int8send(" + p + "))"
}

// rclCtxParent is the number of the parent the key of a context's end (the expression h) names, and rclCtxSeveral the condition that the
// keys of the record gave more than one.
func rclCtxParent(h string) string {
	return "(('x' || encode(substring(" + h + " from 9 for 8), 'hex'))::bit(64)::bigint)"
}

func rclCtxSeveral(h string) string { return "(get_byte(" + h + ", 0) = 1)" }

// ctxKeys is the keys of the context's definitions, as the CTE ckeys: the source, the feed, the place of the key in the feed's keys, which of the
// contexts of the key it is (0 the first, ADR-0262) and the definition.
func (r *rclRun) ctxKeys() string {
	var srcs, feeds, ords, branches, defs []string
	for _, d := range r.st.Defs {
		for _, k := range d.Keys {
			ord, branch := ingest.SplitContextKey(k)
			srcs, feeds = append(srcs, strconv.FormatInt(d.SrcNo, 10)), append(feeds, strconv.Itoa(d.FromFeed))
			ords, branches, defs = append(ords, strconv.Itoa(ord)), append(branches, strconv.Itoa(branch)), append(defs, strconv.Itoa(d.Def))
		}
	}
	return "ckeys AS (SELECT src_no, feed_no, key_ord, branch, def_no FROM unnest(" + rclInts(srcs) + ", " + rclInts(feeds) + ", " + rclInts(ords) + ", " + rclInts(branches) + ", " + rclInts(defs) +
		") AS ck(src_no, feed_no, key_ord, branch, def_no))"
}

// ctxBranches is how many contexts the keys of the context's definitions have at most, at least 1.
func (r *rclRun) ctxBranches() int {
	n := 1
	for _, d := range r.st.Defs {
		for _, k := range d.Keys {
			_, branch := ingest.SplitContextKey(k)
			n = max(n, branch+1)
		}
	}
	return n
}

// rclCtxExtentSQL is the keys with a context of the next $2 records after $1 (the ones the identification read; a record that has none has
// no line here).
const rclCtxExtentSQL = "SELECT k.rid FROM {key} k WHERE k.rid > $1 AND k.anc_types IS NOT NULL ORDER BY k.rid LIMIT $2"

// rclCtxEndsSQL gives the records of the range ($1, $2] the ends their contexts declare: for each record and context's definition whose
// keys found a parent (a key whose parent is not found gives none), one end whose key is the parent, or says that there are several. It
// writes none for an end the record has already. Each key is read by the index of the records, and each parent by the index of the keys.
var rclCtxEndsSQL = "WITH {ckeys} INSERT INTO {end} (rid, def_no, side, lookup_hash, held) " +
	"SELECT x.rid, x.def_no, {FROM}, " + rclCtxKey("min(x.p)", "min(x.p) <> max(x.p)") + ", bool_or(x.held) FROM (" +
	"SELECT k.rid, ck.def_no, k.held, (CASE ck.branch WHEN 0 THEN " + parentSQL(1) + " WHEN 1 THEN " + parentSQL(2) + " ELSE " + parentSQL(3) + " END) AS p FROM {key} k" + probe("x.src_no", "{rec}", "rc", "x.rid = k.rid") +
	" JOIN ckeys ck ON ck.src_no = rc.src_no AND ck.feed_no = k.feed_no AND ck.key_ord = k.key_ord" + "{CHAIN}" +
	" WHERE k.rid > $1 AND k.rid <= $2 AND k.anc_types IS NOT NULL) x " +
	"WHERE x.p IS NOT NULL AND x.p <> 0 AND NOT EXISTS (SELECT 1 FROM {end} e WHERE e.rid = x.rid AND e.side = {FROM} AND e.def_no = x.def_no) GROUP BY x.rid, x.def_no"

// rclCtxLostSQL gives a record of the range ($1, $2] that is identified again only because of a mark (its row was not received) the end its
// context had, when that parent is retired or the run retires it: as for a record that is only read again, so that the lost link is told.
const rclCtxLostSQL = "WITH {defs} INSERT INTO {end} (rid, def_no, side, lookup_hash, held) SELECT c.rid, r.def_no, r.role, r.lookup_hash, false FROM {rec} c " +
	"JOIN {rref} r ON r.src_no = c.src_no AND r.dataset_no = c.dataset_no AND r.key = c.key JOIN defs d ON d.src_no = r.src_no AND d.def_no = r.def_no AND d.ctx " +
	"WHERE c.why = {UNSOLVEDWHY} AND c.rid > $1 AND c.rid <= $2 AND r.role = {FROM} AND r.lookup_hash IS NOT NULL " +
	"AND (EXISTS (SELECT 1 FROM {objrun} o WHERE o.obj_no = %[1]s AND o.why = {RETIRE}) OR EXISTS (SELECT 1 FROM {obj} g WHERE g.obj_no = %[1]s AND g.retired_seq IS NOT NULL)) " +
	"AND NOT EXISTS (SELECT 1 FROM {end} e WHERE e.rid = c.rid AND e.side = r.role AND e.def_no = r.def_no)"

// putContext gives the records of the page's range the ends their contexts declare.
func (r *rclRun) putContext(ctx context.Context, tx *sql.Tx, page ingest.RecomputedLinksPage) error {
	n, err := r.exec(ctx, tx, "give the records the ends their contexts declare", strings.Replace(rclCtxEndsSQL, "{CHAIN}", chainSQL(r.ctxBranches()), 1), r.st.Cur.Rid, page.Through.Rid)
	r.st.Counts.Contexts += n
	if err != nil {
		return err
	}
	n, err = r.exec(ctx, tx, "give the records of a retired parent the end they had", fmt.Sprintf(rclCtxLostSQL, rclCtxParent("r.lookup_hash")), r.st.Cur.Rid, page.Through.Rid)
	r.st.Counts.Carried += n
	return err
}
