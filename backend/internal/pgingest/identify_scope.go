package pgingest

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The range of an identification (ADR-0266 decision 9): the records of the objects that may move are records of the run before any object is given to a group.
//
// What may move them is a pair (a record and a feed that makes objects) whose set of keys is not the one that is kept (record_key). A side of such a pair (the keys it gave,
// the keys it gives) is followed unless a record the run does not change gives exactly that set of keys: the groups are made of the sets of keys that are given, so a set
// that is still given, or that was given before, changes none of them. A pair that only gains keys of the one object it is under (or weak keys that nobody else has) moves
// nothing either. Records whose sets of keys did not change never widen the range.
//
// What a followed side reaches is marked in calc_xkey: the objects (the one it is under, the one it was under before a merge, the ones its keys stand for and the ones whose
// id its keys make) and the keys. A unit then takes marks and adds the records of each: the records of an object, the records under it by the parent of their keys, the
// records that give a key, and the other key of a decision. Every object and key is marked once, so the range ends, and what a unit reads goes with what it adds and not
// with the KG.

// What a run knows of what the KG keeps (identState.Stored).
const (
	storedUnknown = iota
	storedNone    // the KG keeps no keys and no record stands on an object: there is nothing to reach (a first apply)
	storedSome
)

// The kinds of calc_xkey of the range: a mark is pending, then taken by a unit, then done, and the kind goes up by one each time.
const (
	xkObjNew int16 = 12 // an object to add the records of (the key is its number)
	xkKeyAt  int16 = 15 // a key to add the records that give it (the key is ctx_no * scopeCtxStep + type_no, and the signature)
	// a pair of a new record that joins nothing (the key is rid * 1024 + feed_no): it is not widened from (identify_widen.go)
	xkSettled int16 = 18
)

// scopeCtxStep packs the parent and the type of a key into the number of a mark: a type number is a smallint.
const scopeCtxStep = 32768

// comboSQL is the text a key of the table alias is compared by: the sets of keys of a pair are equal when their texts, in order, are.
func comboSQL(alias string) string {
	a := alias + "."
	return a + "type_no || ':' || encode(" + a + "sig_hash, 'hex') || ':' || COALESCE(" + a + "anc_types::text, '') || COALESCE(" + a + "anc_sigs::text, '')"
}

// comboOf is the set of keys of the rows of from, which have the alias z.
func comboOf(from string) string {
	return "(SELECT string_agg(" + comboSQL("z") + ", ',' ORDER BY " + comboSQL("z") + ") FROM " + from + ")"
}

// changedRecord says that the run changes the record of the row alias: its kept keys are not the ones it gives after the run.
func changedRecord(alias string) string {
	a := alias + "."
	return "(SELECT true FROM {rec} cc WHERE cc.src_no = " + a + "src_no AND cc.dataset_no = " + a + "dataset_no AND cc.key = " + a + "key AND cc.why <> {UNSOLVED} LIMIT 1) IS NOT NULL"
}

// decisionsSQL are the keys of the decisions, each with the other key of its pair.
const decisionsSQL = "dec AS (SELECT DISTINCT t.type_no, v.own, v.other FROM unnest($1::text::bigint[], $2::text::bytea[], $3::text::bytea[]) t(type_no, a, b) " +
	"CROSS JOIN LATERAL (VALUES (t.a, t.b), (t.b, t.a)) v(own, other))"

// keyHeld says that some record gives the key (type, parent, signature).
func keyHeld(typ, ctx, sig string) string {
	return "((SELECT true FROM {rkey} x WHERE x.type_no = " + typ + " AND x.ctx_no = " + ctx + " AND x.sig_hash = " + sig + " LIMIT 1) IS NOT NULL)"
}

