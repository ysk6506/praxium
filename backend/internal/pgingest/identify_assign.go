package pgingest

import (
	"context"
	"database/sql"
	"math"
	"strconv"
	"strings"
)

// The ids of the groups of a round (ADR-0266 decision 3), given by rank over every group as ingest.ComputeGroups gives them.
//
// The tables, each with round_no: {group} a group (label, the place ord and the signature sig of its first key, and ref, the id it is given), {gkey} its keys
// (label, ord, sig, ref the id the key makes, first: the key a new id is made of before the others), {grec} its records (label, rid, feed_no, cur the object the
// record is under, before the one it was under before a merge, kept: it gives a key it gave then), {ban} the ids a decision of different keeps a group from,
// {cand} the candidates (rank, label, ref, from_seq the change the object was first opened by), {gmem} what the records keep, and {obj} the registry.
//
// A rank is done in passes until a pass gives no id. In a pass a group that has none takes its first candidate (the object opened first, then the smallest id) of
// the ids no group has, but only when no group before it (by ord and sig) that has none holds that candidate too: what a group later in the order holds does not
// matter to one before it, so this is what one group at a time in that order gives, in whatever pieces the groups are read.

// assignNames are the tables of the assignment of ids.
type assignNames struct{ group, gkey, grec, ban, cand, gmem, obj string }

const (
	rankRoot    = 1
	rankOpen    = 2
	rankCurrent = 3
	rankBefore  = 4
	rankClosed  = 5
)

// pageOf is the labels of a page of the groups: (lo, hi].
func pageOf(alias string) string {
	return alias + ".round_no = {R} AND " + alias + ".label > $1 AND " + alias + ".label <= $2"
}

// taken says that a group has the id.
func taken(ref string) string {
	return "(SELECT true FROM {group} t WHERE t.ref = " + ref + " LIMIT 1) IS NOT NULL"
}

// unbanned says that no decision keeps the group from the id.
func unbanned(label, ref string) string {
	return "(SELECT true FROM {ban} b WHERE b.round_no = {R} AND b.label = " + label + " AND b.ref = " + ref + " LIMIT 1) IS NULL"
}

// bansSQL and rootsSQL put in what the decisions say (ingest.DecisionMarks): the labels $1 and the ids $2, pair by pair. The bans come first: a candidate of the first
// rank is not an object its group is kept from either, as the identification has it (decisionMarkSteps).
var (
	bansSQL  = "INSERT INTO {ban} (round_no, label, ref) SELECT DISTINCT {R}, t.label, t.ref FROM unnest($1::text::bigint[], $2::text::text[]) t(label, ref)"
	rootsSQL = "INSERT INTO {cand} (round_no, rank, label, ref, from_seq) SELECT DISTINCT {R}, 1, t.label, t.ref, o.seq_from FROM unnest($1::text::bigint[], $2::text::text[]) t(label, ref) " +
		"JOIN {obj} o ON o.ref = t.ref WHERE " + unbanned("t.label", "t.ref")
)

// candidateSQL are the candidates of the ranks after the first of the groups of a page.
func candidateSQL() []string {
	into := "INSERT INTO {cand} (round_no, rank, label, ref, from_seq) SELECT DISTINCT {R}, "
	return []string{
		// the ids the keys of the group make, of the objects that are open (rank 2) and that are closed (rank 5)
		into + "CASE WHEN o.retired_seq IS NULL THEN " + strconv.Itoa(rankOpen) + " ELSE " + strconv.Itoa(rankClosed) + " END, k.label, k.ref, o.seq_from " +
			"FROM {gkey} k JOIN {obj} o ON o.ref = k.ref WHERE " + pageOf("k") + " AND " + unbanned("k.label", "k.ref"),
		// the open object a record that kept a key is under, when a record of the group that was there before any merge is under it too
		into + strconv.Itoa(rankCurrent) + ", u.label, u.cur, o.seq_from FROM (SELECT r.label, r.cur FROM {grec} r WHERE " + pageOf("r") + " AND r.cur IS NOT NULL " +
			"GROUP BY r.label, r.cur HAVING bool_or(r.kept) AND bool_or(NOT r.kept OR r.before IS NULL)) u JOIN {obj} o ON o.ref = u.cur AND o.retired_seq IS NULL WHERE " +
			unbanned("u.label", "u.cur"),
		// the object a record was under before a merge, but not one made of a key another group has
		into + strconv.Itoa(rankBefore) + ", u.label, u.before, o.seq_from FROM (SELECT DISTINCT r.label, r.before FROM {grec} r WHERE " + pageOf("r") +
			" AND r.kept AND r.before IS NOT NULL) u JOIN {obj} o ON o.ref = u.before WHERE (SELECT true FROM {gkey} g WHERE g.round_no = {R} AND g.ref = u.before " +
			"AND g.label <> u.label LIMIT 1) IS NULL AND " + unbanned("u.label", "u.before"),
	}
}

// boundBeforeSQL gives a group of a page the id of a key that a group of an earlier round of the run took with the same key: a record whose parent is found only after
// its parent's records were computed is the object the key made, not another one (ADR-0266 decision 2). A child of a parent that another went into comes to this.
var boundBeforeSQL = "WITH f AS (SELECT DISTINCT ON (k.label) k.label, k.ref FROM {gkey} k WHERE " + pageOf("k") + " AND k.ref IS NOT NULL AND k.ctx AND " +
	"(SELECT true FROM {group} t JOIN {gkey} e ON e.round_no = t.round_no AND e.label = t.label AND e.ref = t.ref WHERE t.ref = k.ref AND t.round_no < {R} LIMIT 1) IS NOT NULL " +
	"AND " + unbanned("k.label", "k.ref") + " ORDER BY k.label, k.ord, k.sig) UPDATE {group} g SET ref = f.ref FROM f WHERE " + pageOf("g") + " AND g.label = f.label AND g.ref IS NULL"

