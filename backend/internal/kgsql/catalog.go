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
	return CatalogVia(pool, nil)
}

// CatalogVia is Catalog with the lookup in a place of the lookups of the executor (queryexec.Executor.Lookup, ADR-0220): the catalog is read for every
// request, and a read pool that is full of queries must not leave it waiting for the end of one. A lane that has no place in time is the error of the
// refusal "busy". A nil lane reads at once.
func CatalogVia(pool *pgconn.Pool, lane interface {
	Lookup(ctx context.Context, fn func(context.Context) error) error
}) func(ctx context.Context, ref string) (Target, error) {
	read := func(ctx context.Context, ref string) (Target, error) {
		var t Target
		err := pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT kg_no, kg_id, role = 'production' FROM kg_catalog WHERE kg_id = $1 OR name = $1 OR ($1 = 'main' AND role = 'production')
				ORDER BY kg_no LIMIT 1`, ref).Scan(&t.No, &t.ID, &t.Production)
		})
		if errors.Is(err, sql.ErrNoRows) {
			return t, kernel.Errorf(graph.CodeKGNotFound, "no KG %q", ref)
		}
		return t, err
	}
	if lane == nil {
		return read
	}
	return func(ctx context.Context, ref string) (Target, error) {
		var t Target
		err := lane.Lookup(ctx, func(ctx context.Context) (err error) {
			t, err = read(ctx, ref)
			return err
		})
		return t, err
	}
}
