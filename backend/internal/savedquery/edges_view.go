package savedquery

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// edgeView is a view of an edge definition that is made in the query schemas of one KG: what it is called, whose it is, the content it was made from, the text of
// its SELECT and the token of the installation the names of the roles carry.
type edgeView struct {
	kg                          kgRef
	view, id, hash, text, token string
}

// tryGrades makes the view in the schemas of every grade, with the watermark and without, and gives the first grade it works at, and the reason of the last
// grade that did not take it.
func (s *Service) tryGrades(ctx context.Context, v edgeView) (first, lastErr string, err error) {
	scoped, err := s.hasScoped(ctx, v.kg)
	if err != nil {
		return "", "", err
	}
	if scoped {
		// the scoped sets (ADR-0204) hold the same view, made over the views that cut the rows: a caller whose rows are cut reads the edges through them. The
		// text is the same as in the usual set, so what it says of the grades is said there.
		for _, wm := range []bool{false, true} {
			for _, grade := range pgschema.QueryGrades() {
				if _, err := s.makeView(ctx, v, grade, wm, true); err != nil {
					return "", "", err
				}
			}
		}
	}
	for _, wm := range []bool{false, true} {
		got := ""
		for _, grade := range pgschema.QueryGrades() {
			reason, err := s.makeView(ctx, v, grade, wm, false)
			if err != nil {
				return "", "", err
			}
			if reason != "" {
				lastErr = reason
			} else if got == "" {
				got = string(grade)
			}
		}
		if !wm {
			first = got
		}
	}
	return first, lastErr, nil
}

// edgeInPlace says that the row of the state is of this content and every view it says is there still, with the mark.
func (s *Service) edgeInPlace(ctx context.Context, kg kgRef, view, id, hash string, have EdgeKG) bool {
	var rowHash string
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT content_hash FROM edge_view WHERE kg_no = $1 AND edge_id = $2`, kg.no, id).Scan(&rowHash)
	})
	if err != nil || rowHash != hash {
		return false
	}
	if have.State == EdgeUnusable {
		return true // it was tried for this content, and the KG did not change what it says: the next change of the model or the definition tries again
	}
	var n int
	err = s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE c.relkind = 'v' AND c.relname = $1 AND n.nspname = ANY($2) AND obj_description(c.oid, 'pg_class') = $3`,
			view, textArrayLiteral(pgschema.QuerySchemaNames(kg.no)), edgeMark(id, hash)).Scan(&n)
	})
	if err != nil {
		return false
	}
	want := firstViews(have.MinGrade)
	if scoped, err := s.hasScoped(ctx, kg); err != nil {
		return false
	} else if scoped {
		want *= 2
	}
	return n >= want
}

// hasScoped says whether a KG has the scoped sets of the query schema (its model has a scope key).
func (s *Service) hasScoped(ctx context.Context, kg kgRef) (bool, error) {
	var have bool
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname = $1)`, pgschema.ScopedSchemaName(kg.no, model.SensitivityOpen, false)).Scan(&have)
	})
	return have, err
}

// firstViews is how many of the six schemas of a KG hold the view of an edge definition that works from a grade: the grade and those above it, in both sets.
func firstViews(minGrade string) int {
	for i, g := range pgschema.QueryGrades() {
		if string(g) == minGrade {
			return 2 * (len(pgschema.QueryGrades()) - i)
		}
	}
	return 0
}

func textArrayLiteral(items []string) string {
	q := make([]string, len(items))
	for i, it := range items {
		q[i] = `"` + strings.ReplaceAll(strings.ReplaceAll(it, `\`, `\\`), `"`, `\"`) + `"`
	}
	return "{" + strings.Join(q, ",") + "}"
}

// token is the token of the installation, which the names of the roles carry.
func (s *Service) token(ctx context.Context) (string, error) {
	var token string
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT token FROM install_token WHERE id = 1`).Scan(&token)
	})
	if err != nil {
		return "", err
	}
	return token, pgschema.CheckInstallToken(token)
}

