package pgingest

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// What stands on an object by a key that no record holds any more (ADR-0265). A KG built from nothing finds a parent only by a key that a record of the parent gives now. So
// when a record of an object is closed, or changed so that the object no longer has the lines of its keys, the other records of the object and of what stands on it are
// identified again with the run: the object is marked under xkGone, a mark under which a parent is found only by a key that a record bound to it in this run gives (xkHeld),
// an object nothing is bound to is retired (expRetirable), and a line that no record gives is taken from the index by the apply.

// movedSQL writes under xkGone the objects that the records of a range have moved away from: a record that is closed, or changed with a key of its feed missing, not
// among the lines of its object or no longer one it gave; and a record of a range that is computed again after a merge or a split, which is not solved and keeps the object it was under: the
// object that stayed may have no record of its own left when the other one is split off (ADR-0265). Only an object that a feed that retires made, and that is of a type that may be a parent or has something standing on it, is written.
const movedSQL = "WITH {feeds} INSERT INTO {xkey} (kind, key_no, key_hash) SELECT DISTINCT {XG}::smallint, x.target_no, ''::bytea FROM {rec} c " +
	"CROSS JOIN LATERAL (SELECT y.target_no, y.def_no, y.retirable, y.state FROM {rref} y WHERE y.src_no = c.src_no AND y.dataset_no = c.dataset_no AND y.key = c.key " +
	"AND y.role = {IDENT} AND y.state IN ({FOUND}, {NOTFOUND}) AND y.target_no IS NOT NULL OFFSET 0) x " +
	"WHERE c.rid > $1 AND c.rid <= $2 AND ((c.why = {UNSOLVED} AND x.state = {NOTFOUND}) OR (x.state = {FOUND} AND (c.why IN ({CLOSED}) OR (c.why = {CHANGED} AND " +
	"(SELECT count(*) FROM kord o WHERE o.src_no = c.src_no AND o.feed_no = x.def_no) > " +
	"(SELECT count(*) FROM {key} k WHERE k.rid = c.rid AND k.feed_no = x.def_no AND EXISTS (SELECT 1 FROM {okey} l WHERE l.obj_no = x.target_no " +
	"AND l.type_no = k.type_no AND l.sig_hash = k.sig_hash))) " +
	// or a key it gave before is none of the ones it gives now, also when it gives as many as before because one took the place of another the object has already
	"OR (c.why = {CHANGED} AND (SELECT true FROM {rkey} p WHERE p.src_no = c.src_no AND p.dataset_no = c.dataset_no AND p.key = c.key AND p.feed_no = x.def_no " +
	"AND (SELECT true FROM {key} k WHERE k.rid = c.rid AND k.feed_no = p.feed_no AND k.sig_hash = p.sig_hash LIMIT 1) IS NULL LIMIT 1))))) " +
	"AND (x.retirable OR EXISTS (SELECT 1 FROM {retire} p WHERE p.obj_no = x.target_no)) " +
	"AND (EXISTS (SELECT 1 FROM {obj} a WHERE a.obj_no = x.target_no AND a.type_no = ANY({parents})) " +
	"OR EXISTS (SELECT 1 FROM {okey} k WHERE k.type_no = ANY({ctxtypes}) AND k.ctx_no = x.target_no) " +
	"OR EXISTS (SELECT 1 FROM {link} l WHERE l.dst = x.target_no AND l.type_no = ANY({ctxlinks}))) " +
	"ON CONFLICT DO NOTHING"

