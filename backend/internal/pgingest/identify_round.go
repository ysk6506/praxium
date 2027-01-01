package pgingest

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// A round of the identification (ingestion-at-scale-identity.md 2.2): the keys whose parents are found become slots, the records that
// share a slot's key become groups (the smallest number of a group reaches all of it, a turn at a time), and every group gets an
// object. A round ends with the objects of the records that did not have a parent when it began, so the next round finds them.

// q writes the names of the tables and the numbers of the unit into a statement.
func (r *identRun) q(query string) string {
	pairs := []string{
		"{slot}", r.t(pgschema.TableCalcSlot), "{label}", r.t(pgschema.TableCalcLabel), "{klabel}", r.t(pgschema.TableCalcKLabel), "{bind}", r.t(pgschema.TableCalcBind),
		"{key}", r.t(pgschema.TableCalcKey), "{newkey}", r.t(pgschema.TableCalcNewKey), "{dropped}", r.t(pgschema.TableCalcDropped),
		"{newobj}", r.t(pgschema.TableCalcNewObj), "{ask}", r.t(pgschema.TableCalcAsk), "{ref}", r.t(pgschema.TableCalcRef),
		"{prob}", r.t(pgschema.TableCalcProblem), "{obj}", r.t(pgschema.TableObject), "{okey}", r.t(pgschema.TableObjectKey), "{idev}", r.t(pgschema.TableIdentityEvent),
		"{rec}", r.t(pgschema.TableCalcRecord), "{claim}", r.t(pgschema.TableCalcClaim), "{ident}", r.t(pgschema.TableObjectIdentifier),
		"{xkey}", r.t(pgschema.TableCalcXKey), "{rkey}", r.t(pgschema.TableRecordKey), "{rref}", r.t(pgschema.TableRecordRef),
		"{group}", r.t(pgschema.TableCalcGroup), "{gkey}", r.t(pgschema.TableCalcGKey), "{grec}", r.t(pgschema.TableCalcGRec), "{ban}", r.t(pgschema.TableCalcBan),
		"{cand}", r.t(pgschema.TableCalcCand), "{gmem}", r.t(pgschema.TableCalcGMem), "{mem}", r.t(pgschema.TableCalcMemory), "{place}", r.t(pgschema.TableCalcPlace),
		"{R}", strconv.Itoa(r.st.Round), "{F}", strconv.Itoa(r.st.Turn), "{feeds}", r.feedSQL(),
	}
	return strings.NewReplacer(pairs...).Replace(query)
}

// lookupSQL is the object the index has for a key: the identification index, else a key bound in an earlier round of the run.
func lookupSQL(typ, ctx, sig string) string {
	return "COALESCE((SELECT n.obj_no FROM {newkey} n WHERE n.type_no = " + typ + " AND n.ctx_no = " + ctx + " AND n.sig_hash = " + sig + "), " +
		"(SELECT o.obj_no FROM {okey} o WHERE o.type_no = " + typ + " AND o.ctx_no = " + ctx + " AND o.sig_hash = " + sig + "))"
}

// standingSQL is the object a key of a parent stands for: lookupSQL (a key the run binds is where the run puts it, also when the index has it on another object that
// the record moved from), but a line of the index is found only when it would be in a KG built from nothing (ADR-0265). A line of an object
// of xkGone (identify_gone.go) is found once a record bound to the object in this run gives its key (xkHeld), and a line of an object the KG has closed once a record of
// the run has been bound to it (xkRevived).
func standingSQL(typ, ctx, sig string) string {
	return standingIf(typ, ctx, sig, "")
}

