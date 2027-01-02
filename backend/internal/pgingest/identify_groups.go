package pgingest

import (
	"context"
	"database/sql"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The groups of a round and what each could be (ADR-0266 decision 3), a range of labels at a time: the groups with their keys and records (group), the ids their keys
// make and what the decisions say of them (refs), and the objects each could be, by rank (candidates). identify_rank.go gives the ids.

// The statements that write the groups of a range: the group with the place and the signature of its first key, each of its keys with the record Go is asked about (one
// that gives the object a name, then the first by dataset and natural key: the number of a record is the order the run met them in, which changes from one run to the
// next, so it names nothing), and each of its records with the object it is under, the one it was under before a merge and whether it gives a key it gave then.
const (
	groupsInsertSQL = " INSERT INTO {group} (round_no, label, ord, sig) SELECT DISTINCT ON (s.label) {R}, s.label, o.model_ord, s.sig_hash FROM ps s " +
		"JOIN kord o ON o.src_no = s.src_no AND o.feed_no = s.feed_no AND o.key_ord = s.key_ord WHERE s.key_ord >= 0 ORDER BY s.label, o.model_ord, s.sig_hash"
	gkeysInsertSQL = ", reps AS (SELECT DISTINCT ON (s.label, s.type_no, s.ctx_no, s.sig_hash) s.label, s.type_no, s.ctx_no, s.sig_hash, s.rid, s.feed_no, s.key_ord, s.pid, o.model_ord " +
		"FROM ps s JOIN kord o ON o.src_no = s.src_no AND o.feed_no = s.feed_no AND o.key_ord = s.key_ord JOIN feeds f ON f.src_no = s.src_no AND f.feed_no = s.feed_no " +
		"CROSS JOIN LATERAL (SELECT x.dataset_no, x.key, x.fields, x.decl_rev FROM {rec} x WHERE x.rid = s.rid LIMIT 1) w WHERE s.key_ord >= 0 " +
		// a record whose cells cannot be read is asked about only when no other gives the key
		"ORDER BY s.label, s.type_no, s.ctx_no, s.sig_hash, w.decl_rev = " + keptRev + ", (f.name_col >= 0 AND btrim(COALESCE(w.fields[f.name_col + 1], '')) = ''), w.dataset_no, w.key COLLATE \"C\", s.feed_no, s.key_ord) " +
		"INSERT INTO {gkey} (round_no, label, type_no, ctx_no, sig, raw, anc_sigs, ord, ref, qno, rid, feed_no, key_ord, ctx) " +
		"SELECT {R}, r.label, r.type_no, r.ctx_no, r.sig_hash, k.sig_hash, k.anc_sigs, r.model_ord, k.cand_ref, r.pid * 32768 + r.key_ord, r.rid, r.feed_no, r.key_ord, k.anc_types IS NOT NULL " +
		"FROM reps r CROSS JOIN LATERAL (SELECT x.sig_hash, x.anc_types, x.anc_sigs, x.cand_ref FROM {key} x WHERE x.rid = r.rid AND x.feed_no = r.feed_no AND x.key_ord = r.key_ord LIMIT 1) k"
)

// keptKeySQL says that the record of the rows p (rid, feed_no) and r (src_no, dataset_no, key) gives a key it gave when the copy of its keys was written.
const keptKeySQL = "(SELECT true FROM {rkey} y WHERE y.src_no = r.src_no AND y.dataset_no = r.dataset_no AND y.key = r.key AND y.feed_no = p.feed_no AND (SELECT true FROM {key} k " +
	"WHERE k.rid = p.rid AND k.feed_no = p.feed_no AND k.type_no = y.type_no AND k.sig_hash = y.sig_hash AND k.anc_sigs IS NOT DISTINCT FROM y.anc_sigs LIMIT 1) IS NOT NULL LIMIT 1) IS NOT NULL"

// keptSlotKeySQL says the same of the keys the record of the pair p takes part with in the round: a key whose parent is not known is no key (ADR-0266 decision 3), so a key
// of that kind that did not change does not keep the record under its object.
const keptSlotKeySQL = "(SELECT true FROM {slot} z CROSS JOIN LATERAL (SELECT x.type_no, x.sig_hash, x.anc_sigs FROM {key} x WHERE x.rid = z.rid AND x.feed_no = z.feed_no " +
	"AND x.key_ord = z.key_ord LIMIT 1) k WHERE z.round_no = {R} AND z.pid = p.pid AND (SELECT true FROM {rkey} y WHERE y.src_no = r.src_no AND y.dataset_no = r.dataset_no " +
	"AND y.key = r.key AND y.feed_no = p.feed_no AND y.type_no = k.type_no AND y.sig_hash = k.sig_hash AND y.anc_sigs IS NOT DISTINCT FROM k.anc_sigs LIMIT 1) IS NOT NULL " +
	"LIMIT 1) IS NOT NULL"

// noKeptKeysSQL says that the copy of the keys has none of the record (a KG made before the copy was kept, or a record that is new).
const noKeptKeysSQL = "(SELECT true FROM {rkey} y WHERE y.src_no = r.src_no AND y.dataset_no = r.dataset_no AND y.key = r.key AND y.feed_no = p.feed_no LIMIT 1) IS NULL"

// grecInsertSQL writes the records of the groups. A record keeps a key when one it takes part with is in the copy of its keys; with no copy, when the index has one of
// those keys on the object it is under. A KG that keeps no keys and where no record stands on an object (stored false) has nothing to read of a record: none is under
// an object or was, and each keeps what it gives.
func grecInsertSQL(stored bool) string {
	into := ", p AS (SELECT DISTINCT s.label, s.pid, s.rid, s.feed_no FROM ps s) INSERT INTO {grec} (round_no, label, rid, feed_no, cur, before, kept) SELECT {R}, p.label, p.rid, p.feed_no, "
	if !stored {
		return into + "NULL, NULL, true FROM p"
	}
	return into + "c.ref, " +
		"(SELECT o.ref FROM {rkey} y JOIN {obj} o ON o.obj_no = y.before_no WHERE y.src_no = r.src_no AND y.dataset_no = r.dataset_no AND y.key = r.key AND y.feed_no = p.feed_no " +
		"AND y.before_no IS NOT NULL LIMIT 1), " +
		"CASE WHEN " + noKeptKeysSQL + " THEN c.obj_no IS NULL OR (SELECT true FROM {slot} z WHERE z.round_no = {R} AND z.pid = p.pid AND z.found_no = c.obj_no LIMIT 1) IS NOT NULL " +
		"ELSE " + keptSlotKeySQL + " END FROM p CROSS JOIN LATERAL (SELECT x.src_no, x.dataset_no, x.key FROM {rec} x WHERE x.rid = p.rid LIMIT 1) r " +
		"LEFT JOIN LATERAL (SELECT o.ref, o.obj_no FROM {rref} x JOIN {obj} o ON o.obj_no = x.target_no WHERE x.src_no = r.src_no AND x.dataset_no = r.dataset_no AND x.key = r.key " +
		"AND x.role = " + roleIdent + " AND x.def_no = p.feed_no AND x.state = " + stateFound + " LIMIT 1) c ON true"
}

// askStep is the statement that writes the questions for Go: what it writes is what the round waits for (counted as it is written, so that no statement has to read all
// the questions of the round to know how many are left).
const askStep = "ask for the ids of the keys that have a parent"

// askSQL writes a question for every key of the groups of a range that has a parent: the id the key makes is made of the ids of its parents, which are objects of an
// earlier round or of the index, so they are known here. The question has the number of the key (qno). The ids of the parents of the contexts after the first
// (ADR-0262) follow the id of the first, after commas.
func (r *identRun) askSQL() string {
	// a key that only records whose cells cannot be read give is not asked about: it makes the id their copy has (identify_kept.go)
	read := ""
	if r.st.Kept > 0 {
		read = " AND (SELECT true FROM {rec} c WHERE c.rid = g.rid AND " + keptOut("c") + " LIMIT 1)"
	}
	return "WITH q AS (SELECT g.qno, g.rid, g.feed_no, g.key_ord, g.type_no, g.ctx_no AS ctx_no FROM {gkey} g WHERE " + pageOf("g") + " AND g.ctx" + read + ") " +
		"INSERT INTO {ask} (round_no, label, rid, feed_no, key_ord, type_no, parent_no, parent_ref, answer) SELECT {R}, w.qno, w.rid, w.feed_no, w.key_ord, w.type_no, w.ctx_no, " +
		"COALESCE(o.ref, n.ref) || COALESCE(',' || " + extraRefsSQL() + ", ''), false FROM q w" +
		maybe("x.ref", "{obj}", "o", "x.obj_no = w.ctx_no") + maybe("x.ref", "{newobj}", "n", "x.obj_no = w.ctx_no") +
		probe("x.anc_types, x.anc_sigs", "{key}", "k", "x.rid = w.rid AND x.feed_no = w.feed_no AND x.key_ord = w.key_ord") + chainSQL(r.branches())
}

// refsPhase is the phase that follows the questions: the ids of the keys and the marks of the decisions, when there are any, else the candidates.
func (r *identRun) refsPhase() string {
	if r.hasContexts() || r.st.Places > 0 {
		return phaseRefs
	}
	return phaseCand
}

// groupRange is the range of labels of the groups of the unit at the place (st.Cur, hi], and whether it is the last of the round.
func (r *identRun) groupRange(ctx context.Context, tx *sql.Tx) (int64, bool, error) {
	return r.rangeOf(ctx, tx, "groups end", "SELECT label FROM {group} WHERE round_no = {R} AND label > $1 ORDER BY label OFFSET $2 LIMIT 1")
}

// group writes the groups of a range of labels with their keys and records, and the questions about their keys that have a parent.
func (r *identRun) group(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	hi, last, err := r.labelRange(ctx, tx)
	if err != nil {
		return err
	}
	if err := r.leaveGroups(ctx, tx, st.Cur, hi); err != nil {
		return err
	}
	stored, err := r.hasStored(ctx, tx)
	if err != nil {
		return err
	}
	with := "WITH {feeds}, " + pairsSQL(r.leaving())
	steps := []unitStep{
		{what: "make the groups", query: with + groupsInsertSQL},
		{what: "keep the keys of the groups", query: with + gkeysInsertSQL},
		{what: "keep the records of the groups", query: with + grecInsertSQL(stored)},
	}
	if r.hasContexts() {
		steps = append(steps, unitStep{what: askStep, query: r.askSQL(), to: []*int{&st.AskLeft}})
	}
	if err := r.runAll(ctx, tx, steps, st.Cur, hi); err != nil {
		return err
	}
	if !last {
		st.Cur = hi
		return nil
	}
	st.Cur = 0
	if st.AskLeft == 0 {
		st.Phase = r.refsPhase()
		return r.analyze(ctx, tx, pgschema.TableCalcGroup, pgschema.TableCalcGKey, pgschema.TableCalcGRec)
	}
	st.Phase = phaseAsk
	// the questions of the round are all written: the planner is given their number, so that the read of a page of them is not planned on a table it takes for empty,
	// which reads every question and joins a record to each when the round asks many (ADR-0121)
	return r.analyze(ctx, tx, pgschema.TableCalcGroup, pgschema.TableCalcGKey, pgschema.TableCalcGRec, pgschema.TableCalcAsk)
}

// runAll runs the steps of a unit in order.
func (r *identRun) runAll(ctx context.Context, tx *sql.Tx, steps []unitStep, args ...any) error {
	for _, s := range steps {
		if err := r.run(ctx, tx, s, args...); err != nil {
			return err
		}
	}
	return nil
}

// answersSQL gives the keys of a range that have a parent the ids Go made for them, each by the place of its row: the copy of the keys reads them there (record_key.cand_ref).
var answersSQL = "WITH v AS (SELECT g.ctid AS at, a.ref, a.missing FROM {gkey} g CROSS JOIN LATERAL (SELECT x.ref, x.missing FROM {ask} x WHERE x.round_no = {R} " +
	"AND x.label = g.qno AND x.answer LIMIT 1) a WHERE " + pageOf("g") + " AND g.ctx) UPDATE {gkey} y SET ref = v.ref, unnamed = COALESCE(v.missing, false) FROM v WHERE y.ctid = v.at"

// An object that never lived (the history holds it only as an old id) is not a survivor that is in the KG.
//
// The marks of the decisions of the groups of a range (ingest.DecisionMarks): the survivors of the trees of same that have a key in a group are its candidates of the
// first rank, the objects of the other side of a different are banned to it, and the keys of the first survivor that stands in it are the ones a new id is made of first.
const (
	placeOfKey = "x.type_no = g.type_no AND x.raw = g.raw AND x.anc_sigs IS NOT DISTINCT FROM g.anc_sigs"
)

func decisionMarkSteps() []unitStep {
	same, ban := strconv.Itoa(placeSame), strconv.Itoa(placeBan)
	// the bans are written first: a candidate of the first rank is not an object a group is kept from either
	return []unitStep{
		{what: "find the objects the decisions keep the groups from", query: "INSERT INTO {ban} (round_no, label, ref) SELECT DISTINCT {R}, g.label, p.ref FROM {gkey} g " +
			"CROSS JOIN LATERAL (SELECT x.ref FROM {place} x WHERE x.kind = " + ban + " AND " + placeOfKey + " OFFSET 0) p WHERE " + pageOf("g") + " ON CONFLICT DO NOTHING"},
		{what: "find the survivors the groups stand at", query: "INSERT INTO {cand} (round_no, rank, label, ref, from_seq) SELECT DISTINCT {R}, " + strconv.Itoa(rankRoot) +
			", g.label, p.other, o.seq_from FROM {gkey} g CROSS JOIN LATERAL (SELECT x.other FROM {place} x WHERE x.kind = " + same + " AND " + placeOfKey + " OFFSET 0) p " +
			"CROSS JOIN LATERAL (SELECT y.seq_from FROM {obj} y WHERE y.ref = p.other AND y.seq_from IS DISTINCT FROM y.retired_seq LIMIT 1) o WHERE " + pageOf("g") + " AND " + unbanned("g.label", "p.other") + " ON CONFLICT DO NOTHING"},
		{what: "put first the keys of the survivors", query: "WITH s AS (SELECT g.label, min(p.ref COLLATE \"C\") AS ref FROM {gkey} g CROSS JOIN LATERAL (SELECT x.ref FROM {place} x " +
			"WHERE x.kind = " + same + " AND x.ref = x.other AND " + placeOfKey + " OFFSET 0) p WHERE " + pageOf("g") + " GROUP BY g.label) " +
			"UPDATE {gkey} g SET first = true FROM s WHERE " + pageOf("g") + " AND g.label = s.label AND (SELECT true FROM {place} x WHERE x.kind = " + same +
			" AND x.ref = s.ref AND " + placeOfKey + " LIMIT 1)"},
	}
}

// refs is a unit of the ids of the keys and of the marks of the decisions of a range of groups.
func (r *identRun) refs(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	hi, last, err := r.groupRange(ctx, tx)
	if err != nil {
		return err
	}
	var steps []unitStep
	if r.hasContexts() {
		steps = append(steps, unitStep{what: "take the ids of the keys that have a parent", query: answersSQL})
	}
	if st.Places > 0 {
		steps = append(steps, decisionMarkSteps()...)
	}
	if err := r.runAll(ctx, tx, steps, st.Cur, hi); err != nil {
		return err
	}
	if !last {
		st.Cur = hi
		return nil
	}
	st.Phase, st.Cur = phaseCand, 0
	return nil
}

// The marks of calc_xkey of the objects the groups could be, checked once each: an object of kindPartial has a record that may make objects which the run does not
// read, so the objects the run computes are not the whole of what it is; kindWhole has all of them read, and kindBare has none.
const (
	kindPartial int16 = 30
	kindWhole   int16 = 31
	kindBare    int16 = 32
)

// checkObjectsSQL checks the objects the groups of a range found by their keys, could take or were under. What an object is does not change in a run, so an object that
// another range checked is written again as the same mark, which the table has already. The statement does not ask for the mark first: the table was planned on as an
// empty one while the statement filled it, and every ask read all of it.
func checkObjectsSQL() string {
	creating := "FROM {rref} s WHERE s.target_no = o.obj_no AND s.role = " + roleIdent + " AND s.state = " + stateFound +
		" AND (SELECT true FROM feeds f WHERE f.src_no = s.src_no AND f.feed_no = s.def_no AND NOT f.creates LIMIT 1) IS NULL"
	return "found AS (SELECT s.found_no AS obj_no FROM ps s WHERE s.found_no IS NOT NULL), " +
		"named AS (SELECT y.obj_no FROM (SELECT c.ref FROM {cand} c WHERE " + pageOf("c") + " AND " + anyRank("c") + " UNION SELECT r.cur FROM {grec} r WHERE " + pageOf("r") + " AND r.cur IS NOT NULL) n " +
		"CROSS JOIN LATERAL (SELECT x.obj_no FROM {obj} x WHERE x.ref = n.ref LIMIT 1) y), " +
		"o AS (SELECT obj_no FROM found UNION SELECT obj_no FROM named) " +
		"INSERT INTO {xkey} (kind, key_no, key_hash) SELECT CASE " +
		"WHEN (SELECT true " + creating + " AND (SELECT true FROM {rec} c WHERE c.src_no = s.src_no AND c.dataset_no = s.dataset_no AND c.key = s.key LIMIT 1) IS NULL LIMIT 1) THEN " + expNum(kindPartial) +
		" WHEN (SELECT true " + creating + " LIMIT 1) THEN " + expNum(kindWhole) + " ELSE " + expNum(kindBare) + " END, o.obj_no, ''::bytea FROM o ON CONFLICT DO NOTHING"
}

// partialSQL says that the object of the id is one the run does not read the whole of.
func partialSQL(ref string) string {
	return "COALESCE((SELECT true FROM {obj} a CROSS JOIN LATERAL (SELECT 1 FROM {xkey} z WHERE z.kind = " + expNum(kindPartial) + " AND z.key_no = a.obj_no LIMIT 1) h WHERE a.ref = " +
		ref + " LIMIT 1), false)"
}

// dropPartialSQL takes away the candidates that are objects the run does not read the whole of: a group does not take the id of an object that other records hold,
// unless its keys find it (fixedSQL).
var dropPartialSQL = "DELETE FROM {cand} c WHERE " + pageOf("c") + " AND " + anyRank("c") + " AND " + partialSQL("c.ref")

// anyRank names every rank of the candidates, so that the candidates of a page of groups are found by their index.
func anyRank(alias string) string {
	return alias + ".rank = ANY('{1,2,3,4,5}'::smallint[])"
}

// fixedSQL gives a group whose key finds an object that is not for the ranks to give it: one the run does not read the whole of (the records that keep it are not
// computed), one that no record may make (the index alone says what it is), one this run made in a round before and one a round before gave to a group with that key (a
// key through a parent is ready rounds after the other keys of its object, and no rank gives an id twice).
func fixedSQL() string {
	return ", f AS (SELECT DISTINCT ON (s.label) s.label, o.ref FROM ps s CROSS JOIN LATERAL (" +
		"SELECT n.ref, 0::bigint AS seq FROM {newobj} n WHERE n.obj_no = s.found_no " +
		"UNION ALL SELECT x.ref, x.seq_from FROM {obj} x WHERE x.obj_no = s.found_no AND x.retired_seq IS NULL AND (SELECT true FROM {xkey} z WHERE z.kind = ANY('{" +
		expNum(kindPartial) + "," + expNum(kindBare) + "}'::smallint[]) AND z.key_no = x.obj_no LIMIT 1) IS NOT NULL " +
		"UNION ALL SELECT x.ref, x.seq_from FROM {obj} x WHERE x.obj_no = s.found_no AND (SELECT true FROM {group} t CROSS JOIN LATERAL (SELECT 1 FROM {gkey} e " +
		"WHERE e.round_no = t.round_no AND e.label = t.label AND e.type_no = s.type_no AND e.ctx_no = s.ctx_no AND e.sig = s.sig_hash LIMIT 1) e " +
		"WHERE t.ref = x.ref AND t.round_no < {R} LIMIT 1) IS NOT NULL LIMIT 1) o " +
		"WHERE s.found_no IS NOT NULL AND " + unbanned("s.label", "o.ref") + " ORDER BY s.label, o.seq, o.ref) " +
		"UPDATE {group} g SET ref = f.ref FROM f WHERE " + pageOf("g") + " AND g.label = f.label"
}

// candidates is a unit of the objects a range of groups could be.
func (r *identRun) candidates(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	hi, last, err := r.groupRange(ctx, tx)
	if err != nil {
		return err
	}
	pl := pairsSQL(r.leaving())
	var steps []unitStep
	for _, q := range candidateSQL() {
		steps = append(steps, unitStep{what: "find the candidates of the groups", query: q + " ON CONFLICT DO NOTHING"})
	}
	steps = append(steps,
		unitStep{what: "see which objects the run reads the whole of", query: "WITH {feeds}, " + pl + ", " + checkObjectsSQL()},
		unitStep{what: "leave the candidates that are not read whole", query: dropPartialSQL},
		unitStep{what: "give the groups of the objects that are not computed their ids", query: "WITH " + pl + fixedSQL()},
		unitStep{what: "give the groups the ids an earlier round made with the same key", query: boundBeforeSQL})
	if err := r.runAll(ctx, tx, steps, st.Cur, hi); err != nil {
		return err
	}
	if !last {
		st.Cur = hi
		return nil
	}
	st.Phase, st.Cur, st.Rank, st.Changed = phaseRank, 0, rankRoot, 0
	return r.analyze(ctx, tx, pgschema.TableCalcCand, pgschema.TableCalcXKey)
}