// makeView makes the view in the query schema of a grade, in one transaction of its own: a statement that fails (the SELECT reads what the model of the KG does
// not have, at this grade) says why and leaves the schema as it was. It gives the reason, or "" when the view is made. The view reads with the rights of
// whoever reads it (security_invoker), and the roles of the grade and of those above it may select from it.
func (s *Service) makeView(ctx context.Context, v edgeView, grade model.Sensitivity, wm, scoped bool) (string, error) {
	schema, path := pgschema.QuerySchemaName(v.kg.no, grade, wm), pgschema.SearchPath(v.kg.no, grade, wm)
	if scoped {
		schema, path = pgschema.ScopedSchemaName(v.kg.no, grade, wm), pgschema.ScopedSearchPath(v.kg.no, grade, wm)
	}
	view, id := v.view, v.id
	reason := ""
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		var have bool
		var mark sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT true, obj_description(c.oid, 'pg_class') FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = $2`, schema, view).Scan(&have, &mark); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if have && !strings.HasPrefix(mark.String, "praxium:edge:"+id+":") {
			reason = "the name " + view + " is the name of another object of the query schema of the KG"
			return nil
		}
		if _, err := tx.ExecContext(ctx, "SAVEPOINT edge_view"); err != nil {
			return err
		}
		if err := s.createView(ctx, tx, v, schema, path, grade); err != nil {
			if _, rb := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT edge_view"); rb != nil {
				return rb
			}
			reason = viewReason(err)
			// what stands there is the view of an older content of the definition (it carries the mark): it is not what the definition says now
			if have {
				if _, dr := tx.ExecContext(ctx, "DROP VIEW IF EXISTS "+pgschema.QuoteIdent(schema)+"."+pgschema.QuoteIdent(view)); dr != nil {
					return dr
				}
			}
			return nil
		}
		return nil
	})
	return reason, err
}

// createView makes the view in the schema, read over the search path (the set it is made in).
func (s *Service) createView(ctx context.Context, tx *sql.Tx, v edgeView, schema, path string, grade model.Sensitivity) error {
	q := pgschema.QuoteIdent(schema) + "." + pgschema.QuoteIdent(v.view)
	steps := []string{"SET LOCAL search_path = " + path, "DROP VIEW IF EXISTS " + q,
		"CREATE VIEW " + q + " WITH (security_invoker = true) AS " + v.text}
	for _, st := range steps {
		if _, err := tx.ExecContext(ctx, st); err != nil {
			return err
		}
	}
	cols, err := viewColumns(ctx, tx, schema, v.view)
	if err != nil {
		return err
	}
	if !hasEdgeColumns(cols) {
		return &shapeError{cols}
	}
	roles := []string{}
	for _, g := range pgschema.QueryGrades() {
		if gradeAtLeast(g, grade) {
			roles = append(roles, pgschema.QuoteIdent(pgschema.QueryRoleName(v.token, v.kg.no, g)))
		}
	}
	for _, st := range []string{"COMMENT ON VIEW " + q + " IS " + pgschema.QuoteLiteral(edgeMark(v.id, v.hash)), "GRANT SELECT ON " + q + " TO " + strings.Join(roles, ", ")} {
		if _, err := tx.ExecContext(ctx, st); err != nil {
			return err
		}
	}
	return nil
}

// viewColumns lists the columns of a view as "name type", in order.
func viewColumns(ctx context.Context, tx *sql.Tx, schema, view string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT a.attname || ' ' || format_type(a.atttypid, NULL) FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2 AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum`, schema, view)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		cols = append(cols, c)
	}
	return cols, rows.Err()
}

func gradeAtLeast(g, floor model.Sensitivity) bool {
	rank := func(x model.Sensitivity) int {
		for i, c := range pgschema.QueryGrades() {
			if c == x {
				return i
			}
		}
		return len(pgschema.QueryGrades())
	}
	return rank(g) >= rank(floor)
}

// hasEdgeColumns says that the columns of a view are src and dst, both bigint, the first two.
func hasEdgeColumns(cols []string) bool {
	return len(cols) >= 2 && cols[0] == "src bigint" && cols[1] == "dst bigint"
}

type shapeError struct{ cols []string }

func (e *shapeError) Error() string {
	return "the SELECT of an edge definition gives src and dst, both of type bigint, as its first two columns; it gives (" + strings.Join(e.cols, ", ") + ")"
}

// viewReason is what the database said of a view that could not be made, cleaned and cut (it may name columns and types, never rows).
func viewReason(err error) string {
	var se *shapeError
	if errors.As(err, &se) {
		return se.Error()
	}
	msg := err.Error()
	if state, text, _, ok := pgconn.ServerError(err); ok {
		msg = text + " (" + state + ")"
	}
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return msg
}

// keepEdgeState writes what became of an edge definition in a KG.
func (s *Service) keepEdgeState(ctx context.Context, kg kgRef, id, hash string, st EdgeKG) error {
	return s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO edge_view (kg_no, edge_id, content_hash, state, min_grade, reason, checked_at) VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (kg_no, edge_id) DO UPDATE SET content_hash = $3, state = $4, min_grade = $5, reason = $6, checked_at = $7`,
			kg.no, id, hash, st.State, st.MinGrade, st.Reason, s.clock.Now().UTC())
		return err
	})
}

// dropEdge takes the views of a definition that is gone out of the query schemas of a KG (only the ones that carry its mark), and the row.
func (s *Service) dropEdge(ctx context.Context, kg kgRef, id string) error {
	view, err := pgschema.EdgeViewName(id)
	if err != nil {
		return nil
	}
	return s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		for _, schema := range append(pgschema.QuerySchemaNames(kg.no), pgschema.ScopedSchemaNames(kg.no)...) {
			var mark sql.NullString
			err := tx.QueryRowContext(ctx, `SELECT obj_description(c.oid, 'pg_class') FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind = 'v'`, schema, view).Scan(&mark)
			if errors.Is(err, sql.ErrNoRows) || !strings.HasPrefix(mark.String, "praxium:edge:"+id+":") {
				continue
			}
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DROP VIEW "+pgschema.QuoteIdent(schema)+"."+pgschema.QuoteIdent(view)); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM edge_view WHERE kg_no = $1 AND edge_id = $2`, kg.no, id)
		return err
	})
}