// standingIf is standingSQL with a further condition on the line of the index (the alias o).
func standingIf(typ, ctx, sig, more string) string {
	return "COALESCE((SELECT n.obj_no FROM {newkey} n WHERE n.type_no = " + typ + " AND n.ctx_no = " + ctx + " AND n.sig_hash = " + sig + "), " +
		"(SELECT o.obj_no FROM {okey} o WHERE o.type_no = " + typ + " AND o.ctx_no = " + ctx + " AND o.sig_hash = " + sig +
		" AND (NOT EXISTS (SELECT 1 FROM {xkey} g WHERE g.kind = " + expNum(xkGone) + " AND g.key_no = o.obj_no) OR EXISTS (SELECT 1 FROM {xkey} h WHERE h.kind = " +
		expNum(xkHeld) + " AND h.key_no = o.obj_no AND h.key_hash = o.sig_hash))" +
		" AND (EXISTS (SELECT 1 FROM {obj} a WHERE a.obj_no = o.obj_no AND a.retired_seq IS NULL) OR EXISTS (SELECT 1 FROM {xkey} v WHERE v.kind = " + expNum(xkRevived) +
		" AND v.key_no = o.obj_no))" + more + "))"
}

// chainSQL is the lateral joins that find the parents of a key (alias k, with anc_types and anc_sigs), from the farthest down to the
// nearest: the parent of the key is the object the nearest one finds, and it is NULL when one of them is not found. A key with no
// parent has the context 0. The columns d.n1 (how many parents the chain of the first context has) and ctx are the result.
//
// A key that begins with several contexts (ADR-0262) has the chains of them one after another in the arrays, each after the one before and
// a separator between (ingest.AncestorSeparator): the joins of the chain of the second context read the arrays from the place d.s1 (the
// separator before it) and the third from d.s2. A key with one context has the arrays of its chain and no separator, as before, so for it
// the joins of the second and third chain have nothing to do (their count d.n2 and d.n3 is 0).
//
// branches is how many contexts the keys the statement reads have at most. A chain after that is not looked up, its parent is NULL: each lookup is a part of the
// statement that the database plans, and planning all of them for keys that cannot have them takes longer than the statement runs.
func chainSQL(branches int) string {
	return chainBy(standingSQL, branches)
}

// chainBy is chainSQL with the object a key of a parent stands for given by lookup.
func chainBy(lookup func(typ, ctx, sig string) string, branches int) string {
	sep := "(-1)::smallint"
	var b strings.Builder
	b.WriteString(" CROSS JOIN LATERAL (SELECT t.s1, t.s2, CASE WHEN t.s1 IS NULL THEN t.tot ELSE t.s1 - 1 END AS n1, " +
		"CASE WHEN t.s1 IS NULL THEN 0 WHEN t.s2 IS NULL THEN t.tot - t.s1 ELSE t.s2 - t.s1 - 1 END AS n2, CASE WHEN t.s2 IS NULL THEN 0 ELSE t.tot - t.s2 END AS n3 " +
		"FROM (SELECT COALESCE(cardinality(k.anc_types), 0) AS tot, array_position(k.anc_types, " + sep + ") AS s1, " +
		"CASE WHEN array_position(k.anc_types, " + sep + ") IS NULL THEN NULL ELSE array_position(k.anc_types, " + sep + ", array_position(k.anc_types, " + sep + ") + 1) END AS s2) t) d")
	offsets := [maxBranches]string{"0", "d.s1", "d.s2"}
	for br := 1; br <= maxBranches; br++ {
		n, off := "d.n"+strconv.Itoa(br), offsets[br-1]
		for i := 4; i >= 1; i-- {
			ctx := "0"
			if i < 4 {
				ctx = "COALESCE(l" + strconv.Itoa(br) + strconv.Itoa(i+1) + ".o, 0)"
			}
			cond := n + " >= " + strconv.Itoa(i)
			if i < 4 {
				cond += " AND (" + n + " < " + strconv.Itoa(i+1) + " OR l" + strconv.Itoa(br) + strconv.Itoa(i+1) + ".o IS NOT NULL)"
			}
			if br > branches {
				fmt.Fprintf(&b, " CROSS JOIN (SELECT NULL::bigint AS o) l%d%d", br, i)
				continue
			}
			idx := off + " + " + strconv.Itoa(i)
			fmt.Fprintf(&b, " LEFT JOIN LATERAL (SELECT %s AS o WHERE %s) l%d%d ON true", lookup("k.anc_types["+idx+"]", ctx, "k.anc_sigs["+idx+"]"), cond, br, i)
		}
	}
	return b.String()
}