// linkedSQL writes under xkGone the objects that a record of a range gives keys of two or more of: the two may be one with this run, and what stands on the one that goes
// is then identified with what stands on the other, as a KG built from nothing identifies them. Only objects of a type that may be a parent are written.
const linkedSQL = "WITH l AS (SELECT DISTINCT c.rid, k.feed_no, o.obj_no FROM {rec} c JOIN {key} k ON k.rid = c.rid JOIN {okey} x ON x.type_no = k.type_no AND x.ctx_no = 0 " +
	"AND x.sig_hash = k.sig_hash JOIN {obj} o ON o.obj_no = x.obj_no AND o.retired_seq IS NULL WHERE c.rid > $1 AND c.rid <= $2 AND k.anc_types IS NULL AND o.type_no = ANY({parents})), " +
	"two AS (SELECT rid, feed_no FROM l GROUP BY rid, feed_no HAVING count(*) > 1) " +
	"INSERT INTO {xkey} (kind, key_no, key_hash) SELECT DISTINCT {XG}::smallint, l.obj_no, ''::bytea FROM l JOIN two ON two.rid = l.rid AND two.feed_no = l.feed_no ON CONFLICT DO NOTHING"

// downSQL writes under xkGone what has an object of xkGone for a parent, and so on: by the keys of the index (the first context) and by the links the contexts make
// (every context).
const downSQL = "WITH RECURSIVE down(obj_no) AS (SELECT key_no FROM {xkey} WHERE kind = {XG} UNION SELECT s.obj_no FROM down d CROSS JOIN LATERAL (" +
	"SELECT k.obj_no FROM {okey} k WHERE k.type_no = ANY({ctxtypes}) AND k.ctx_no = d.obj_no " +
	"UNION ALL SELECT l.src FROM {link} l WHERE l.dst = d.obj_no AND l.type_no = ANY({ctxlinks})) s) " +
	"INSERT INTO {xkey} (kind, key_no, key_hash) SELECT {XG}::smallint, obj_no, ''::bytea FROM down ON CONFLICT DO NOTHING"

// goneRecordsSQL are the open records bound to an object of xkGone, which are made records of the run (goneFromSQL), as the records that are not solved are.
const (
	goneRecordsSQL = "WITH u AS (SELECT DISTINCT s.src_no, s.dataset_no, s.key FROM {xkey} g JOIN {rref} s ON s.target_no = g.key_no AND s.role = {IDENT} AND s.state = {FOUND} " +
		"WHERE g.kind = {XG}), "
	goneFromSQL = "u JOIN {raw} w ON w.src_no = u.src_no AND w.dataset_no = u.dataset_no AND w.key = u.key"
)

// unreadSQL takes the mark from an object that has a record the run cannot compute (its cells cannot be read and no copy of its keys is kept, identify_kept.go): what
// that record gives is not known, so the object is left as it is.
const unreadSQL = "WITH {feeds} DELETE FROM {xkey} g WHERE g.kind = {XG} AND EXISTS (SELECT 1 FROM {rref} s WHERE s.target_no = g.key_no AND s.role = {IDENT} AND s.state = {FOUND} " +
	"AND NOT EXISTS (SELECT 1 FROM feeds f WHERE f.src_no = s.src_no AND f.feed_no = s.def_no AND NOT f.creates) " +
	"AND NOT EXISTS (SELECT 1 FROM {rec} c WHERE c.src_no = s.src_no AND c.dataset_no = s.dataset_no AND c.key = s.key))"

// staleSQL notes the marked objects a parent may be found by: only their lines are taken from the index when no record gives them. A line of another object finds
// nothing, and some of them are lines a merge added.
const staleSQL = "INSERT INTO {xkey} (kind, key_no, key_hash) SELECT {XS}::smallint, g.key_no, ''::bytea FROM {xkey} g JOIN {obj} o ON o.obj_no = g.key_no " +
	"WHERE g.kind = {XG} AND o.type_no = ANY({parents}) ON CONFLICT DO NOTHING"

func (r *identRun) goneQuery(query string) string {
	closed := expNum(pgschema.CalcWhyClosed) + ", " + expNum(pgschema.CalcWhyReleased)
	return r.q(strings.NewReplacer("{CLOSED}", closed, "{CHANGED}", expNum(pgschema.CalcWhyChanged), "{IDENT}", roleIdent, "{FOUND}", stateFound, "{NOTFOUND}", expNum(pgschema.RefUnresolved), "{XG}", expNum(xkGone), "{XS}", expNum(xkStale), "{XD}", expNum(xkDecided),
		"{UNSOLVED}", strconv.Itoa(int(whyUnresolved)), "{rref}", r.t(pgschema.TableRecordRef), "{link}", r.t(pgschema.TableLink), "{ctxlinks}", r.contextLinkSQL(),
		"{ctxtypes}", r.contextTypeSQL(), "{parents}", r.parentTypeSQL(), "{retire}", r.t(pgschema.TableObjectRetire), "{raw}", r.t(pgschema.TableRawRecord),
		"{sources}", r.keySources(), "{rkey}", r.t(pgschema.TableRecordKey)).Replace(query))
}

