package pgingest

import (
	"context"
	"database/sql"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The deciding of a round: every group has the object of the id it was given (identify_groups.go, identify_rank.go), its records are bound to it and its keys stand for
// it. What a statement reads of the tables of the run is the pairs of its range of labels (ps) and the rows they have in the other tables, each by one probe of an index
// (ADR-0108).

// bindOf is the object a pair of ps (alias s) is bound to, if it is (the alias b has obj_no, and the join drops the pairs that are not).
func bindOf(pair, alias string) string {
	return probe("x.obj_no", "{bind}", alias, "x.rid = "+pair+".rid AND x.feed_no = "+pair+".feed_no")
}

// refUnresolved is the references that say that the identity of a record was left (the record and feed of p).
func refUnresolved(from string) string {
	return "INSERT INTO {ref} (rid, role, def_no, sub, lookup_hash, target_no, state, retirable) SELECT rid, " + strconv.Itoa(int(roleIdentity)) +
		", feed_no, 0, NULL, NULL, " + strconv.Itoa(int(pgschema.RefUnresolved)) + ", false FROM " + from
}

// numberSQL gives the groups of a range that have an id their object: the one the registry or the run has for the id, else a new number, and writes the new objects to
// calc_newobj, each with the record of the key that made the id (the record Go is asked about when the key has a parent). The rows it changes are the new objects.
var numberSQL = "WITH ex AS (SELECT g.label, g.ref, COALESCE(o.obj_no, t.obj_no) AS reg FROM {group} g " +
	"LEFT JOIN LATERAL (SELECT x.obj_no FROM {obj} x WHERE x.ref = g.ref LIMIT 1) o ON true " +
	"LEFT JOIN LATERAL (SELECT x.obj_no FROM {group} x WHERE x.ref = g.ref AND x.obj_no IS NOT NULL LIMIT 1) t ON true " +
	"WHERE " + pageOf("g") + " AND g.ref IS NOT NULL), " +
	"numbered AS (SELECT label, row_number() OVER (ORDER BY ref) AS rn FROM ex WHERE reg IS NULL), " +
	"nums AS (SELECT n, row_number() OVER (ORDER BY n) AS rn FROM public.praxium_next_obj_nos((SELECT count(*) FROM numbered)::int) AS t(n)), " +
	"a AS (SELECT ex.label, COALESCE(ex.reg, nums.n) AS obj_no, ex.reg IS NULL AS fresh FROM ex LEFT JOIN numbered ON numbered.label = ex.label " +
	"LEFT JOIN nums ON nums.rn = numbered.rn), " +
	"up AS (UPDATE {group} g SET obj_no = a.obj_no FROM a WHERE " + pageOf("g") + " AND g.label = a.label RETURNING g.label, g.ref, g.obj_no, a.fresh) " +
	"INSERT INTO {newobj} (obj_no, ref, type_no, rid, feed_no, round_no) SELECT up.obj_no, up.ref, k.type_no, k.rid, k.feed_no, {R} FROM up CROSS JOIN LATERAL (" +
	"SELECT x.type_no, x.rid, x.feed_no FROM {gkey} x WHERE x.round_no = {R} AND x.label = up.label ORDER BY (x.ref IS NOT DISTINCT FROM up.ref) DESC, x.ctx DESC, x.ord, x.sig LIMIT 1) k " +
	"WHERE up.fresh"

// groupOf joins a pair of ps (alias s) with its group (alias g), by the index of the groups.
const groupOf = " CROSS JOIN LATERAL (SELECT x.ref, x.obj_no FROM {group} x WHERE x.round_no = {R} AND x.label = s.label LIMIT 1) g"

// decideSteps are the statements that bind the pairs of a range of groups (ps is what pairsSQL gives): every pair to the object of its group, every key that did not stand
// for that object to it, and the records of the groups with no object left.
func (r *identRun) decideSteps(pl string) []unitStep {
	c := &r.st.Counts
	return []unitStep{
		{what: "bind the records of the groups", query: "WITH " + pl + " INSERT INTO {bind} (rid, feed_no, key_ord, obj_no, is_new, round_no) " +
			"SELECT s.rid, s.feed_no, COALESCE(min(s.key_ord) FILTER (WHERE s.key_ord >= 0), 0), g.obj_no, (SELECT true FROM {newobj} n WHERE n.obj_no = g.obj_no LIMIT 1) IS NOT NULL, {R} " +
			"FROM ps s" + groupOf + " WHERE g.obj_no IS NOT NULL GROUP BY s.rid, s.feed_no, g.obj_no"},
		{"bind the keys of the groups", "WITH " + pl + ", ks AS (SELECT s.type_no, s.ctx_no, s.sig_hash, min(g.obj_no) AS obj, bool_and(s.found_no IS NULL) AS fresh FROM ps s" + groupOf +
			" WHERE g.obj_no IS NOT NULL GROUP BY s.type_no, s.ctx_no, s.sig_hash HAVING bool_or(s.found_no IS DISTINCT FROM g.obj_no)), " +
			"ins AS (INSERT INTO {newkey} (type_no, ctx_no, sig_hash, obj_no, round_no) SELECT type_no, ctx_no, sig_hash, obj, {R} FROM ks ON CONFLICT DO NOTHING " +
			"RETURNING type_no, ctx_no, sig_hash) SELECT (SELECT count(*) FROM (SELECT type_no, ctx_no, sig_hash FROM ins INTERSECT SELECT type_no, ctx_no, sig_hash FROM ks WHERE fresh) x), 0", []*int{&c.NewKeys, &c.Dropped}, true},
		r.boundStep(pl),
		{what: "leave the records of the groups with no object", query: "WITH " + pl + ", u AS (SELECT DISTINCT s.label, s.rid, s.feed_no FROM ps s" + groupOf + " WHERE g.obj_no IS NULL), " +
			"z AS (SELECT u.rid, u.feed_no, (SELECT true FROM {gkey} k WHERE k.round_no = {R} AND k.label = u.label AND k.unnamed LIMIT 1) IS NOT NULL AS unnamed FROM u), " +
			"r AS (" + refUnresolved("z") + " RETURNING 1) INSERT INTO {prob} (rid, def_no, field, kind, reason) SELECT rid, " + pgschema.ProblemDefFeedSQL("feed_no") + ", '', " +
			"CASE WHEN unnamed THEN '" + pgschema.ProblemMissingName + "' ELSE '" + pgschema.ProblemIdentityConflict + "' END, " +
			"CASE WHEN unnamed THEN 'the object this record would make has no name: the attribute name has no value and the key has no part but its context' " +
			"ELSE 'no object could be told for this record: every key it gives stands for more than one object' END FROM z"},
	}
}

// memorySteps write what the records of a range of groups keep of the objects they were under. A run reads it for the records of a KG that keeps some, and for the
// objects of decisions (eventBornSQL); a first apply with no decision has neither, so it writes nothing.
func (r *identRun) memorySteps(ctx context.Context, tx *sql.Tx, pl string) ([]unitStep, error) {
	stored, err := r.hasStored(ctx, tx)
	if err != nil || (!stored && r.st.Places == 0) {
		return nil, err
	}
	return []unitStep{
		{what: "keep what the records were under", query: strings.ReplaceAll(keptSQL, "{HELD}", partialSQL("r.cur"))},
		{what: "note what the records were under before a merge", query: "WITH " + pl + ", p AS (SELECT DISTINCT s.rid, s.feed_no FROM ps s) " +
			"INSERT INTO {mem} (rid, feed_no, before_no) SELECT p.rid, p.feed_no, o.obj_no FROM p CROSS JOIN LATERAL (SELECT x.before FROM {gmem} x WHERE x.rid = p.rid AND x.feed_no = p.feed_no " +
			"AND x.before IS NOT NULL LIMIT 1) m CROSS JOIN LATERAL (SELECT y.obj_no FROM {obj} y WHERE y.ref = m.before LIMIT 1) o ON CONFLICT DO NOTHING"},
	}, nil
}

// decide gives the object of its id to every group of a range and binds its records to it.
func (r *identRun) decide(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	hi, last, err := r.groupRange(ctx, tx)
	if err != nil {
		return err
	}
	if err := r.run(ctx, tx, unitStep{what: "make the new objects", query: numberSQL, to: []*int{&st.Counts.NewObjects}}, st.Cur, hi); err != nil {
		return err
	}
	pl := pairsSQL(r.leaving())
	memory, err := r.memorySteps(ctx, tx, pl)
	if err != nil {
		return err
	}
	if err := r.runAll(ctx, tx, slices.Concat(r.decideSteps(pl), memory, r.movedSteps(pl)), st.Cur, hi); err != nil {
		return err
	}
	if !last {
		st.Cur = hi
		return nil
	}
	return r.endRound(ctx, tx)
}

// unitStep is a statement of a unit and where the numbers it gives go: the rows it changes (or, for a statement that gives two numbers,
// the first and the second) are added to the counts of the run as it goes, so that nothing has to read the tables of the run again to
// tell how many there were.
type unitStep struct {
	what, query string
	to          []*int
	// two says that the statement gives two numbers, the first and the second of to (and not the rows it changes).
	two bool
}

// run does a step of a unit: the rows it changed, or the numbers it gave, are added to where they go.
func (r *identRun) run(ctx context.Context, tx *sql.Tx, s unitStep, args ...any) error {
	if s.two {
		a, b, err := r.scanTwo(ctx, tx, s.what, r.q(s.query), args...)
		if err != nil {
			return err
		}
		*s.to[0] += a
		*s.to[1] += b
		return nil
	}
	n, err := r.exec(ctx, tx, s.what, r.q(s.query), args...)
	if err != nil {
		return err
	}
	for _, to := range s.to {
		*to += n
	}
	return nil
}

// leaveGroups leaves the records of the groups of a range that are not known to be whole, once in a round, by the unit that writes the groups (group).
func (r *identRun) leaveGroups(ctx context.Context, tx *sql.Tx, lo, hi int64) error {
	st := r.st
	if !r.leaving() {
		return nil
	}
	// the pairs of the groups that are not known to be whole, and of the groups that share a key with a pair an earlier round left,
	// are left, and are told: the next run finds them whole, together (the count is the report's, a line of a problem for each would
	// be a line for every record of a chain)
	c := &st.Counts
	leave := unitStep{"leave the records of the groups that are not whole", "WITH " + leftSQL(st.Unsettled, r.neighbors()) +
		"up AS (SELECT DISTINCT sk.rid, sk.feed_no FROM sk JOIN gone ON gone.label = sk.label) " + refUnresolved("up"), []*int{&c.Unsettled}, false}
	before := c.Unsettled
	if err := r.run(ctx, tx, leave, lo, hi); err != nil {
		return err
	}
	if c.Unsettled > before && st.LeftRound == 0 {
		st.LeftRound = st.Round
	}
	return nil
}

// hasContexts says that a key of a feed of the run has a parent, so that the ids of some keys are made by Go.
func (r *identRun) hasContexts() bool {
	return slices.ContainsFunc(r.st.Feeds, func(f ingest.IdentifyFeed) bool {
		return slices.ContainsFunc(f.Keys, func(k ingest.IdentifyKey) bool { return len(k.Contexts) > 0 })
	})
}

// afterGroups is the phase that follows the search for the groups of a round.
func (r *identRun) afterGroups() string {
	return phaseGroup
}

// labelRange is the range of labels of the unit at the place (st.Cur, hi], and whether it is the last of the round.
func (r *identRun) labelRange(ctx context.Context, tx *sql.Tx) (int64, bool, error) {
	return r.rangeOf(ctx, tx, "decide end", "SELECT label FROM {label} WHERE round_no = {R} AND iter = {F} AND label > $1 ORDER BY label OFFSET $2 LIMIT 1")
}

// rangeOf is the end of the unit that begins at st.Cur: the label st.Size places on by the query, and whether there is none.
func (r *identRun) rangeOf(ctx context.Context, tx *sql.Tx, what, query string) (int64, bool, error) {
	st := r.st
	var end sql.NullInt64
	endQuery := r.q(query)
	r.saw(tx, what, endQuery, st.Cur, st.Size)
	err := tx.QueryRowContext(ctx, endQuery, st.Cur, st.Size).Scan(&end)
	if isNoRows(err) {
		return math.MaxInt64, true, nil
	}
	if err != nil {
		return 0, false, dbErr(err, "find the end of the unit")
	}
	return end.Int64, false, nil
}

// leaving says that the round leaves some groups, so that their pairs are not among the pairs of a unit.
func (r *identRun) leaving() bool {
	return r.st.Unsettled || r.neighbors()
}

func (r *identRun) neighbors() bool {
	return r.st.LeftRound > 0 && r.st.LeftRound < r.st.Round
}

// maybe is probe for a row that may not be there (the columns of the alias are NULL then).
func maybe(cols, table, alias, cond string) string {
	return " LEFT JOIN LATERAL (SELECT " + cols + " FROM " + table + " x WHERE " + cond + " LIMIT 1) " + alias + " ON true"
}
