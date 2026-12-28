package pgingest

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// What stands on an object whose records are gone (ADR-0265). A KG built from nothing has no object whose key begins with a parent no record makes, so when the last record of
// a parent is closed, the objects that have it in a key are no longer what their records say: their records are identified again with the run, where the parent is not found,
// and the objects nothing is bound to again are retired (expRetirable). A parent that a record of the run is bound to, in whatever round, is found again.

// The objects the records closed by the run stood for that nothing else holds: a feed that retires made them, and no record that is not closed and whose feed makes objects
// has a solved reference to them. goneSQL writes them, and the objects that have one of them in a key, and so on, under xkGone.
const goneSQL = "WITH RECURSIVE {feeds}, lost AS (SELECT DISTINCT x.target_no AS obj_no FROM {rec} c JOIN {rref} x ON x.src_no = c.src_no AND x.dataset_no = c.dataset_no AND x.key = c.key " +
	"WHERE c.why IN ({CLOSED}) AND x.role = {IDENT} AND x.state = {FOUND} AND x.target_no IS NOT NULL " +
	"AND (EXISTS (SELECT 1 FROM {retire} p WHERE p.obj_no = x.target_no) OR x.retirable) " +
	"AND NOT EXISTS (SELECT 1 FROM {rref} s WHERE s.target_no = x.target_no AND s.role = {IDENT} AND s.state = {FOUND} " +
	"AND NOT EXISTS (SELECT 1 FROM feeds f WHERE f.src_no = s.src_no AND f.feed_no = s.def_no AND NOT f.creates) " +
	"AND NOT EXISTS (SELECT 1 FROM {rec} g WHERE g.src_no = s.src_no AND g.dataset_no = s.dataset_no AND g.key = s.key AND g.why IN ({CLOSED})))), " +
	// what has the object for a parent: the keys of the index (the first context), and the links the contexts make (every context)
	"down(obj_no) AS (SELECT obj_no FROM lost UNION SELECT s.obj_no FROM down d CROSS JOIN LATERAL (SELECT k.obj_no FROM {okey} k WHERE k.type_no = ANY({ctxtypes}) AND k.ctx_no = d.obj_no " +
	"UNION ALL SELECT l.src FROM {link} l WHERE l.dst = d.obj_no AND l.type_no = ANY({ctxlinks})) s) " +
	"INSERT INTO {xkey} (kind, key_no, key_hash) SELECT {XG}, obj_no, ''::bytea FROM down ON CONFLICT DO NOTHING"

// goneRecordsSQL makes the open records bound to an object of xkGone records of the run, as the records that are not solved are.
const goneRecordsSQL = "WITH u AS (SELECT DISTINCT s.src_no, s.dataset_no, s.key FROM {xkey} g JOIN {rref} s ON s.target_no = g.key_no AND s.role = {IDENT} AND s.state = {FOUND} " +
	"WHERE g.kind = {XG}) INSERT INTO {rec} (src_no, dataset_no, key, fields, raw_hash, decl_rev, opened_seq, fate, why) " +
	"SELECT w.src_no, w.dataset_no, w.key, w.fields, w.raw_hash, w.decl_rev, w.opened_seq, w.fate, {UNSOLVED} FROM u JOIN {raw} w ON w.src_no = u.src_no AND w.dataset_no = u.dataset_no AND w.key = u.key " +
	"JOIN {ds} d ON d.dataset_no = w.dataset_no AND d.decl_rev = w.decl_rev WHERE w.src_no = ANY({sources}) ON CONFLICT (src_no, dataset_no, key) DO NOTHING"

func (r *identRun) goneQuery(query string) string {
	closed := expNum(pgschema.CalcWhyClosed) + ", " + expNum(pgschema.CalcWhyReleased)
	return r.q(strings.NewReplacer("{CLOSED}", closed, "{IDENT}", roleIdent, "{FOUND}", stateFound, "{XG}", expNum(xkGone), "{UNSOLVED}", strconv.Itoa(int(whyUnresolved)),
		"{rref}", r.t(pgschema.TableRecordRef), "{link}", r.t(pgschema.TableLink), "{ctxlinks}", r.contextLinkSQL(), "{ctxtypes}", r.contextTypeSQL(), "{retire}", r.t(pgschema.TableObjectRetire), "{raw}", r.t(pgschema.TableRawRecord), "{ds}", pgschema.TableSourceDataset,
		"{sources}", r.planSources()).Replace(query))
}

// contextLinkSQL is the numbers of the link types the contexts of the keys of the feeds are of.
func (r *identRun) contextLinkSQL() string {
	var nos []string
	for _, f := range r.st.Feeds {
		for _, n := range f.ContextLinks {
			if s := strconv.Itoa(n); !slices.Contains(nos, s) {
				nos = append(nos, s)
			}
		}
	}
	return "'{" + strings.Join(nos, ",") + "}'::smallint[]"
}

// contextTypeSQL is the numbers of the types of the feeds whose keys begin with a context: the only types whose lines have a parent's number, by which the index of the
// keys is probed.
func (r *identRun) contextTypeSQL() string {
	var nos []string
	for _, f := range r.st.Feeds {
		if s := strconv.Itoa(f.TypeNo); len(f.ContextLinks) > 0 && !slices.Contains(nos, s) {
			nos = append(nos, s)
		}
	}
	return "'{" + strings.Join(nos, ",") + "}'::smallint[]"
}

// seedGone is the end of the seeding: a run that closed no record has no parent to lose and reads nothing.
func (r *identRun) seedGone(ctx context.Context, tx *sql.Tx) error {
	closed, err := r.scanInt(ctx, tx, "look for a record the run closed", "SELECT count(*) FROM (SELECT 1 FROM "+r.t(pgschema.TableCalcRecord)+" c WHERE "+notIdentified("c")+" LIMIT 1) x")
	if err != nil || closed == 0 {
		return err
	}
	n, err := r.exec(ctx, tx, "find what stands on the objects whose records are gone", r.goneQuery(goneSQL))
	if err != nil || n == 0 {
		return err
	}
	// the next statement reads from these: without their number the database may read all the references for them
	if err := r.analyze(ctx, tx, pgschema.TableCalcXKey); err != nil {
		return err
	}
	added, err := r.exec(ctx, tx, "add the records that stand on the objects whose records are gone", r.goneQuery(goneRecordsSQL))
	if err != nil {
		return err
	}
	r.st.Counts.Seeded += added
	return r.analyze(ctx, tx, pgschema.TableCalcRecord)
}

// holdAgain ends a round: an object a record of the round was bound to is held again, and a closed one is found as a parent.
func (r *identRun) holdAgain(ctx context.Context, tx *sql.Tx) error {
	if _, err := r.exec(ctx, tx, "hold again the objects the round bound", r.q("DELETE FROM {xkey} g USING {bind} b WHERE g.kind = "+expNum(xkGone)+" AND g.key_no = b.obj_no AND b.round_no = {R}")); err != nil {
		return err
	}
	_, err := r.exec(ctx, tx, "note the closed objects the round bound", r.q("INSERT INTO {xkey} (kind, key_no, key_hash) SELECT DISTINCT "+expNum(xkRevived)+
		"::smallint, b.obj_no, ''::bytea FROM {bind} b JOIN {obj} o ON o.obj_no = b.obj_no AND o.retired_seq IS NOT NULL WHERE b.round_no = {R} ON CONFLICT DO NOTHING"))
	return err
}