// shakenSQL marks what the pairs of the records ($4) that change their keys reach.
func shakenSQL() string {
	return "WITH {feeds}, " + decisionsSQL + ", " +
		"r AS MATERIALIZED (SELECT c.rid, c.src_no, c.dataset_no, c.key, c.why FROM {rec} c WHERE c.rid = ANY($4::text::bigint[])), " +
		// the keys the pairs give now (nk) and the keys kept (ok)
		"nk AS MATERIALIZED (SELECT r.rid, r.src_no, k.* FROM r CROSS JOIN LATERAL (SELECT y.feed_no, y.key_ord, y.type_no, y.sig_hash, y.cand_ref, y.anc_types, y.anc_sigs " +
		"FROM {key} y WHERE y.rid = r.rid AND NOT y.held OFFSET 0) k JOIN feeds f ON f.src_no = r.src_no AND f.feed_no = k.feed_no AND f.creates WHERE r.why NOT IN ({CLOSED})), " +
		"ok AS MATERIALIZED (SELECT r.rid, r.src_no, k.* FROM r CROSS JOIN LATERAL (SELECT y.feed_no, y.key_ord, y.type_no, y.ctx_no, y.sig_hash, y.cand_ref, y.anc_types, y.anc_sigs, y.before_no " +
		"FROM {rkey} y WHERE y.src_no = r.src_no AND y.dataset_no = r.dataset_no AND y.key = r.key OFFSET 0) k JOIN feeds f ON f.src_no = r.src_no AND f.feed_no = k.feed_no AND f.creates), " +
		"nc AS (SELECT z.rid, z.feed_no, string_agg(" + comboSQL("z") + ", ',' ORDER BY " + comboSQL("z") + ") AS c FROM nk z GROUP BY z.rid, z.feed_no), " +
		"oc AS (SELECT z.rid, z.feed_no, string_agg(" + comboSQL("z") + ", ',' ORDER BY " + comboSQL("z") + ") AS c FROM ok z GROUP BY z.rid, z.feed_no), " +
		// the pairs whose set of keys is not the kept one, with the object each is under
		"df AS MATERIALIZED (SELECT rid, feed_no, nc.c AS now_c, oc.c AS was_c FROM nc FULL JOIN oc USING (rid, feed_no) WHERE nc.c IS DISTINCT FROM oc.c), " +
		"cur AS MATERIALIZED (SELECT df.rid, df.feed_no, (SELECT x.target_no FROM {rref} x WHERE x.src_no = r.src_no AND x.dataset_no = r.dataset_no AND x.key = r.key " +
		"AND x.role = {IDENT} AND x.def_no = df.feed_no AND x.state = {FOUND} LIMIT 1) AS obj FROM df JOIN r ON r.rid = df.rid), " +
		// the keys of both sides of those pairs, with the parent each is under, the object its line stands for and the one whose id it makes
		"dk AS (SELECT n.rid, n.src_no, n.feed_no, true AS is_now, n.key_ord, n.type_no, n.sig_hash, n.cand_ref, n.anc_types, n.anc_sigs, NULL::bigint AS kept_ctx, NULL::bigint AS before_no " +
		"FROM df JOIN nk n ON n.rid = df.rid AND n.feed_no = df.feed_no UNION ALL SELECT o.rid, o.src_no, o.feed_no, false, o.key_ord, o.type_no, o.sig_hash, o.cand_ref, o.anc_types, o.anc_sigs, o.ctx_no, o.before_no " +
		"FROM df JOIN ok o ON o.rid = df.rid AND o.feed_no = df.feed_no), " +
		"kl AS MATERIALIZED (SELECT k.rid, k.feed_no, k.is_now, k.type_no, k.sig_hash, k.before_no, CASE WHEN k.is_now THEN p.ctx_no ELSE k.kept_ctx END AS ctx_no, " +
		"l.obj_no AS line, w.obj_no AS owner, COALESCE(ko.strong, true) AS strong, ko.model_ord AS ord, " +
		"((SELECT true FROM dec e WHERE e.type_no = k.type_no AND p.ctx_no = 0 AND e.own = k.sig_hash LIMIT 1) IS NOT NULL) AS decided " +
		"FROM dk k{CHAIN} CROSS JOIN LATERAL (SELECT {PARENT} AS ctx_no, {SIG} AS line_sig) p " +
		"LEFT JOIN kord ko ON ko.src_no = k.src_no AND ko.feed_no = k.feed_no AND ko.key_ord = k.key_ord " +
		"LEFT JOIN LATERAL (SELECT y.obj_no FROM {okey} y WHERE y.type_no = k.type_no AND y.ctx_no = p.ctx_no AND y.sig_hash = p.line_sig LIMIT 1) l ON true " +
		"LEFT JOIN LATERAL (SELECT y.obj_no FROM {obj} y WHERE y.ref = k.cand_ref LIMIT 1) w ON true), " +
		// the pairs that move nothing: they lose no key, and what they give stands for one object (the one they are under), or is weak and nobody else's
		"ky AS (SELECT rid, feed_no, type_no, ctx_no, sig_hash, bool_or(is_now) AS n, bool_or(NOT is_now) AS w, min(line) AS line, min(owner) AS owner, " +
		"bool_or(strong) AS strong, min(ord) AS ord, bool_or(decided) AS decided FROM kl GROUP BY rid, feed_no, type_no, ctx_no, sig_hash), " +
		"calm AS MATERIALIZED (SELECT y.rid, y.feed_no, NOT bool_or(y.w) AND c.obj IS NULL AND count(*) > 1 AS fresh FROM ky y JOIN cur c ON c.rid = y.rid AND c.feed_no = y.feed_no GROUP BY y.rid, y.feed_no, c.obj " +
		"HAVING NOT bool_or(y.w AND NOT y.n) AND count(DISTINCT y.line) = 1 AND NOT bool_or(y.decided) AND (c.obj IS NULL OR c.obj = min(y.line)) " +
		"AND NOT bool_or(y.n AND y.line IS NULL AND (y.strong OR y.owner IS NOT NULL OR y.ctx_no IS NULL OR " + keyHeld("y.type_no", "y.ctx_no", "y.sig_hash") + ")) " +
		"AND NOT bool_or(y.n AND NOT y.w AND y.strong AND y.line IS NOT NULL AND " + otherValue("y") + ")), " +
		// the calm pairs of two keys or more of the records that are new: one whose set of keys a record the run does not change gives already joins nothing
		"nw AS MATERIALIZED (SELECT df.rid, df.feed_no, df.now_c AS c FROM calm m JOIN df ON df.rid = m.rid AND df.feed_no = m.feed_no WHERE m.fresh), " +
		// the sides of the other pairs, and among their sets of keys the ones a record the run does not change gives, each set looked for once
		"sd AS (SELECT df.rid, df.feed_no, s.is_now, s.c FROM df CROSS JOIN LATERAL (VALUES (true, df.now_c), (false, df.was_c)) s(is_now, c) " +
		"WHERE s.c IS NOT NULL AND NOT EXISTS (SELECT 1 FROM calm m WHERE m.rid = df.rid AND m.feed_no = df.feed_no)), " +
		"cb AS (SELECT DISTINCT ON (sd.c) sd.c, k.type_no, k.ctx_no, k.sig_hash FROM (SELECT * FROM sd UNION ALL SELECT rid, feed_no, true, c FROM nw) sd JOIN kl k ON k.rid = sd.rid AND k.feed_no = sd.feed_no AND k.is_now = sd.is_now " +
		"ORDER BY sd.c, k.strong DESC, k.type_no, k.sig_hash), " +
		"still AS MATERIALIZED (SELECT cb.c FROM cb CROSS JOIN LATERAL (SELECT 1 FROM (SELECT x.src_no, x.dataset_no, x.key, x.feed_no FROM {rkey} x " +
		"WHERE x.type_no = cb.type_no AND x.ctx_no = cb.ctx_no AND x.sig_hash = cb.sig_hash OFFSET 0) h JOIN feeds f ON f.src_no = h.src_no AND f.feed_no = h.feed_no AND f.creates " +
		"WHERE NOT " + changedRecord("h") + " AND " + comboOf("{rkey} z WHERE z.src_no = h.src_no AND z.dataset_no = h.dataset_no AND z.key = h.key AND z.feed_no = h.feed_no") +
		" = cb.c LIMIT 1) g), " +
		"ex AS MATERIALIZED (SELECT sd.rid, sd.feed_no, sd.is_now FROM sd WHERE NOT EXISTS (SELECT 1 FROM still s WHERE s.c = sd.c)), " +
		"ek AS (SELECT k.*, r.src_no, r.dataset_no, r.key FROM ex JOIN kl k ON k.rid = ex.rid AND k.feed_no = ex.feed_no AND k.is_now = ex.is_now JOIN r ON r.rid = ex.rid), " +
		// an object or a key that only the row of the pair stands on reaches nothing: the row is in the run already
		"mo AS (SELECT ek.src_no, ek.dataset_no, ek.key, v.obj FROM ek CROSS JOIN LATERAL (VALUES (ek.line), (ek.owner), (ek.before_no)) v(obj) WHERE v.obj IS NOT NULL " +
		"UNION SELECT r.src_no, r.dataset_no, r.key, c.obj FROM ex JOIN cur c ON c.rid = ex.rid AND c.feed_no = ex.feed_no JOIN r ON r.rid = ex.rid WHERE NOT ex.is_now AND c.obj IS NOT NULL), " +
		"m AS (SELECT {XOBJ}::smallint AS kind, mo.obj AS no, ''::bytea AS hash FROM mo WHERE " + othersOnObject("mo") + " " +
		"UNION SELECT {XKEY}::smallint, ek.ctx_no * {STEP} + ek.type_no, ek.sig_hash FROM ek WHERE ek.ctx_no IS NOT NULL AND (ek.decided OR " +
		"(SELECT true FROM {rkey} x WHERE x.type_no = ek.type_no AND x.ctx_no = ek.ctx_no AND x.sig_hash = ek.sig_hash AND " + notRow("x", "ek") + " LIMIT 1) IS NOT NULL)), " +
		"ins AS (INSERT INTO {xkey} (kind, key_no, key_hash) SELECT kind, no, hash FROM m UNION ALL " +
		"SELECT {XSET}::smallint, nw.rid * 1024 + nw.feed_no, ''::bytea FROM nw WHERE EXISTS (SELECT 1 FROM still s WHERE s.c = nw.c) ON CONFLICT DO NOTHING) " +
		// whether an object that has something besides the changed pair is reached: then records may move between objects (identify_parents.go)
		"SELECT (SELECT true FROM m WHERE kind = {XOBJ} LIMIT 1) IS NOT NULL"
}