// groupOfCand joins a candidate (alias c) with its group (alias g), by the index of the groups.
const groupOfCand = " CROSS JOIN LATERAL (SELECT x.ord, x.sig, x.ref FROM {group} x WHERE x.round_no = c.round_no AND x.label = c.label LIMIT 1) g "

// takeSQL is one pass of the rank $3 over the groups of a page. The first group that holds a candidate is found once for each candidate, not once for each group that
// holds it: many groups may hold one (the object records were under before a merge).
var takeSQL = "WITH best AS (SELECT DISTINCT ON (c.label) c.label, c.ref, g.ord, g.sig FROM {cand} c" + groupOfCand +
	"WHERE c.rank = $3 AND " + pageOf("c") + " AND g.ref IS NULL AND NOT " + taken("c.ref") + " ORDER BY c.label, c.from_seq, c.ref), " +
	"head AS (SELECT r.ref, h.ord, h.sig FROM (SELECT DISTINCT ref FROM best) r CROSS JOIN LATERAL (SELECT g.ord, g.sig FROM {cand} c" + groupOfCand +
	"WHERE c.round_no = {R} AND c.rank = $3 AND c.ref = r.ref AND g.ref IS NULL ORDER BY g.ord, g.sig LIMIT 1) h), " +
	"win AS (SELECT b.label, b.ref FROM best b JOIN head h ON h.ref = b.ref AND (b.ord, b.sig) <= (h.ord, h.sig)) " +
	"UPDATE {group} g SET ref = w.ref FROM win w WHERE " + pageOf("g") + " AND g.label = w.label"

// freshSQL gives a group of a page that no rank gave an id the id of a key no group has, of a key whose records give the object a name. The ids keys make are each of
// one group, so the groups do not contend.
var freshSQL = "WITH f AS (SELECT DISTINCT ON (k.label) k.label, k.ref FROM {gkey} k WHERE " + pageOf("k") + " AND k.ref IS NOT NULL AND NOT k.unnamed AND NOT " +
	taken("k.ref") + " ORDER BY k.label, k.first DESC, k.ord, k.sig) UPDATE {group} g SET ref = f.ref FROM f WHERE " + pageOf("g") + " AND g.label = f.label AND g.ref IS NULL"

// keptSQL is what the records of a page keep: the object of the group, and the one they were under before a merge moved them (the first of several), which a record
// that kept none of its keys, or that is back under it, does not have. An object that records outside the computing hold ({HELD}) is not one a record was moved from.
var keptSQL = "INSERT INTO {gmem} (rid, feed_no, ref, before) SELECT r.rid, r.feed_no, g.ref, NULLIF(CASE WHEN r.kept THEN COALESCE(r.before, " +
	"CASE WHEN r.cur <> g.ref AND NOT " + taken("r.cur") + " AND NOT {HELD} THEN r.cur END) END, g.ref) FROM {grec} r " +
	"CROSS JOIN LATERAL (SELECT x.ref FROM {group} x WHERE x.round_no = r.round_no AND x.label = r.label LIMIT 1) g WHERE " + pageOf("r")

// assigner runs the statements of the assignment of a round, a page of size groups at a time.
type assigner struct {
	tx    *sql.Tx
	names assignNames
	round int
	size  int
}

func (a assigner) q(query string) string {
	return strings.NewReplacer("{group}", a.names.group, "{gkey}", a.names.gkey, "{grec}", a.names.grec, "{ban}", a.names.ban, "{cand}", a.names.cand,
		"{gmem}", a.names.gmem, "{obj}", a.names.obj, "{HELD}", "false", "{R}", strconv.Itoa(a.round)).Replace(query)
}

// pages runs the statement for every page of the labels, with the arguments after the two of the page, and gives the rows it changed.
func (a assigner) pages(ctx context.Context, what, query string, args ...any) (int64, error) {
	var total int64
	lo := int64(math.MinInt64)
	for {
		var end sql.NullInt64
		err := a.tx.QueryRowContext(ctx, a.q("SELECT label FROM {group} WHERE round_no = {R} AND label > $1 ORDER BY label OFFSET $2 LIMIT 1"), lo, a.size-1).Scan(&end)
		last := isNoRows(err)
		if err != nil && !last {
			return total, dbErr(err, "find the end of the unit")
		}
		hi := int64(math.MaxInt64)
		if !last {
			hi = end.Int64
		}
		res, err := a.tx.ExecContext(ctx, a.q(query), append([]any{lo, hi}, args...)...)
		if err != nil {
			return total, dbErr(err, what)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, dbErr(err, what)
		}
		total += n
		if last {
			return total, nil
		}
		lo = hi
	}
}

// assign gives every group of the round its id and writes what the records keep. The candidates of the first rank and the bans are in before (rootsSQL, bansSQL).
func (a assigner) assign(ctx context.Context) error {
	for _, query := range candidateSQL() {
		if _, err := a.pages(ctx, "find the candidates of the groups", query); err != nil {
			return err
		}
	}
	for rank := rankRoot; rank <= rankClosed; rank++ {
		for {
			n, err := a.pages(ctx, "give the groups their ids", takeSQL, rank)
			if err != nil {
				return err
			}
			if n == 0 {
				break
			}
		}
	}
	if _, err := a.pages(ctx, "give the new groups their ids", freshSQL); err != nil {
		return err
	}
	_, err := a.pages(ctx, "keep what the records were under", keptSQL)
	return err
}
