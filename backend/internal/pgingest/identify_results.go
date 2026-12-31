package pgingest

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The results of the decisions of people (ADR-0266 decision 6). dup_result keeps, for each pair a decision is about, the row the KG was computed under. A run that is
// given the decisions finds the pairs whose row is not the one kept and the pairs no row decides any more, computes their range (identify_places.go), and writes what
// came of every row once what it computed is applied. A run of an older definition set than the one a result was written under takes it as none of its business.

// The states a result has.
const (
	resultApplied      = "applied"
	resultContradicted = "decision_contradicted"
)

// pairOfRow is the pair of the objects of a row, the smaller id first.
func pairOfRow(row identRow) [2]string {
	a, b := row.Sides[0].Object, row.Sides[1].Object
	return [2]string{min(a, b), max(a, b)}
}

// dueDecisions are the pairs of the rows that the KG was not computed under, and the pairs it was computed under that no row decides.
func dueDecisions(ctx context.Context, tx *sql.Tx, kg string, set int64, rows []identRow) (due, withdrawn [][2]string, err error) {
	kept, err := tx.QueryContext(ctx, "SELECT obj_a, obj_b, row_hash, set_no FROM dup_result WHERE kg_id = $1", kg)
	if err != nil {
		return nil, nil, dbErr(err, "read the results of the decisions")
	}
	defer func() { _ = kept.Close() }()
	type result struct {
		hash string
		set  int64
	}
	results := map[[2]string]result{}
	for kept.Next() {
		var pair [2]string
		var r result
		if err := kept.Scan(&pair[0], &pair[1], &r.hash, &r.set); err != nil {
			return nil, nil, dbErr(err, "read the result of a decision")
		}
		results[pair] = r
	}
	if err := kept.Err(); err != nil {
		return nil, nil, dbErr(err, "read the results of the decisions")
	}
	seen := map[[2]string]bool{}
	for _, row := range rows {
		pair := pairOfRow(row)
		if row.Hash == "" || seen[pair] {
			continue
		}
		seen[pair] = true
		if r, ok := results[pair]; !ok || (r.hash != row.Hash && r.set <= set) {
			due = append(due, pair)
		}
	}
	for pair, r := range results {
		if !seen[pair] && r.set <= set {
			withdrawn = append(withdrawn, pair)
		}
	}
	slices.SortFunc(withdrawn, func(a, b [2]string) int { return slices.Compare(a[:], b[:]) })
	return due, withdrawn, nil
}

const putResultsSQL = "INSERT INTO dup_result (kg_id, type_id, obj_a, obj_b, row_hash, set_no, state, problems, updated_at) " +
	"SELECT $1, u.t, u.a, u.b, u.h, $2, u.s, '[]'::jsonb, now() FROM unnest($3::text::text[], $4::text::text[], $5::text::text[], $6::text::text[], $7::text::text[]) u(t, a, b, h, s) " +
	"ON CONFLICT (kg_id, obj_a, obj_b) DO UPDATE SET type_id = EXCLUDED.type_id, row_hash = EXCLUDED.row_hash, set_no = EXCLUDED.set_no, state = EXCLUDED.state, " +
	"problems = CASE WHEN dup_result.row_hash IN ('', EXCLUDED.row_hash) THEN dup_result.problems ELSE '[]'::jsonb END, updated_at = now() " +
	"WHERE dup_result.set_no <= EXCLUDED.set_no AND (dup_result.row_hash, dup_result.state, dup_result.set_no) IS DISTINCT FROM (EXCLUDED.row_hash, EXCLUDED.state, EXCLUDED.set_no)"

const dropResultsSQL = "DELETE FROM dup_result d USING unnest($3::text::text[], $4::text::text[]) u(a, b) WHERE d.kg_id = $1 AND d.set_no <= $2 AND d.obj_a = u.a AND d.obj_b = u.b"

// parentOneSQL are the pairs of the arrays ($1, $2) whose two objects are one because their parents are (idev is the history): a decision that they are two is
// contradicted.
const parentOneSQL = "SELECT DISTINCT u.a, u.b FROM unnest($1::text::text[], $2::text::text[]) u(a, b) JOIN {obj} x ON x.ref = u.a JOIN {obj} y ON y.ref = u.b " +
	"CROSS JOIN LATERAL (VALUES (x.obj_no, y.obj_no), (y.obj_no, x.obj_no)) v(gone, into_no) CROSS JOIN LATERAL (SELECT e.event_kind, e.into_obj_no, e.cause FROM {idev} e " +
	"WHERE e.retired_obj_no = v.gone ORDER BY e.change_seq DESC, e.ord DESC LIMIT 1) l WHERE l.event_kind = 'merge' AND l.cause = 'parent_merge' AND l.into_obj_no = v.into_no"

// putResults writes what came of the decisions of the run, once what it computed is applied; q writes the names of the tables of the KG.
func putResults(ctx context.Context, tx *sql.Tx, kg string, st identState, q func(string) string) error {
	against := map[[2]string]bool{}
	for _, p := range st.Against {
		against[[2]string{min(p[0], p[1]), max(p[0], p[1])}] = true
	}
	var as, bs []string
	for _, row := range st.Decisions {
		if !row.Same {
			pair := pairOfRow(row)
			as, bs = append(as, pair[0]), append(bs, pair[1])
		}
	}
	if len(as) > 0 {
		rows, err := tx.QueryContext(ctx, q(parentOneSQL), textArray(as), textArray(bs))
		if err != nil {
			return dbErr(err, "find the decisions the parents contradict")
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var pair [2]string
			if err := rows.Scan(&pair[0], &pair[1]); err != nil {
				return dbErr(err, "read a decision the parents contradict")
			}
			against[pair] = true
		}
		if err := rows.Err(); err != nil {
			return dbErr(err, "find the decisions the parents contradict")
		}
	}
	var types, a, b, hashes, states []string
	seen := map[[2]string]bool{}
	for _, row := range st.Decisions {
		pair := pairOfRow(row)
		if row.Hash == "" || seen[pair] {
			continue
		}
		seen[pair] = true
		state := resultApplied
		if against[pair] {
			state = resultContradicted
		}
		types, a, b, hashes, states = append(types, row.TypeID), append(a, pair[0]), append(b, pair[1]), append(hashes, row.Hash), append(states, state)
	}
	if len(a) > 0 {
		if _, err := tx.ExecContext(ctx, putResultsSQL, kg, st.DecisionSet, textArray(types), textArray(a), textArray(b), textArray(hashes), textArray(states)); err != nil {
			return dbErr(err, "write the results of the decisions")
		}
	}
	if len(st.Withdrawn) > 0 {
		var wa, wb []string
		for _, p := range st.Withdrawn {
			wa, wb = append(wa, p[0]), append(wb, p[1])
		}
		if _, err := tx.ExecContext(ctx, dropResultsSQL, kg, st.DecisionSet, textArray(wa), textArray(wb)); err != nil {
			return dbErr(err, "forget the results of the decisions that were withdrawn")
		}
	}
	return nil
}

// results writes what came of the decisions of the run that ends, when it was given them.
func (r *stlRun) results(ctx context.Context, tx *sql.Tx) error {
	if !r.ident.Told {
		return nil
	}
	names := strings.NewReplacer("{obj}", r.t(pgschema.TableObject), "{idev}", r.t(pgschema.TableIdentityEvent))
	return putResults(ctx, tx, r.kgID, r.ident, names.Replace)
}