// otherValue says that the object the line of the key of the row stands for has another value of the key's scheme or properties. A record that then gives one of the values
// alone says other values than the object, so the value may be nobody's (decision 2.4): the records of the object have to be judged again with it.
func otherValue(row string) string {
	return "(SELECT true FROM {okey} ol CROSS JOIN LATERAL (SELECT 1 FROM {rkey} x JOIN kord o ON o.src_no = x.src_no AND o.feed_no = x.feed_no AND o.key_ord = x.key_ord " +
		"WHERE x.type_no = ol.type_no AND x.ctx_no = ol.ctx_no AND x.sig_hash = ol.sig_hash AND o.model_ord = " + row + ".ord LIMIT 1) h " +
		"WHERE ol.obj_no = " + row + ".line AND ol.type_no = " + row + ".type_no AND ol.sig_hash <> " + row + ".sig_hash LIMIT 1) IS NOT NULL"
}

// notRow says that the record of the row x is not the one of the row own.
func notRow(x, own string) string {
	return "(" + x + ".src_no, " + x + ".dataset_no, " + x + ".key) <> (" + own + ".src_no, " + own + ".dataset_no, " + own + ".key)"
}

// othersOnObject says that the object of the row (alias m, with obj and the record it was reached from) has something besides that record: another record under it, or
// something under it by the parent of a key or by a link of a context.
func othersOnObject(m string) string {
	return "(COALESCE((SELECT true FROM {rref} y WHERE y.target_no = " + m + ".obj AND y.role = {IDENT} AND y.state = {FOUND} AND " + notRow("y", m) + " LIMIT 1), " +
		"(SELECT true FROM unnest({ctxtypes}) t(type_no) CROSS JOIN LATERAL (SELECT 1 FROM {rkey} x WHERE x.type_no = t.type_no AND x.ctx_no = " + m + ".obj LIMIT 1) h LIMIT 1), " +
		"(SELECT true FROM {okey} l WHERE l.type_no = ANY({ctxtypes}) AND l.ctx_no = " + m + ".obj LIMIT 1), " +
		"(SELECT true FROM {link} e WHERE e.dst = " + m + ".obj AND e.type_no = ANY({ctxlinks}) LIMIT 1), false))"
}

