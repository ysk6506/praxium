package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The results of the decisions of people (ADR-0266 decision 6). dup_result keeps, for each pair a decision is about, the row the KG was computed under. A run that is
// given the decisions finds the pairs whose row is not the one kept and the pairs no row decides any more, computes their range (identify_places.go), and writes what
// came of every row once what it computed is applied. A run of an older definition set than the one a result was written under takes it as none of its business.

// The states a result has.
const (
	resultApplied      = "applied"
	resultContradicted = "decision_contradicted"
	resultBlocked      = "blocked"
)

// pairOfRow is the pair of the objects of a row, the smaller id first.
func pairOfRow(row identRow) [2]string {
	a, b := row.Sides[0].Object, row.Sides[1].Object
	return [2]string{min(a, b), max(a, b)}
}

// keptResult is what the KG keeps of a pair: the row it was computed under, and the definition set of it.
type keptResult struct {
	hash, state string
	set         int64
}

func keptResults(ctx context.Context, tx *sql.Tx, kg string) (map[[2]string]keptResult, error) {
	kept, err := tx.QueryContext(ctx, "SELECT obj_a, obj_b, row_hash, set_no, state FROM dup_result WHERE kg_id = $1", kg)
	if err != nil {
		return nil, dbErr(err, "read the results of the decisions")
	}
	defer func() { _ = kept.Close() }()
	results := map[[2]string]keptResult{}
	for kept.Next() {
		var pair [2]string
		var r keptResult
		if err := kept.Scan(&pair[0], &pair[1], &r.hash, &r.set, &r.state); err != nil {
			return nil, dbErr(err, "read the result of a decision")
		}
		results[pair] = r
	}
	return results, dbErr(kept.Err(), "read the results of the decisions")
}

// dueDecisions are the pairs of the rows that the KG was not computed under, and the pairs it was computed under that no row decides. stuck are the pairs of the rows
// the KG last told as contradicted: a run computes them again (markPlaces), so that what it tells of them is what the records say.
func dueDecisions(ctx context.Context, tx *sql.Tx, kg string, set int64, rows []identRow) (due, withdrawn, stuck [][2]string, err error) {
	results, err := keptResults(ctx, tx, kg)
	if err != nil {
		return nil, nil, nil, err
	}
	seen := map[[2]string]bool{}
	for _, row := range rows {
		pair := pairOfRow(row)
		if row.Hash == "" || seen[pair] {
			continue
		}
		seen[pair] = true
		r, ok := results[pair]
		if !ok || (r.hash != row.Hash && r.set <= set) {
			due = append(due, pair)
		}
	}
	for pair, r := range results {
		if !seen[pair] && r.set <= set {
			withdrawn = append(withdrawn, pair)
		}
	}
	slices.SortFunc(withdrawn, func(a, b [2]string) int { return slices.Compare(a[:], b[:]) })
	return due, withdrawn, contradictedOf(results, seen), nil
}

// contradictedOf are the pairs of the rows whose kept result is contradicted.
func contradictedOf(results map[[2]string]keptResult, seen map[[2]string]bool) [][2]string {
	var out [][2]string
	for pair, r := range results {
		if seen[pair] && r.state == resultContradicted {
			out = append(out, pair)
		}
	}
	slices.SortFunc(out, func(a, b [2]string) int { return slices.Compare(a[:], b[:]) })
	return out
}

// keptDiffersSQL is what stays of the problems of a result that is computed again under the same row: the values that differed when the two became one. The two values an
// object holds (held, identify_held.go) are told anew by every run, so they are not among them.
const keptDiffersSQL = "EXCLUDED.problems || CASE WHEN dup_result.row_hash = EXCLUDED.row_hash AND EXCLUDED.state = 'applied' " +
	"AND NOT jsonb_path_exists(EXCLUDED.problems, '$[*] ? (@.kind == \"merge_value_differs\" && !exists(@.held))') " +
	"THEN COALESCE((SELECT jsonb_agg(p) FROM jsonb_array_elements(dup_result.problems) p WHERE p->>'kind' = 'merge_value_differs' AND p->'held' IS NULL), '[]'::jsonb) ELSE '[]'::jsonb END"

const putResultsSQL = "INSERT INTO dup_result (kg_id, type_id, obj_a, obj_b, row_hash, set_no, state, problems, updated_at) " +
	"SELECT $1, u.t, u.a, u.b, u.h, $2, u.s, u.p::jsonb, now() FROM unnest($3::text::text[], $4::text::text[], $5::text::text[], $6::text::text[], $7::text::text[], $8::text::text[]) u(t, a, b, h, s, p) " +
	"ON CONFLICT (kg_id, obj_a, obj_b) DO UPDATE SET type_id = EXCLUDED.type_id, row_hash = EXCLUDED.row_hash, set_no = EXCLUDED.set_no, state = EXCLUDED.state, " +
	"problems = " + keptDiffersSQL + ", updated_at = now() " +
	"WHERE dup_result.set_no <= EXCLUDED.set_no AND (dup_result.row_hash, dup_result.state, dup_result.set_no, dup_result.problems) IS DISTINCT FROM (EXCLUDED.row_hash, EXCLUDED.state, EXCLUDED.set_no, " + keptDiffersSQL + ")"

