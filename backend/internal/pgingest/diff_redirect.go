package pgingest

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The old ids that would lose their way (ADR-0266 decision 10). Every merge keeps a representative record of the absorbed object. After a run, a closed object Y whose
// last merge names a record that now stands under another object Z than the merges from Y lead to is told as Z: a merge Y into Z of cause redirect, which nobody can
// revert. A record that is gone says nothing, and an object that lives is read as itself.

// recordNow is the object a record stands under after the run by the feed, or no row: what the run computed of the record, nothing when the run closed it, else what
// is kept of it. rec, feed name the record (src_no, dataset_no, key of the row rec) and the number of the feed.
func recordNow(rec, feed string) string {
	key := "x.src_no = " + rec + ".src_no AND x.dataset_no = " + rec + ".dataset_no AND x.key = " + rec + ".key"
	computed := "{cref} y ON y.rid = x.rid AND y.role = {IDENT} AND y.def_no = " + feed
	return "(SELECT y.target_no FROM {rec} x JOIN " + computed + " AND y.state = {FOUND} WHERE " + key + " UNION ALL " +
		"SELECT z.target_no FROM {rref} z WHERE z.src_no = " + rec + ".src_no AND z.dataset_no = " + rec + ".dataset_no AND z.key = " + rec + ".key AND z.role = {IDENT} " +
		"AND z.def_no = " + feed + " AND z.state = {FOUND} AND (SELECT true FROM {rec} x WHERE " + key + " AND (x.why = {CLOSED} OR (SELECT true FROM {cref} y WHERE y.rid = x.rid " +
		"AND y.role = {IDENT} AND y.def_no = " + feed + " LIMIT 1)) LIMIT 1) IS NULL LIMIT 1)"
}

// eventRepSQL keeps with each merge of the run the representative record of the absorbed object: one that goes where the object went, and among those one whose key
// made its id.
func eventRepSQL() string {
	return "UPDATE {cevent} e SET rep_hash = x.rec_hash, rep_feed = x.feed_no FROM {cevent} c CROSS JOIN LATERAL (SELECT k.rec_hash, k.feed_no FROM {obj} o " +
		"JOIN {rref} r ON r.target_no = o.obj_no AND r.role = {IDENT} AND r.state = {FOUND} " +
		"JOIN {rkey} k ON k.src_no = r.src_no AND k.dataset_no = r.dataset_no AND k.key = r.key AND k.feed_no = r.def_no WHERE o.obj_no = c.retired_obj_no " +
		"ORDER BY (" + recordNow("r", "r.def_no") + " = c.into_obj_no) IS NOT TRUE, (k.cand_ref = o.ref) IS NOT TRUE, k.rec_hash, k.feed_no LIMIT 1) x " +
		"WHERE e.retired_obj_no = c.retired_obj_no AND c.event_kind = 'merge'"
}

// maxRedirectHops bounds the walk of the merges from an old id, so that a history with a cycle cannot hold a run.
const maxRedirectHops = 64

// liveAfter says that the object of the number lives once the run is applied.
func liveAfter(no string) string {
	return "((SELECT true FROM {stobj} so WHERE so.obj_no = " + no + " LIMIT 1) IS NOT NULL OR ((SELECT true FROM {obj} l WHERE l.obj_no = " + no + " AND l.retired_seq IS NULL LIMIT 1) IS NOT NULL " +
		"AND (SELECT true FROM {objrun} j WHERE j.obj_no = " + no + " AND j.why = {RETIRE} LIMIT 1) IS NULL))"
}

// redirectSQL notes the old ids that are told as another object. The merges from an old id are walked as the history will have them: a redirect noted already, else the
// event of this run, else the last event of the history.
func redirectSQL() string {
	// the object the old id w.no went into by one step, when the step is a merge
	step := "SELECT q.into_no, q.kind FROM (" +
		"SELECT 0 AS p, COALESCE(a.obj_no, n.obj_no) AS into_no, 'merge' AS kind FROM {obj} o JOIN {born} b ON b.ref = o.ref " +
		"LEFT JOIN {obj} a ON a.ref = b.into_ref LEFT JOIN {newobj} n ON n.ref = b.into_ref WHERE o.obj_no = w.no " +
		"UNION ALL SELECT 1, c.into_obj_no, c.event_kind FROM {cevent} c WHERE c.retired_obj_no = w.no " +
		"UNION ALL (SELECT 2, e.into_obj_no, e.event_kind FROM {idev} e WHERE e.retired_obj_no = w.no ORDER BY e.change_seq DESC, e.ord DESC LIMIT 1)) q ORDER BY q.p LIMIT 1"
	walk := "WITH RECURSIVE w(no, hop) AS (SELECT h.obj_no, 0 UNION ALL SELECT s.into_no, w.hop + 1 FROM w CROSS JOIN LATERAL (" + step + ") s " +
		"WHERE s.kind = 'merge' AND w.hop < " + strconv.Itoa(maxRedirectHops) + ") SELECT w.no FROM w ORDER BY w.hop DESC LIMIT 1"
	return "INSERT INTO {born} (ref, into_ref, type_no, cause, rep_hash, rep_feed) " +
		"SELECT y.ref, COALESCE(t.ref, n.ref), y.type_no, 'redirect', h.rep_hash, h.rep_feed FROM (" +
		"SELECT DISTINCT ON (e.retired_obj_no) e.retired_obj_no AS obj_no, e.event_kind, e.rep_hash, e.rep_feed FROM {idev} e ORDER BY e.retired_obj_no, e.change_seq DESC, e.ord DESC) h " +
		"JOIN {obj} y ON y.obj_no = h.obj_no " +
		"CROSS JOIN LATERAL (SELECT k.src_no, k.dataset_no, k.key FROM {rkey} k WHERE k.rec_hash = h.rep_hash AND k.feed_no = h.rep_feed LIMIT 1) r " +
		"CROSS JOIN LATERAL (" + recordNow("r", "h.rep_feed") + ") z " +
		"LEFT JOIN {obj} t ON t.obj_no = z.target_no LEFT JOIN {newobj} n ON n.obj_no = z.target_no " +
		"CROSS JOIN LATERAL (" + walk + ") led " +
		"WHERE h.event_kind = 'merge' AND h.rep_hash IS NOT NULL AND z.target_no <> y.obj_no AND led.no <> z.target_no AND NOT " + liveAfter("y.obj_no") +
		" AND " + liveAfter("z.target_no") + " AND (SELECT true FROM {cevent} c WHERE c.retired_obj_no = y.obj_no LIMIT 1) IS NULL " +
		"ON CONFLICT (ref) DO NOTHING"
}

// redirects notes the old ids of the run until there is none left to note: a redirect changes where the walk of another old id leads.
func (r *diffRun) redirects(ctx context.Context, tx *sql.Tx) error {
	names := strings.NewReplacer("{rkey}", r.sp.Ref(pgschema.TableRecordKey), "{CLOSED}", strconv.Itoa(int(pgschema.CalcWhyClosed)))
	query := names.Replace(redirectSQL())
	for {
		n, err := r.exec(ctx, tx, "tell the old ids that would lose their way", query)
		if err != nil || n == 0 {
			return err
		}
	}
}