// takeMarksSQL takes some of the pending marks ($1 of them) for a unit.
const takeMarksSQL = "UPDATE {xkey} SET kind = kind + 1 WHERE ctid = ANY(ARRAY(SELECT ctid FROM {xkey} WHERE kind = ANY('{{XOBJ},{XKEY}}'::smallint[]) LIMIT $1))"

// doneMarksSQL ends the marks a unit took.
const doneMarksSQL = "UPDATE {xkey} SET kind = kind + 1 WHERE kind = ANY('{{XOBJT},{XKEYT}}'::smallint[])"

// reachFromSQL are the raw records of the pairs the taken marks reach.
const reachFromSQL = "(SELECT DISTINCT src_no, dataset_no, key FROM u) d CROSS JOIN LATERAL (SELECT z.* FROM {raw} z WHERE z.src_no = d.src_no AND z.dataset_no = d.dataset_no " +
	"AND z.key = d.key OFFSET 0) w"

// reachSQL adds the records the taken marks reach (add, identify_kept.go addRecords of reachFromSQL), and marks what those reach in turn. It gives how many records it added.
func reachSQL(add string) string {
	return "WITH {feeds}, " + decisionsSQL + ", " +
		"ob AS (SELECT key_no AS obj FROM {xkey} WHERE kind = {XOBJT}), " +
		"kt AS (SELECT (key_no % {STEP})::smallint AS type_no, key_no / {STEP} AS ctx_no, key_hash AS sig_hash FROM {xkey} WHERE kind = {XKEYT}), " +
		// the pairs of the objects, the pairs under them and the pairs that give the keys: of the feeds the run was given, since a record of another feed cannot be read
		"hits AS (SELECT h.src_no, h.dataset_no, h.key, h.feed_no FROM ob CROSS JOIN LATERAL (SELECT x.src_no, x.dataset_no, x.key, x.def_no AS feed_no " +
		"FROM {rref} x WHERE x.target_no = ob.obj AND x.role = {IDENT} AND x.state = {FOUND} OFFSET 0) h " +
		"UNION SELECT h.src_no, h.dataset_no, h.key, h.feed_no FROM ob CROSS JOIN unnest({ctxtypes}) t(type_no) CROSS JOIN LATERAL (SELECT x.src_no, x.dataset_no, x.key, x.feed_no " +
		"FROM {rkey} x WHERE x.type_no = t.type_no AND x.ctx_no = ob.obj OFFSET 0) h " +
		"UNION SELECT h.src_no, h.dataset_no, h.key, h.feed_no FROM kt CROSS JOIN LATERAL (SELECT x.src_no, x.dataset_no, x.key, x.feed_no " +
		"FROM {rkey} x WHERE x.type_no = kt.type_no AND x.ctx_no = kt.ctx_no AND x.sig_hash = kt.sig_hash OFFSET 0) h), " +
		"u AS MATERIALIZED (SELECT q.* FROM hits q JOIN feeds f ON f.src_no = q.src_no AND f.feed_no = q.feed_no), " +
		add + ", " +
		// what the pairs of the feeds that make objects stand on and give: a row is followed by the feed it was reached by, and by no other
		"cu AS (SELECT u.* FROM u JOIN feeds f ON f.src_no = u.src_no AND f.feed_no = u.feed_no AND f.creates), " +
		"pk AS MATERIALIZED (SELECT k.* FROM cu CROSS JOIN LATERAL (SELECT y.type_no, y.ctx_no, y.sig_hash, y.cand_ref, y.anc_types, y.anc_sigs, y.before_no " +
		"FROM {rkey} y WHERE y.src_no = cu.src_no AND y.dataset_no = cu.dataset_no AND y.key = cu.key AND y.feed_no = cu.feed_no OFFSET 0) k), " +
		"m AS (SELECT {XOBJ}::smallint AS kind, x.obj AS no, ''::bytea AS hash FROM cu CROSS JOIN LATERAL (SELECT y.target_no AS obj FROM {rref} y WHERE y.src_no = cu.src_no " +
		"AND y.dataset_no = cu.dataset_no AND y.key = cu.key AND y.role = {IDENT} AND y.def_no = cu.feed_no AND y.state = {FOUND} LIMIT 1) x WHERE x.obj IS NOT NULL " +
		"UNION SELECT {XOBJ}::smallint, v.obj, ''::bytea FROM pk k{CHAIN} CROSS JOIN LATERAL (VALUES (k.before_no), " +
		"((SELECT l.obj_no FROM {okey} l WHERE l.type_no = k.type_no AND l.ctx_no = {PARENT} AND l.sig_hash = {SIG} LIMIT 1)), " +
		"((SELECT o.obj_no FROM {obj} o WHERE o.ref = k.cand_ref LIMIT 1))) v(obj) WHERE v.obj IS NOT NULL " +
		// the objects under an object, by the lines of their keys and by the links the contexts make
		"UNION SELECT {XOBJ}::smallint, h.obj, ''::bytea FROM ob CROSS JOIN LATERAL (SELECT l.obj_no AS obj FROM {okey} l WHERE l.type_no = ANY({ctxtypes}) AND l.ctx_no = ob.obj " +
		"UNION ALL SELECT e.src FROM {link} e WHERE e.dst = ob.obj AND e.type_no = ANY({ctxlinks})) h " +
		"UNION SELECT {XKEY}::smallint, k.ctx_no * {STEP} + k.type_no, k.sig_hash FROM pk k WHERE k.ctx_no IS NOT NULL " +
		"UNION SELECT {XKEY}::smallint, q.type_no::bigint, e.other FROM (SELECT type_no, ctx_no, sig_hash FROM kt UNION SELECT type_no, ctx_no, sig_hash FROM pk) q " +
		"JOIN dec e ON e.type_no = q.type_no AND e.own = q.sig_hash WHERE q.ctx_no = 0), " +
		// a mark that a unit has taken is not pending again
		"mk AS (INSERT INTO {xkey} (kind, key_no, key_hash) SELECT m.kind, m.no, m.hash FROM m WHERE (SELECT true FROM {xkey} z WHERE z.kind = ANY(ARRAY[m.kind + 1, m.kind + 2]::smallint[]) " +
		"AND z.key_no = m.no AND z.key_hash = m.hash LIMIT 1) IS NULL ON CONFLICT DO NOTHING RETURNING 1)" + addedSQL
}