// numbersSQL is the array of the numbers that of gives for the feeds, each once.
func (r *identRun) numbersSQL(of func(ingest.IdentifyFeed) []int) string {
	var nos []string
	for _, f := range r.st.Feeds {
		for _, n := range of(f) {
			if s := strconv.Itoa(n); !slices.Contains(nos, s) {
				nos = append(nos, s)
			}
		}
	}
	return "'{" + strings.Join(nos, ",") + "}'::smallint[]"
}

// contextLinkSQL is the numbers of the link types the contexts of the keys of the feeds are of.
func (r *identRun) contextLinkSQL() string {
	return r.numbersSQL(func(f ingest.IdentifyFeed) []int { return f.ContextLinks })
}

// parentTypeSQL is the numbers of the types the contexts of the keys of the feeds name as parents.
func (r *identRun) parentTypeSQL() string {
	return r.numbersSQL(func(f ingest.IdentifyFeed) []int { return f.ContextParents })
}

// contextTypeSQL is the numbers of the types of the feeds whose keys begin with a context: the only types whose lines have a parent's number, by which the index of the
// keys is probed.
func (r *identRun) contextTypeSQL() string {
	return r.numbersSQL(func(f ingest.IdentifyFeed) []int {
		if len(f.ContextLinks) == 0 {
			return nil
		}
		return []int{f.TypeNo}
	})
}

// gone is a unit of the range of the run (identify_scope.go) and of the marking of what stands on keys that no record may hold any more: a range of the records of the run at a
// time finds the objects they moved away from and what their changed keys reach; units then add the records reached, and the last unit, when records moved away, finds what
// stands on those objects and makes its records records of the run, whose keys Go makes next. The places are Cur (the records done) and Cur2 (the last record when the
// marking began).
func (r *identRun) gone(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	if st.Cur < st.Cur2 {
		return r.goneRange(ctx, tx)
	}
	if more, err := r.widen(ctx, tx); more || err != nil {
		return err
	}
	if more, err := r.reach(ctx, tx); more || err != nil {
		return err
	}
	st.Marked = true
	added := st.Widened
	if st.Lost > 0 {
		standing, err := r.seedStanding(ctx, tx)
		if err != nil {
			return err
		}
		added += standing
	}
	if added == 0 {
		return r.toSlot(ctx, tx)
	}
	last, err := r.scanInt(ctx, tx, "read the last record", "SELECT max(rid) FROM "+r.t(pgschema.TableCalcRecord))
	if err != nil {
		return err
	}
	st.Phase, st.Cur, st.MaxRid = phaseRebuild, st.Cur2, int64(last)
	return r.analyze(ctx, tx, pgschema.TableCalcRecord)
}

// goneRange is the part of gone for the next range of the records of the run.
func (r *identRun) goneRange(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	hi := st.Cur + int64(st.Size)
	n, err := r.exec(ctx, tx, "find the objects the records moved away from", r.goneQuery(movedSQL), st.Cur, hi)
	if err != nil {
		return err
	}
	st.Lost += n
	if n, err = r.exec(ctx, tx, "find the objects that one record gives keys of", r.goneQuery(linkedSQL), st.Cur, hi); err != nil {
		return err
	}
	st.Lost += n
	if err := r.followRange(ctx, tx, st.Cur, min(hi, st.Cur2)); err != nil {
		return err
	}
	st.Cur = hi
	return nil
}

// identFollowed is a hook of the tests (Store.identFollowed).
type identFollowed func(ctx context.Context, r *identRun, tx *sql.Tx, lo, hi int64, rids string) error

