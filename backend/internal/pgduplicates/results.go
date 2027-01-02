package pgduplicates

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// What the computation of a KG made of the decisions (ADR-0266 decision 6, migration 0040), and what the identity history of the KG says of old ids. The runs write the
// results (pgingest); here a pair whose row changed is marked as applying before its run, and the results and the history are read.

// DecidedPair is a pair a row of the definitions decides, the smaller id first, with what the row says (duplicates.ExceptionRow.Hash). A pair that was computed under a
// row that is gone has no hash.
type DecidedPair struct {
	TypeID, A, B, Hash string
}

// Result is how far the computation of the decision of a pair is.
type Result struct {
	State string
	Hash  string
}

// Results are the results of the KG by pair.
func (s *Store) Results(ctx context.Context, kg graph.KGID) (map[[2]string]Result, error) {
	var out map[[2]string]Result
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		var e error
		out, _, e = readResults(ctx, tx, kg, math.MaxInt64)
		return e
	})
	return out, pgconn.DBErr(err, "read the results of the decisions")
}

// readResults are the results of the KG, and the pairs of them written under a set that is not after the one given.
func readResults(ctx context.Context, tx *sql.Tx, kg graph.KGID, set int64) (map[[2]string]Result, map[[2]string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT obj_a, obj_b, row_hash, state, set_no FROM dup_result WHERE kg_id = $1`, kg.String())
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	out, older := map[[2]string]Result{}, map[[2]string]bool{}
	for rows.Next() {
		var pair [2]string
		var r Result
		var written int64
		if err := rows.Scan(&pair[0], &pair[1], &r.Hash, &r.State, &written); err != nil {
			return nil, nil, err
		}
		out[pair] = r
		if written <= set {
			older[pair] = true
		}
	}
	return out, older, rows.Err()
}

const markDueSQL = `INSERT INTO dup_result (kg_id, type_id, obj_a, obj_b, row_hash, set_no, state, problems, updated_at)
	VALUES ($1, $2, $3, $4, '', $5, 'applying', '[]', now())
	ON CONFLICT (kg_id, obj_a, obj_b) DO UPDATE SET type_id = EXCLUDED.type_id, row_hash = '', set_no = EXCLUDED.set_no, state = 'applying',
		problems = CASE WHEN dup_result.row_hash = '' THEN dup_result.problems ELSE '[]'::jsonb END, updated_at = now()
	WHERE dup_result.set_no <= EXCLUDED.set_no AND (dup_result.row_hash <> '' OR dup_result.set_no < EXCLUDED.set_no OR dup_result.state <> 'applying')`

// MarkDue marks as applying the pairs the KG was not computed under, and gives them with the pairs it was computed under that no row of the set decides now: what the
// next run of the KG computes again. The rows are those of the definition set of the number given.
func (s *Store) MarkDue(ctx context.Context, kg graph.KGID, set int64, rows []DecidedPair) ([]DecidedPair, error) {
	var due []DecidedPair
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		due = nil
		results, older, err := readResults(ctx, tx, kg, set)
		if err != nil {
			return err
		}
		decided := map[[2]string]bool{}
		for _, row := range rows {
			pair := [2]string{row.A, row.B}
			if decided[pair] {
				continue
			}
			decided[pair] = true
			if r, ok := results[pair]; ok && (r.Hash == row.Hash || !older[pair]) {
				continue
			}
			due = append(due, row)
			if _, err := tx.ExecContext(ctx, markDueSQL, kg.String(), row.TypeID, row.A, row.B, set); err != nil {
				return err
			}
		}
		for pair := range older {
			if !decided[pair] {
				due = append(due, DecidedPair{A: pair[0], B: pair[1]})
			}
		}
		return nil
	})
	slices.SortFunc(due, func(a, b DecidedPair) int { return strings.Compare(a.A+a.B, b.A+b.B) })
	return due, pgconn.DBErr(err, "mark the decisions that are to be computed again")
}

// ApplyOf reads how far the application of the pairs is, by the id of the candidate of each: the result of the computation of a pair a decision is about says it.
func (s *Store) ApplyOf(ctx context.Context, kg graph.KGID, ids ...string) (map[string]duplicates.ApplyView, error) {
	out := map[string]duplicates.ApplyView{}
	if len(ids) == 0 {
		return out, nil
	}
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT c.candidate_id, r.state, r.problems FROM dup_candidate c JOIN dup_result r ON r.kg_id = c.kg_id AND r.obj_a = c.obj_a AND r.obj_b = c.obj_b
			WHERE c.kg_id = $1 AND c.candidate_id = ANY($2::text[]) AND c.decision <> ''`, kg.String(), textArray(ids))
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			var v duplicates.ApplyView
			var raw []byte
			if e := rows.Scan(&id, &v.State, &raw); e != nil {
				return e
			}
			if e := json.Unmarshal(raw, &v.Problems); e != nil {
				return e
			}
			out[id] = v
		}
		return rows.Err()
	})
	return out, pgconn.DBErr(err, "read how far the application of the decisions is")
}