// scopeQuery writes the names and the numbers of the statements of the range.
func (r *identRun) scopeQuery(query string) string {
	closed := expNum(pgschema.CalcWhyClosed) + ", " + expNum(pgschema.CalcWhyReleased)
	// the parents are looked for only in a run whose keys have them: the joins of the chains cost a key that has none as well
	chain, parent, sig := "", "0::bigint", "k.sig_hash"
	if r.hasContexts() {
		chain, parent, sig = chainBy(indexedSQL, r.branches()), keyParentSQL(), sigSQL()
	}
	query = strings.NewReplacer("{CHAIN}", chain, "{PARENT}", parent, "{SIG}", sig).Replace(query)
	return r.q(strings.NewReplacer("{rkey}", r.t(pgschema.TableRecordKey), "{rref}", r.t(pgschema.TableRecordRef), "{raw}", r.t(pgschema.TableRawRecord), "{link}", r.t(pgschema.TableLink),
		"{UNSOLVED}", strconv.Itoa(int(whyUnresolved)), "{CLOSED}", closed, "{IDENT}", roleIdent,
		"{FOUND}", stateFound, "{ctxtypes}", r.contextTypeSQL(), "{ctxlinks}", r.contextLinkSQL(), "{STEP}", strconv.Itoa(scopeCtxStep),
		"{XSET}", expNum(xkSettled), "{XOBJ}", expNum(xkObjNew), "{XOBJT}", expNum(xkObjNew+1), "{XKEY}", expNum(xkKeyAt), "{XKEYT}", expNum(xkKeyAt+1)).Replace(query))
}