// followRange follows the records of the range (lo, hi] that may reach something (identify_quiet.go).
func (r *identRun) followRange(ctx context.Context, tx *sql.Tx, lo, hi int64) error {
	// a KG that keeps nothing has nothing to reach
	if stored, err := r.hasStored(ctx, tx); !stored || err != nil {
		return err
	}
	rids, err := r.loud(ctx, tx, lo, hi)
	if err == nil && rids != "{}" {
		err = r.follow(ctx, tx, rids)
	}
	if err != nil || r.followed == nil {
		return err
	}
	return r.followed(ctx, r, tx, lo, hi, rids)
}

// follow marks what the changed keys of the records (an array of their numbers) reach and adds the records that share a key with them.
func (r *identRun) follow(ctx context.Context, tx *sql.Tx, rids string) error {
	// the marks come first: the widening leaves out the pairs they say join nothing
	if err := r.shaken(ctx, tx, rids); err != nil {
		return err
	}
	return r.widenRange(ctx, tx, widenFromSQL+" UNION "+widenOldSQL, rids)
}

// seedStanding makes the records of the marked objects and of what stands on them records of the run, and says how many it added.
func (r *identRun) seedStanding(ctx context.Context, tx *sql.Tx) (int, error) {
	// the statements read from the marks: without their number the database may read all of a table for them
	if err := r.analyze(ctx, tx, pgschema.TableCalcXKey); err != nil {
		return 0, err
	}
	if _, err := r.exec(ctx, tx, "find what stands on the marked objects", r.goneQuery(downSQL)); err != nil {
		return 0, err
	}
	if err := r.analyze(ctx, tx, pgschema.TableCalcXKey); err != nil {
		return 0, err
	}
	added, err := r.added(ctx, tx, "add the records of the marked objects", r.goneQuery(goneRecordsSQL+r.addRecords(goneFromSQL, "w.src_no = ANY({sources})")+addedSQL))
	if err != nil {
		return 0, err
	}
	if _, err := r.exec(ctx, tx, "leave the objects with a record that is not read", r.goneQuery(unreadSQL)); err != nil {
		return 0, err
	}
	if _, err := r.exec(ctx, tx, "note the marked objects that may be parents", r.goneQuery(staleSQL)); err != nil {
		return 0, err
	}
	r.st.Counts.Seeded += added
	return added, nil
}

// boundStep is the statement of a unit for what its pairs (ps, which pl gives) were bound to: the keys a marked object is given by them are keys a parent is found by,
// and a closed object that is bound is found as a parent.
func (r *identRun) boundStep(pl string) unitStep {
	held := ""
	if r.st.Lost > 0 {
		marked := bindOf("s", "b") + probe("1 AS one", "{xkey}", "g", "x.kind = "+expNum(xkGone)+" AND x.key_no = b.obj_no") + " ON CONFLICT DO NOTHING), "
		held = "h AS (INSERT INTO {xkey} (kind, key_no, key_hash) SELECT DISTINCT " + expNum(xkHeld) + "::smallint, b.obj_no, s.sig_hash FROM ps s" + marked +
			"ha AS (INSERT INTO {xkey} (kind, key_no, key_hash) SELECT DISTINCT " + expNum(xkHeldAt) + "::smallint, b.obj_no, int8send(s.ctx_no) || s.sig_hash FROM ps s" + marked
	}
	return unitStep{"note the objects the unit bound", "WITH " + pl + ", " + held + "u AS (SELECT DISTINCT b.obj_no FROM ps s" + bindOf("s", "b") + "), " +
		"c AS (SELECT u.obj_no FROM u" + probe("1 AS one", "{obj}", "o", "x.obj_no = u.obj_no AND x.retired_seq IS NOT NULL") + ") " +
		"INSERT INTO {xkey} (kind, key_no, key_hash) SELECT " + expNum(xkRevived) + "::smallint, c.obj_no, ''::bytea FROM c ON CONFLICT DO NOTHING", nil, false}
}