// indexedSQL is the object the index of the keys has for a key, for the statements that read the KG as it is (no new key, no mark of the run).
func indexedSQL(typ, ctx, sig string) string {
	return "(SELECT o.obj_no FROM {okey} o WHERE o.type_no = " + typ + " AND o.ctx_no = " + ctx + " AND o.sig_hash = " + sig + ")"
}

// keyParentSQL is the object the parent of a key (alias k) is, after chainBy(indexedSQL, 1): the parent of the first context, which is the context of the line of the
// key; 0 for a key with no parent and NULL when the KG has no parent.
func keyParentSQL() string {
	return "(CASE WHEN k.anc_types IS NULL THEN 0 ELSE " + parentSQL(1) + " END)"
}

// maxBranches is how many contexts a key has at most.
const maxBranches = ingest.MaxKeyContexts

// branches is how many contexts the keys of the run's feeds have at most, at least 1.
func (r *identRun) branches() int {
	n := 1
	for _, f := range r.st.Feeds {
		for _, k := range f.Keys {
			n = max(n, len(k.Contexts))
		}
	}
	return n
}

// parentSQL is the number of the parent that the chain of the context br (1 the first) of the key found: 0 when the key has no such context, and NULL when
// the chain is not found (or is deeper than a mapping may write). It needs chainSQL.
func parentSQL(br int) string {
	n, l := "d.n"+strconv.Itoa(br), "l"+strconv.Itoa(br)+"1.o"
	return "(CASE WHEN " + n + " = 0 THEN 0 WHEN " + n + " > 4 THEN NULL ELSE " + l + " END)"
}

// ctxSQL is the context of the key that chainSQL found, NULL when it is not found: the number of the parent of the first context, or NULL
// when a context after it has no parent found.
var ctxSQL = "(CASE WHEN " + parentSQL(2) + " IS NULL OR " + parentSQL(3) + " IS NULL THEN NULL ELSE " + parentSQL(1) + " END)"

// refOfSQL is the id of the object that has the number the expression gives: an object of the KG, or one this run made.
func refOfSQL(no string) string {
	return "COALESCE((SELECT o.ref FROM {obj} o WHERE o.obj_no = " + no + "), (SELECT n.ref FROM {newobj} n WHERE n.obj_no = " + no + "))"
}

// extraRefsSQL is the ids of the parents of the contexts after the first of the key, joined by commas (ADR-0262), NULL for a key that has one context or none.
func extraRefsSQL() string {
	return "(CASE WHEN d.n2 = 0 THEN NULL WHEN d.n3 = 0 THEN " + refOfSQL(parentSQL(2)) + " ELSE " + refOfSQL(parentSQL(2)) + " || ',' || " + refOfSQL(parentSQL(3)) + " END)"
}

// mixSQL is graph.ParentMix in SQL: the first 16 bytes of the hash of the tag, the number of the context (br, 2 or 3) and the id of the parent.
func mixSQL(br int, ref string) string {
	return "substring(sha256(convert_to('praxium.keyctx.v1', 'UTF8') || '\\x1f'::bytea || '\\x0" + strconv.Itoa(br) + "'::bytea || '\\x1f'::bytea || convert_to(" + ref + ", 'UTF8')) from 1 for 16)"
}