// decisionArrays are the keys of every decision as the arrays decisionsSQL unnests.
func (r *identRun) decisionArrays() []any {
	types, as, bs, _ := r.excArrays(true)
	dtypes, das, dbs, _ := r.excArrays(false)
	join := func(x, y string) string {
		return "{" + strings.Trim(strings.Trim(x, "{}")+","+strings.Trim(y, "{}"), ",") + "}"
	}
	return []any{join(types, dtypes), join(as, das), join(bs, dbs)}
}

// hasStored says, once for a run, whether the KG keeps anything a range could reach.
func (r *identRun) hasStored(ctx context.Context, tx *sql.Tx) (bool, error) {
	st := r.st
	if st.Stored == storedUnknown {
		n, err := r.scanInt(ctx, tx, "see whether the KG keeps records", "SELECT count(*) FROM (SELECT 1 WHERE (SELECT true FROM "+r.t(pgschema.TableRecordKey)+
			" LIMIT 1) OR (SELECT true FROM "+r.t(pgschema.TableRecordRef)+" LIMIT 1)) x")
		if err != nil {
			return false, err
		}
		st.Stored = storedNone
		if n > 0 {
			st.Stored = storedSome
		}
	}
	return st.Stored == storedSome, nil
}

// shaken marks what the pairs of the records (an array of their numbers) that change their keys reach.
func (r *identRun) shaken(ctx context.Context, tx *sql.Tx, rids string) error {
	const what = "mark what the changed keys reach"
	query, args := r.scopeQuery(shakenSQL()), append(r.decisionArrays(), rids)
	r.saw(tx, what, query, args...)
	var changed bool
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&changed); err != nil {
		return dbErr(err, what)
	}
	r.st.Moves = r.st.Moves || changed
	return nil
}

