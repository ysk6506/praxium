package pgduplicates

import (
	"context"
	"database/sql"
	"strings"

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
		res, e := tx.ExecContext(ctx, bornMergeSQL(schema), rec.Survivor, rec.Absorbed, kg.String(), seq, rec.Type)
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

// bornMergeSQL records that the object with the id $2 is one with the live object $1 of a storage schema: the registry holds $2 as an object retired at the change number $4, the
// identity history says it went into $1, and the ledger of the merges has the merge as born (dup_merge.born), its range computed. $3 is the id of the KG and $5 the id of the
// type. A merge that says $1 went into another is over, since $1 is live: it is closed, so that no two merges go the two ways round. It writes nothing, and changes no row of the ledger, when $2 is a live object of its own, when a merge of $2 stands, or when $1 is not a live object.
func bornMergeSQL(schema string) string {
	return strings.NewReplacer("{object}", pgschema.Qualified(schema, pgschema.TableObject), "{event}", pgschema.Qualified(schema, pgschema.TableIdentityEvent)).Replace(
		`WITH x AS (SELECT obj_no, type_no, name, min_grade FROM {object} WHERE ref = $1 AND retired_seq IS NULL AND ref <> $2
				AND NOT EXISTS (SELECT 1 FROM dup_merge m WHERE m.kg_id = $3 AND m.absorbed = $2 AND m.state = 'merged')
				AND NOT EXISTS (SELECT 1 FROM {object} o WHERE o.ref = $2 AND o.retired_seq IS NULL)),
			made AS (INSERT INTO {object} (obj_no, ref, type_no, name, min_grade, seq_from, retired_seq, first_key)
				SELECT n.no, $2, x.type_no, x.name, x.min_grade, $4, $4, NULL FROM x, public.praxium_next_obj_nos(1) AS n(no)
				WHERE NOT EXISTS (SELECT 1 FROM {object} o WHERE o.ref = $2) RETURNING obj_no),
			y AS (SELECT obj_no FROM made UNION ALL SELECT o.obj_no FROM {object} o, x WHERE o.ref = $2),
			told AS (INSERT INTO {event} (change_seq, ord, event_kind, retired_obj_no, into_obj_no, link_ref_map)
				SELECT $4, (SELECT COALESCE(MAX(ord) + 1, 0) FROM {event} WHERE change_seq = $4), 'merge', y.obj_no, x.obj_no, '[]'::jsonb FROM y, x RETURNING 1),
			undone AS (UPDATE dup_merge SET state = 'split', split_seq = $4, moves = '[]'::jsonb, collisions = NULL, recomputed = true
				WHERE kg_id = $3 AND absorbed = $1 AND state = 'merged' AND EXISTS (SELECT 1 FROM told) RETURNING 1)
		INSERT INTO dup_merge (kg_id, type_id, survivor, absorbed, state, merge_seq, keys, identifiers, moves, recomputed, born, applied_at)
			SELECT $3, $5, $1, $2, 'merged', $4, '[]', '[]', '[]', true, true, now() FROM told
			ON CONFLICT (kg_id, absorbed) DO UPDATE SET type_id = EXCLUDED.type_id, survivor = EXCLUDED.survivor, state = 'merged', merge_seq = EXCLUDED.merge_seq, split_seq = NULL,
				keys = '[]', identifiers = '[]', moves = '[]', collisions = NULL, cause = NULL, recomputed = true, born = true, applied_at = now()`)
}