// xorSQL is the exclusive or of two byte strings of 16 bytes, each of the expressions evaluated once: the database has no such operator on bytea, so each half is taken as a
// number of 8 bytes.
func xorSQL(a, b string) string {
	half := func(from string) string {
		num := func(col string) string {
			return "(('x' || encode(substring(m." + col + " from " + from + " for 8), 'hex'))::bit(64)::bigint)"
		}
		return "int8send(" + num("x") + " # " + num("y") + ")"
	}
	return "(SELECT " + half("1") + " || " + half("9") + " FROM (SELECT " + a + " AS x, " + b + " AS y) m)"
}

// sigSQL is the signature the index has for the key of the row k: the signature the preparation made for a key with one context or none, and, for a key
// with several, that signature with the mix of the parents of the contexts after the first taken in by exclusive or (ADR-0262, graph.MixKeySignature), so that two keys that
// differ in a parent are two keys, as two that differ in the first parent are: the number of the first parent is the context of the index and the others cannot be in it. The
// mix is of the ids of the parents, which a run does not change when it is computed again (a number may change), and it can be taken out again (ADR-0263). It needs chainSQL.
func sigSQL() string {
	zero := "'\\x00000000000000000000000000000000'::bytea"
	later := xorSQL(xorSQL("k.sig_hash", mixSQL(2, refOfSQL(parentSQL(2)))), "CASE WHEN d.n3 = 0 THEN "+zero+" ELSE "+mixSQL(3, refOfSQL(parentSQL(3)))+" END")
	return "(CASE WHEN d.n2 = 0 THEN k.sig_hash ELSE " + later + " END)"
}

// absent is a join that asks, with one probe of the index of a table, whether a row with the condition is there: the alias has the
// column hit, and it is NULL when there is none. The condition is written on x (the table) and on what is to the left of it. A
// statement of a unit asks the big tables of the run this way and no other, so that what it reads is the probes of its own rows: a
// join the server is free to take the other way is the join that reads the whole of the table (ADR-0108).
func absent(table, alias, cond string) string {
	return " LEFT JOIN LATERAL (SELECT 1 AS hit FROM " + table + " x WHERE " + cond + " LIMIT 1) " + alias + " ON true"
}

// probe is a join with the one row of a table that the condition finds by its index (cols are written on x), the same way as absent.
func probe(cols, table, alias, cond string) string {
	return " CROSS JOIN LATERAL (SELECT " + cols + " FROM " + table + " x WHERE " + cond + " LIMIT 1) " + alias
}

// scan is probe for a table that may give more than one row for the condition.
func scan(cols, table, alias, cond string) string {
	return " CROSS JOIN LATERAL (SELECT " + cols + " FROM " + table + " x WHERE " + cond + " OFFSET 0) " + alias
}

// slot makes the slots of a range of the records: the keys of the records that are not bound yet and whose feed makes objects, with
// the object the index has for each. A record is ready when all its keys have their parents, or, in a round that takes what it can,
// when one has.
func (r *identRun) slot(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	if st.Cur >= st.MaxRid || st.Round > st.Rounds {
		return r.endSlots(ctx, tx)
	}
	hi := st.Cur + int64(st.Size)
	ready := "bool_and(c IS NOT NULL)"
	if st.Relaxed {
		ready = "bool_or(c IS NOT NULL)"
	}
	id := strconv.Itoa(int(roleIdentity))
	// whether a pair is ready is told by a window over its keys and not by a join with them: a join of the two is the one the server may
	// take as a loop of the one over the other when it expects few rows, which is the square of the unit
	n, err := r.exec(ctx, tx, "make the slots", r.q("WITH {feeds}, ks AS (SELECT k.rid, rc.src_no, k.feed_no, k.key_ord, k.type_no, "+sigSQL()+" AS sig_hash, "+ctxSQL+" AS c FROM {key} k"+
		probe("x.src_no", "{rec}", "rc", "x.rid = k.rid")+" JOIN feeds f ON f.src_no = rc.src_no AND f.feed_no = k.feed_no AND f.creates"+r.slotChainSQL()+
		absent("{bind}", "hb", "x.rid = k.rid AND x.feed_no = k.feed_no")+absent("{ref}", "hr", "x.rid = k.rid AND x.def_no = k.feed_no AND x.role = "+id)+
		" WHERE NOT k.held AND k.rid > $1 AND k.rid <= $2 AND hb.hit IS NULL AND hr.hit IS NULL), "+
		"rk AS (SELECT ks.*, "+ready+" OVER (PARTITION BY rid, feed_no) AS ready FROM ks), "+
		"found AS (SELECT rk.*, "+lookupSQL("rk.type_no", "rk.c", "rk.sig_hash")+" AS f FROM rk WHERE rk.ready AND rk.c IS NOT NULL) "+
		"INSERT INTO {slot} (rid, src_no, feed_no, pid, key_ord, type_no, ctx_no, sig_hash, round_no, found_no) "+
		"SELECT found.rid, found.src_no, found.feed_no, found.rid * 1024 + found.feed_no, found.key_ord, found.type_no, found.c, found.sig_hash, {R}, found.f FROM found"+
		absent("{dropped}", "dd", "x.type_no = found.type_no AND x.ctx_no = found.c AND x.sig_hash = found.sig_hash")+" WHERE found.f IS NOT NULL OR dd.hit IS NULL"),
		st.Cur, hi)
	if err != nil {
		return err
	}
	st.RoundSlots += n
	st.Cur = hi
	return nil
}

