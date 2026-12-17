package pgduplicates

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// LateLines implements duplicates.Ledger (ADR-0255 decision 4). A key line that was made after the merge, while the two objects were one thing, is held by the survivor (or the
// object it went into): a source that changed a key value while the objects were merged made it. The change batch that bound the line says which source made it. The lines
// the record has already are not given.
func (s *Store) LateLines(ctx context.Context, kg graph.KGID, rec duplicates.MergeRecord, chain []string) ([]duplicates.LateLine, error) {
	var out []duplicates.LateLine
	err := s.pool.Tx(ctx, pgconn.RoleApplier, true, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		have, e := heldLines(ctx, tx, kg, rec.Absorbed)
		if e != nil {
			return e
		}
		lines, e := lateLines(ctx, tx, schema, chain, rec.MergeSeq)
		if e != nil {
			return e
		}
		for _, l := range lines {
			if !holds(have, l.keyLine) {
				out = append(out, duplicates.LateLine{TypeNo: l.TypeNo, CtxNo: l.CtxNo, SigHash: l.SigHash, Source: l.Source})
			}
		}
		return nil
	})
	return out, pgconn.DBErr(err, "read the key lines made while merged")
}

// AddKeys implements duplicates.Ledger: the lines are added to the lines of the record, so that a split gives them back to the absorbed object.
func (s *Store) AddKeys(ctx context.Context, kg graph.KGID, rec duplicates.MergeRecord, lines []duplicates.LateLine) error {
	if len(lines) == 0 {
		return nil
	}
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		have, e := heldLines(ctx, tx, kg, rec.Absorbed)
		if e != nil {
			return e
		}
		n := len(have)
		for _, l := range lines {
			k := keyLine{TypeNo: l.TypeNo, CtxNo: l.CtxNo, SigHash: l.SigHash}
			if !holds(have, k) {
				have = append(have, k)
			}
		}
		if len(have) == n {
			return nil
		}
		_, e = tx.ExecContext(ctx, `UPDATE dup_merge SET keys = $3::jsonb WHERE kg_id = $1 AND absorbed = $2`, kg.String(), rec.Absorbed, jsonText(have))
		return e
	})
	return pgconn.DBErr(err, "attribute the key lines made while merged")
}

// heldLines are the lines the record of a merge has.
func heldLines(ctx context.Context, tx *sql.Tx, kg graph.KGID, absorbed string) ([]keyLine, error) {
	var raw []byte
	if e := tx.QueryRowContext(ctx, `SELECT keys FROM dup_merge WHERE kg_id = $1 AND absorbed = $2`, kg.String(), absorbed).Scan(&raw); e != nil {
		return nil, e
	}
	var have []keyLine
	return have, json.Unmarshal(raw, &have)
}

// lateLine is a key line bound after the merge with the source of the change that bound it.
type lateLine struct {
	keyLine
	Source string
}

// lateLines are the lines the objects of the chain hold that were bound after the merge.
func lateLines(ctx context.Context, tx *sql.Tx, schema string, chain []string, mergeSeq int64) ([]lateLine, error) {
	rows, err := tx.QueryContext(ctx, `SELECT k.type_no, k.ctx_no, encode(k.sig_hash, 'hex'), COALESCE(b.source_id, '')
		FROM `+pgschema.Qualified(schema, pgschema.TableObjectKey)+` k
		JOIN `+pgschema.Qualified(schema, pgschema.TableObject)+` o ON o.obj_no = k.obj_no
		LEFT JOIN `+pgschema.Qualified(schema, pgschema.TableChangeBatch)+` b ON b.change_seq = k.bound_seq
		WHERE o.ref = ANY($1::text[]) AND k.bound_seq > $2 ORDER BY k.bound_seq, k.type_no, k.ctx_no, k.sig_hash`, textArray(chain), mergeSeq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []lateLine
	for rows.Next() {
		var l lateLine
		if err := rows.Scan(&l.TypeNo, &l.CtxNo, &l.SigHash, &l.Source); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func holds(lines []keyLine, l keyLine) bool {
	for _, h := range lines {
		if h == l {
			return true
		}
	}
	return false
}
