package savedquery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// Column is a column of the answer of a query: its name and the type the database gives it.
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Estimate is what the plan said of the query when it was saved: the cost and the rows the database expected. A later plan that is far from it is
// a warning (REQ-624).
type Estimate struct {
	Cost float64 `json:"cost"`
	Rows float64 `json:"rows"`
}

// The states of a saved query.
const (
	StatusOK     = "ok"
	StatusBroken = "broken"
)

// Record is a saved query as it is kept: the definition a person wrote and what the server worked out when it prepared it.
type Record struct {
	Doc       Doc
	Revision  int64
	Columns   []Column
	MinGrade  string
	Status    string
	Problems  []Problem
	Estimate  Estimate
	CheckedKG string
	CheckedAt time.Time
	CreatedBy string
	CreatedAt time.Time
	UpdatedBy string
	UpdatedAt time.Time
	// ItemID and ContentHash say which item of the definition store and which content the record was prepared from (ADR-0195); both are empty for a
	// record that is not of the store (a record written before the kind existed, or a server that keeps no definition store).
	ItemID      string
	ContentHash string
}

const recordColumns = `doc, revision, columns, min_grade, status, problems, estimate, checked_kg, checked_at, created_by, created_at, updated_by, updated_at, item_id, content_hash`

type scanner interface{ Scan(dest ...any) error }

func scanRecord(r scanner) (Record, error) {
	var rec Record
	var doc, cols, probs, est []byte
	err := r.Scan(&doc, &rec.Revision, &cols, &rec.MinGrade, &rec.Status, &probs, &est, &rec.CheckedKG, &rec.CheckedAt, &rec.CreatedBy, &rec.CreatedAt,
		&rec.UpdatedBy, &rec.UpdatedAt, &rec.ItemID, &rec.ContentHash)
	if err != nil {
		return rec, err
	}
	for _, f := range []struct {
		raw []byte
		to  any
	}{{doc, &rec.Doc}, {cols, &rec.Columns}, {probs, &rec.Problems}, {est, &rec.Estimate}} {
		if err := json.Unmarshal(f.raw, f.to); err != nil {
			return rec, kernel.Wrap(kernel.CodeInternal, err, "a saved query is not readable")
		}
	}
	rec.CheckedAt, rec.CreatedAt, rec.UpdatedAt = rec.CheckedAt.UTC(), rec.CreatedAt.UTC(), rec.UpdatedAt.UTC()
	return rec, nil
}

func (s *Service) list(ctx context.Context) ([]Record, error) {
	var out []Record
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+recordColumns+` FROM saved_query ORDER BY query_id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			rec, err := scanRecord(rows)
			if err != nil {
				return err
			}
			out = append(out, rec)
		}
		return rows.Err()
	})
	return out, err
}

func (s *Service) read(ctx context.Context, id string) (Record, error) {
	var rec Record
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		var err error
		rec, err = scanRecord(tx.QueryRowContext(ctx, `SELECT `+recordColumns+` FROM saved_query WHERE query_id = $1`, id))
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return rec, kernel.Errorf(kernel.CodeNotFound, "no saved query %q", id)
	}
	return rec, err
}

func asJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// insert keeps a new saved query. An id used, or a tool name another query has, is a conflict that says which.
func (s *Service) insert(ctx context.Context, rec Record) error {
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		if err := toolNameFree(ctx, tx, rec.Doc.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO saved_query (query_id, tool_name, `+recordColumns+`)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`, rec.Doc.ID, ToolName(rec.Doc.ID), asJSON(rec.Doc), rec.Revision,
			asJSON(rec.Columns), rec.MinGrade, rec.Status, asJSON(rec.Problems), asJSON(rec.Estimate), rec.CheckedKG, rec.CheckedAt, rec.CreatedBy, rec.CreatedAt,
			rec.UpdatedBy, rec.UpdatedAt, rec.ItemID, rec.ContentHash)
		return err
	})
	if pgconn.IsUniqueViolation(err) {
		return kernel.Errorf(kernel.CodeConflict, "there is a saved query %q already", rec.Doc.ID)
	}
	return err
}

// toolNameFree refuses an id whose tool name another query has (REQ-597): a-b and a_b would be one tool.
func toolNameFree(ctx context.Context, tx *sql.Tx, id string) error {
	var other string
	err := tx.QueryRowContext(ctx, `SELECT query_id FROM saved_query WHERE tool_name = $1 AND query_id <> $2`, ToolName(id), id).Scan(&other)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return &ToolNameTaken{ID: id, Other: other}
}

// ToolNameTaken is the refusal of an id whose MCP tool name is the one of another saved query.
type ToolNameTaken struct{ ID, Other string }

func (e *ToolNameTaken) Error() string {
	return "the id " + e.ID + " makes the tool name " + ToolName(e.ID) + ", which the saved query " + e.Other + " has"
}

// replace keeps a new revision of a saved query when the revision the caller read is the one kept.
func (s *Service) replace(ctx context.Context, rec Record, read int64) error {
	return s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE saved_query SET doc = $2, revision = $3, columns = $4, min_grade = $5, status = $6, problems = $7, estimate = $8,
			checked_kg = $9, checked_at = $10, updated_by = $11, updated_at = $12, item_id = $14, content_hash = $15 WHERE query_id = $1 AND revision = $13`, rec.Doc.ID,
			asJSON(rec.Doc), rec.Revision, asJSON(rec.Columns), rec.MinGrade, rec.Status, asJSON(rec.Problems), asJSON(rec.Estimate), rec.CheckedKG, rec.CheckedAt,
			rec.UpdatedBy, rec.UpdatedAt, read, rec.ItemID, rec.ContentHash)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return &Stale{ID: rec.Doc.ID}
		}
		return nil
	})
}

// Stale is the refusal of a change of a saved query that another change came before: the revision the caller read is not the one kept.
type Stale struct{ ID string }

func (e *Stale) Error() string { return "the saved query " + e.ID + " was changed after it was read" }

// keepCheck writes what a check found of a revision; a query that was changed meanwhile keeps what that change found.
func (s *Service) keepCheck(ctx context.Context, rec Record) error {
	return s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE saved_query SET columns = $2, min_grade = $3, status = $4, problems = $5, checked_kg = $6, checked_at = $7
			WHERE query_id = $1 AND revision = $8`, rec.Doc.ID, asJSON(rec.Columns), rec.MinGrade, rec.Status, asJSON(rec.Problems), rec.CheckedKG, rec.CheckedAt, rec.Revision)
		return err
	})
}

func (s *Service) remove(ctx context.Context, id string) error {
	return s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM saved_query WHERE query_id = $1`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return kernel.Errorf(kernel.CodeNotFound, "no saved query %q", id)
		}
		return nil
	})
}