const dropResultsSQL = "DELETE FROM dup_result d USING unnest($3::text::text[], $4::text::text[]) u(a, b) WHERE d.kg_id = $1 AND d.set_no <= $2 AND d.obj_a = u.a AND d.obj_b = u.b"

// parentOneSQL are the pairs of the arrays ($1, $2) whose two objects are one because their parents are (idev is the history): a decision that they are two is
// contradicted.
const parentOneSQL = "SELECT DISTINCT u.a, u.b FROM unnest($1::text::text[], $2::text::text[]) u(a, b) JOIN {obj} x ON x.ref = u.a JOIN {obj} y ON y.ref = u.b " +
	"CROSS JOIN LATERAL (VALUES (x.obj_no, y.obj_no), (y.obj_no, x.obj_no)) v(gone, into_no) CROSS JOIN LATERAL (SELECT e.event_kind, e.into_obj_no, e.cause FROM {idev} e " +
	"WHERE e.retired_obj_no = v.gone ORDER BY e.change_seq DESC, e.ord DESC LIMIT 1) l WHERE l.event_kind = 'merge' AND l.cause = 'parent_merge' AND l.into_obj_no = v.into_no"

// contradicted are the pairs of the decisions that the computation could not keep: those the records say otherwise of, and the pairs of different that are one because
// their parents are.
func contradicted(ctx context.Context, tx *sql.Tx, st identState, q func(string) string) (map[[2]string]bool, error) {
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
	if len(as) == 0 {
		return against, nil
	}
	rows, err := tx.QueryContext(ctx, q(parentOneSQL), textArray(as), textArray(bs))
	if err != nil {
		return nil, dbErr(err, "find the decisions the parents contradict")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pair [2]string
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			return nil, dbErr(err, "read a decision the parents contradict")
		}
		against[pair] = true
	}
	return against, dbErr(rows.Err(), "find the decisions the parents contradict")
}

// putResults writes what came of the decisions of the run, once what it computed is applied; q writes the names of the tables of the KG.
func putResults(ctx context.Context, tx *sql.Tx, kg string, st identState, q func(string) string) error {
	against, err := contradicted(ctx, tx, st, q)
	if err != nil {
		return err
	}
	frozen, err := notKept(ctx, tx, st, q)
	if err != nil {
		return err
	}
	held, err := heldDiffers(ctx, tx, kg, st, heldRows(st, against, frozen), q)
	if err != nil {
		return err
	}
	st.Differs = append(st.Differs, held...)
	var types, a, b, hashes, states, problems []string
	seen := map[[2]string]bool{}
	for _, row := range st.Decisions {
		pair := pairOfRow(row)
		if row.Hash == "" || seen[pair] {
			continue
		}
		seen[pair] = true
		state, found := st.resultOf(pair, against, frozen)
		raw, err := json.Marshal(found)
		if err != nil {
			return kernel.Wrap(kernel.CodeInternal, err, "write the problems of a decision")
		}
		types, a, b, hashes, states, problems = append(types, row.TypeID), append(a, pair[0]), append(b, pair[1]), append(hashes, row.Hash), append(states, state), append(problems, string(raw))
	}
	if len(a) > 0 {
		if _, err := tx.ExecContext(ctx, putResultsSQL, kg, st.DecisionSet, textArray(types), textArray(a), textArray(b), textArray(hashes), textArray(states), textArray(problems)); err != nil {
			return dbErr(err, "write the results of the decisions")
		}
	}
	return dropResults(ctx, tx, kg, st)
}

// dropResults forgets the results of the pairs no row decides any more.
func dropResults(ctx context.Context, tx *sql.Tx, kg string, st identState) error {
	if len(st.Withdrawn) == 0 {
		return nil
	}
	var a, b []string
	for _, p := range st.Withdrawn {
		a, b = append(a, p[0]), append(b, p[1])
	}
	_, err := tx.ExecContext(ctx, dropResultsSQL, kg, st.DecisionSet, textArray(a), textArray(b))
	return dbErr(err, "forget the results of the decisions that were withdrawn")
}

// results writes what came of the decisions of the run that ends, when it was given them.
func (r *stlRun) results(ctx context.Context, tx *sql.Tx) error {
	if !r.ident.Told {
		return nil
	}
	names := strings.NewReplacer(append(r.heldNames(), "{obj}", r.t(pgschema.TableObject), "{idev}", r.t(pgschema.TableIdentityEvent), "{rref}", r.t(pgschema.TableRecordRef), "{IDENT}", strconv.Itoa(int(pgschema.RefRoleIdentity)))...)
	return putResults(ctx, tx, r.kgID, r.ident, names.Replace)
}