// reach is a unit that adds the records some of the marks reach, and says whether there were marks.
func (r *identRun) reach(ctx context.Context, tx *sql.Tx) (bool, error) {
	st := r.st
	if st.Stored != storedSome {
		return false, nil
	}
	if !st.Measured {
		// the statements read from the marks: without their number the database may read all of a table for them
		if err := r.analyze(ctx, tx, pgschema.TableCalcXKey); err != nil {
			return false, err
		}
		st.Measured = true
	}
	taken, err := r.exec(ctx, tx, "take marks of the range", r.scopeQuery(takeMarksSQL), st.Size)
	if err != nil || taken == 0 {
		return false, err
	}
	added, err := r.added(ctx, tx, "add the records the range reaches", r.scopeQuery(reachSQL(r.addRecords(reachFromSQL, "true"))), r.decisionArrays()...)
	if err != nil {
		return false, err
	}
	if _, err := r.exec(ctx, tx, "end the marks taken", r.scopeQuery(doneMarksSQL)); err != nil {
		return false, err
	}
	if added == 0 {
		return true, nil
	}
	st.Widened += added
	st.Counts.Seeded += added
	// what shares a key with these records is reached by their marks, so the widening by keys does not look at them again
	last, err := r.scanInt(ctx, tx, "read the last record", "SELECT max(rid) FROM "+r.t(pgschema.TableCalcRecord))
	st.Wide = last
	return true, err
}
