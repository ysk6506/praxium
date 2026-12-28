package pgduplicates

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The merges that no object was moved by (ADR-0265): see duplicates/born.go.

// dropBornKeys takes away the lines of the index of the objects that hold a born merge (its survivor and the ones it went into): no line was moved by it, so the records are
// read again and bind the keys anew. The lines that another standing merge moved are kept where they are, except those of the merges that put the survivor into the objects
// that hold it now, which are of the survivor itself.
func dropBornKeys(ctx context.Context, tx *sql.Tx, schema string, kg graph.KGID, survivor string, holders []int64) error {
	if len(holders) == 0 {
		return nil // not a born merge (bornHolders)
	}
	path := []string{survivor}
	for cur := survivor; len(path) <= maxChain; {
		var next string
		e := tx.QueryRowContext(ctx, `SELECT survivor FROM dup_merge WHERE kg_id = $1 AND absorbed = $2 AND state = 'merged'`, kg.String(), cur).Scan(&next)
		if e == sql.ErrNoRows {
			break
		}
		if e != nil {
			return e
		}
		path, cur = append(path, cur), next
	}
	for _, h := range holders {
		if _, e := tx.ExecContext(ctx, `DELETE FROM `+pgschema.Qualified(schema, pgschema.TableObjectKey)+` k WHERE k.obj_no = $2 AND NOT EXISTS (
				SELECT 1 FROM dup_merge m CROSS JOIN LATERAL jsonb_to_recordset(m.keys) AS u(type_no int, ctx_no bigint, sig_hash text)
				WHERE m.kg_id = $1 AND m.state = 'merged' AND NOT (m.absorbed = ANY($3::text[])) AND u.type_no = k.type_no AND u.ctx_no = k.ctx_no AND decode(u.sig_hash, 'hex') = k.sig_hash)`,
			kg.String(), h, textArray(path)); e != nil {
			return e
		}
	}
	return nil
}

// Born implements duplicates.Ledger. The identity event takes the change number the KG is at.
func (s *Store) Born(ctx context.Context, kg graph.KGID, rec duplicates.MergeRecord) (bool, error) {
	var made bool
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		var seq int64
		if e := tx.QueryRowContext(ctx, `SELECT COALESCE(max(change_seq), 0) FROM `+pgschema.Qualified(schema, pgschema.TableChangeBatch)).Scan(&seq); e != nil {
			return e
		}
		res, e := tx.ExecContext(ctx, pgschema.BornMergeSQL(schema), rec.Survivor, rec.Absorbed, kg.String(), seq, rec.Type)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		made = n > 0
		return e
	})
	return made, pgconn.DBErr(err, "write the record of a join an earlier release made")
}

// Unfed implements duplicates.Ledger.
func (s *Store) Unfed(ctx context.Context, kg graph.KGID, ids []string) ([]string, error) {
	var out []string
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		rows, e := tx.QueryContext(ctx, `SELECT o.ref FROM `+pgschema.Qualified(schema, pgschema.TableObject)+` o WHERE o.ref = ANY($1::text[]) AND o.retired_seq IS NULL
			AND NOT EXISTS (SELECT 1 FROM `+pgschema.Qualified(schema, pgschema.TableRecordRef)+` x WHERE x.role = $2 AND x.target_no = o.obj_no) ORDER BY o.ref`,
			textArray(ids), pgschema.RefRoleIdentity)
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var ref string
			if e := rows.Scan(&ref); e != nil {
				return e
			}
			out = append(out, ref)
		}
		return rows.Err()
	})
	return out, pgconn.DBErr(err, "find the objects no record is under")
}

// bornHolders are the objects whose lines the split of a born merge takes away: none for a merge that moved an object, whose lines are given back instead.
func bornHolders(born bool, holders []int64) []int64 {
	if !born {
		return nil
	}
	return holders
}
