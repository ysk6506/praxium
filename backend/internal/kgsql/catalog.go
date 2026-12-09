package kgsql

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// Catalog finds a KG by what a caller wrote (its id, its name or the alias main) in the catalog of the KGs: the number that names its schemas and its id.
// A KG that is not there is an error of graph.CodeKGNotFound.
func Catalog(pool *pgconn.Pool) func(ctx context.Context, ref string) (Target, error) {
	return func(ctx context.Context, ref string) (Target, error) {
		var t Target
		err := pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT kg_no, kg_id FROM kg_catalog WHERE kg_id = $1 OR name = $1 OR ($1 = 'main' AND role = 'production')
				ORDER BY kg_no LIMIT 1`, ref).Scan(&t.No, &t.ID)
		})
		if errors.Is(err, sql.ErrNoRows) {
			return t, kernel.Errorf(graph.CodeKGNotFound, "no KG %q", ref)
		}
		return t, err
	}
}