// schemaOf is the storage schema of the KG.
func schemaOf(ctx context.Context, tx *sql.Tx, kg graph.KGID) (string, error) {
	var no int64
	err := tx.QueryRowContext(ctx, `SELECT kg_no FROM kg_catalog WHERE kg_id = $1`, kg.String()).Scan(&no)
	if err == sql.ErrNoRows {
		return "", kernel.Errorf(graph.CodeKGNotFound, "no KG %q", kg)
	}
	if err != nil {
		return "", err
	}
	return pgschema.SchemaName(no), nil
}

// textArray is the text of an array of strings as a statement takes it with a cast (::text[]), each element quoted.
func textArray(ids []string) string {
	q := make([]string, len(ids))
	for i, id := range ids {
		q[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(id) + `"`
	}
	return "{" + strings.Join(q, ",") + "}"
}

// lastEvent is the lateral join of the last event of the identity history of the object the expression names.
func lastEvent(schema, obj, more string) string {
	return `CROSS JOIN LATERAL (SELECT e.event_kind, e.into_obj_no, e.cause FROM ` + pgschema.Qualified(schema, pgschema.TableIdentityEvent) + ` e
		WHERE e.retired_obj_no = ` + obj + more + ` ORDER BY e.change_seq DESC, e.ord DESC LIMIT 1) l`
}

// SurvivorHopSQL is the point lookup that says, for old ids ($1), the object each was merged into by one merge, as the KG of the schema was at a change number ($2): the
// last event of the identity history of the id up to there is followed when it is a merge, so a split or a revival after it ends it. It is exported so that the test of
// its plan asks the database about the same text.
func SurvivorHopSQL(schema string) string {
	object := pgschema.Qualified(schema, pgschema.TableObject)
	return `SELECT o.ref, i.ref FROM ` + object + ` o ` + lastEvent(schema, "o.obj_no", " AND e.change_seq <= $2") +
		` JOIN ` + object + ` i ON i.obj_no = l.into_obj_no WHERE o.ref = ANY($1::text[]) AND l.event_kind = 'merge'`
}

// SurvivorsOf implements kgread.SurvivorBook: the object each old id stands for by the merges of the identity history, followed through the chain of merges
// (duplicates.FollowMerges), for the ids that were merged. at is the change number of the read, or 0 for the head.
func (s *Store) SurvivorsOf(ctx context.Context, kg graph.KGID, ids []string, at int64) (map[string]string, error) {
	if at <= 0 {
		at = math.MaxInt64
	}
	step := func(ctx context.Context, heads []string) (map[string]string, error) {
		out := map[string]string{}
		err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
			schema, e := schemaOf(ctx, tx, kg)
			if e != nil {
				return e
			}
			rows, e := tx.QueryContext(ctx, SurvivorHopSQL(schema), textArray(heads), at)
			if e != nil {
				return e
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var from, to string
				if e := rows.Scan(&from, &to); e != nil {
					return e
				}
				out[from] = to
			}
			return rows.Err()
		})
		return out, pgconn.DBErr(err, "look up the survivors of old ids")
	}
	return duplicates.FollowMerges(ctx, ids, step)
}

// ParentMerge implements kgread.DuplicateSplitScout: under says the two objects are one because their parents are (the last event of one of them is a merge of parents
// into the other), and parent is the object that went into the parent of the one that stays.
func (s *Store) ParentMerge(ctx context.Context, kg graph.KGID, a, b string) (under bool, parent string, err error) {
	err = s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		object, events := pgschema.Qualified(schema, pgschema.TableObject), pgschema.Qualified(schema, pgschema.TableIdentityEvent)
		e = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT p.ref FROM `+pgschema.Qualified(schema, pgschema.TableObjectKey)+` k JOIN `+events+` m ON m.into_obj_no = k.ctx_no
				JOIN `+object+` p ON p.obj_no = m.retired_obj_no WHERE k.obj_no = l.into_obj_no AND k.ctx_no <> 0 AND m.event_kind = 'merge' AND COALESCE(m.cause, '') NOT IN ('parent_merge', 'redirect')
				ORDER BY m.change_seq DESC, m.ord DESC LIMIT 1), '')
			FROM `+object+` x JOIN `+object+` y ON y.ref = $2 CROSS JOIN LATERAL (VALUES (x.obj_no, y.obj_no), (y.obj_no, x.obj_no)) v(gone, into_no) `+
			lastEvent(schema, "v.gone", "")+` WHERE x.ref = $1 AND l.event_kind = 'merge' AND l.cause = 'parent_merge' AND l.into_obj_no = v.into_no LIMIT 1`, a, b).Scan(&parent)
		if e == sql.ErrNoRows {
			return nil
		}
		under = e == nil
		return e
	})
	return under, parent, pgconn.DBErr(err, "find the merge of the parents")
}