// endSlots is the end of the slots of a round: a round that made none is tried again with what it can take, and then the rounds are
// over; a round that made some goes on to the groups.
func (r *identRun) endSlots(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	switch {
	case st.Round > st.Rounds:
		return r.toLookup()
	case st.RoundSlots == 0 && !st.Relaxed:
		st.Relaxed, st.Cur = true, 0
	case st.RoundSlots == 0 && r.waits():
		// what is left waits for a record that no round binds (every key it gives is nobody's, or two parents name each other): the lines as they are stand from here
		st.NoWait, st.Relaxed, st.Cur = true, false, 0
	case st.RoundSlots == 0:
		return r.toLookup()
	default:
		st.Phase, st.Cur, st.Turn, st.Changed = phaseLabels, 0, 0, 0
		st.Counts.Rounds = st.Round
		if err := r.anchors(ctx, tx); err != nil {
			return err
		}
		return r.analyze(ctx, tx, pgschema.TableCalcSlot, pgschema.TableCalcBind)
	}
	return nil
}

// analyzeStage measures the rows the receiving staged for the source of the run.
func (r *identRun) analyzeStage(ctx context.Context, tx *sql.Tx) error {
	for _, table := range []string{pgschema.TableStageKey, pgschema.TableStageEnd, pgschema.TableStageClaim} {
		if _, err := tx.ExecContext(ctx, "ANALYZE "+r.t(pgschema.SourcePartition(table, r.srcNo))); err != nil {
			return dbErr(err, "measure the rows the receiving staged")
		}
	}
	return nil
}

// analyze gives the planner the sizes of tables the run has just filled: a table that is only inserted into is not looked at by the
// server in time, and a plan made on a size that is not there reads the whole of a table for each unit.
func (r *identRun) analyze(ctx context.Context, tx *sql.Tx, tables ...string) error {
	for _, table := range tables {
		if _, err := tx.ExecContext(ctx, "ANALYZE "+r.t(table)); err != nil {
			return dbErr(err, "measure the tables of the run")
		}
	}
	return nil
}

func (r *identRun) toLookup() error {
	st := r.st
	st.Phase, st.Cur, st.Turn = phaseLookup, 0, 0
	return nil
}

// nextRound closes a round and begins the next one.
func (r *identRun) nextRound(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	st.Round, st.Cur, st.Turn, st.RoundSlots, st.Relaxed, st.Unsettled, st.AskLeft, st.Rank = st.Round+1, 0, 0, 0, false, false, 0, 0
	if st.Round > st.Rounds {
		return r.toLookup()
	}
	return r.beginRound(ctx, tx)
}
