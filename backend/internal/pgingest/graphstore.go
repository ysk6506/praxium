package pgingest

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The graph stores a person registered and the store each KG is copied into (migration 0017 of adapter.pgconn, ADR-0172).

var _ graph.GraphStoreKeeper = (*Store)(nil)

const graphStoreColumns = "store_id, kind, addr, username, use_tls, ca_pem, password_secret, created_at, updated_at, max_sensitivity"

// sensitivityOf is the text a store keeps: an empty level is open.
func sensitivityOf(s model.Sensitivity) string {
	if s == "" {
		return string(model.SensitivityOpen)
	}
	return string(s)
}

type rowScanner interface{ Scan(dest ...any) error }

func scanGraphStore(r rowScanner) (graph.GraphStore, error) {
	var s graph.GraphStore
	err := r.Scan(&s.ID, &s.Kind, &s.Addr, &s.User, &s.TLS, &s.CAPEM, &s.PasswordSecret, &s.CreatedAt, &s.UpdatedAt, &s.MaxSensitivity)
	s.CreatedAt, s.UpdatedAt = s.CreatedAt.UTC(), s.UpdatedAt.UTC()
	return s, err
}

// ListGraphStores lists the stores by id.
func (s *Store) ListGraphStores(ctx context.Context) ([]graph.GraphStore, error) {
	var out []graph.GraphStore
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT "+graphStoreColumns+" FROM graph_store ORDER BY store_id")
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			g, err := scanGraphStore(rows)
			if err != nil {
				return err
			}
			out = append(out, g)
		}
		return rows.Err()
	})
	return out, dbErr(err, "list the graph stores")
}

// GraphStore reads one store.
func (s *Store) GraphStore(ctx context.Context, id string) (graph.GraphStore, bool, error) {
	var out graph.GraphStore
	found := false
	err := s.read(ctx, func(tx *sql.Tx) error {
		g, err := scanGraphStore(tx.QueryRowContext(ctx, "SELECT "+graphStoreColumns+" FROM graph_store WHERE store_id = $1", id))
		if isNoRows(err) {
			return nil
		}
		out, found = g, err == nil
		return err
	})
	return out, found, dbErr(err, "read the graph store")
}

// CreateGraphStore makes a store; one with that id is a conflict.
func (s *Store) CreateGraphStore(ctx context.Context, g graph.GraphStore) error {
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO graph_store ("+graphStoreColumns+") VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)",
			g.ID, g.Kind, g.Addr, g.User, g.TLS, g.CAPEM, g.PasswordSecret, g.CreatedAt.UTC(), g.UpdatedAt.UTC(), sensitivityOf(g.MaxSensitivity))
		return err
	})
	if pgconn.IsUniqueViolation(err) {
		return kernel.Errorf(kernel.CodeConflict, "there is a graph store %q already", g.ID)
	}
	return dbErr(err, "make the graph store")
}

// UpdateGraphStore replaces what a store holds but its id, kind and creation time.
func (s *Store) UpdateGraphStore(ctx context.Context, g graph.GraphStore) error {
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE graph_store SET addr = $2, username = $3, use_tls = $4, ca_pem = $5, password_secret = $6, updated_at = $7, max_sensitivity = $8
			WHERE store_id = $1`, g.ID, g.Addr, g.User, g.TLS, g.CAPEM, g.PasswordSecret, g.UpdatedAt.UTC(), sensitivityOf(g.MaxSensitivity))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNoStore(g.ID)
		}
		return nil
	})
	return storeErr(err, "change the graph store")
}

// DeleteGraphStore deletes a store that no KG is copied into.
func (s *Store) DeleteGraphStore(ctx context.Context, id string) error {
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM graph_store WHERE store_id = $1", id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNoStore(id)
		}
		return nil
	})
	if pgconn.IsStillReferenced(err) {
		return kernel.Errorf(kernel.CodeConflict, "the graph store %q is the store of a KG: take the KG off it first", id)
	}
	return storeErr(err, "delete the graph store")
}

// KGGraphStore says into which store a KG is copied.
func (s *Store) KGGraphStore(ctx context.Context, kg graph.KGID) (graph.KGGraphStore, bool, error) {
	out := graph.KGGraphStore{KG: kg}
	found := false
	err := s.read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, "SELECT store_id, graph_name FROM kg_graph_store WHERE kg_id = $1", kg.String()).Scan(&out.Store, &out.Graph)
		if isNoRows(err) {
			return nil
		}
		found = err == nil
		return err
	})
	return out, found, dbErr(err, "read the graph store of the KG")
}

// SetKGGraphStore makes a KG be copied into a store.
func (s *Store) SetKGGraphStore(ctx context.Context, b graph.KGGraphStore) error {
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		if _, err := kgNoOf(ctx, tx, b.KG); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO kg_graph_store (kg_id, store_id, graph_name) VALUES ($1, $2, $3)
			ON CONFLICT (kg_id) DO UPDATE SET store_id = EXCLUDED.store_id, graph_name = EXCLUDED.graph_name`, b.KG.String(), b.Store, b.Graph)
		return err
	})
	switch {
	case pgconn.IsMissingReference(err):
		return errNoStore(b.Store)
	case pgconn.IsUniqueViolation(err):
		return kernel.Errorf(kernel.CodeConflict, "another KG is copied into the graph %q of the graph store %q: give each KG its own graph", b.Graph, b.Store)
	}
	return storeErr(err, "set the graph store of the KG")
}

// ClearKGGraphStore makes a KG be copied into no store.
func (s *Store) ClearKGGraphStore(ctx context.Context, kg graph.KGID) error {
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM kg_graph_store WHERE kg_id = $1", kg.String())
		return err
	})
	return dbErr(err, "clear the graph store of the KG")
}

func errNoStore(id string) error {
	return kernel.Errorf(kernel.CodeNotFound, "there is no graph store %q", id)
}

// storeErr keeps the errors of this file that are already of a code, and gives the database's the words of what was done.
func storeErr(err error, what string) error {
	if err == nil || kernel.CodeOf(err) != kernel.CodeInternal {
		return err
	}
	return dbErr(err, what)
}
