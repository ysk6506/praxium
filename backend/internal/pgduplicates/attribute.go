package pgduplicates

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// HeldLines implements duplicates.Ledger (ADR-0255 decision 3). The lines of the index the objects of the chain hold, with whether the record of the merge has them and whether they
// were bound after the merge: a source that changed a key value while the objects were merged made the late ones, and the change batch that bound a line says which source did.
func (s *Store) HeldLines(ctx context.Context, kg graph.KGID, rec duplicates.MergeRecord, chain []string) ([]duplicates.HeldLine, error) {
	var out []duplicates.HeldLine
	err := s.pool.Tx(ctx, pgconn.RoleApplier, true, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		have, e := heldLines(ctx, tx, kg, rec.Absorbed)
		if e != nil {
			return e
		}
		lines, e := chainLines(ctx, tx, schema, chain, rec.MergeSeq)
		if e != nil {
			return e
		}
		for _, l := range lines {
			out = append(out, duplicates.HeldLine{LateLine: duplicates.LateLine{TypeNo: l.TypeNo, CtxNo: l.CtxNo, SigHash: l.SigHash, Source: l.Source, Shape: l.Shape}, Moved: holds(have, l.keyLine), Late: l.late})
		}
		return nil
	})
	return out, pgconn.DBErr(err, "read the key lines of the objects of a merge")
}

// SetKeys implements duplicates.Ledger: the lines are the lines of the record, so that a split gives exactly them back to the absorbed object.
func (s *Store) SetKeys(ctx context.Context, kg graph.KGID, rec duplicates.MergeRecord, lines []duplicates.LateLine) error {
	keys := make([]keyLine, 0, len(lines))
	for _, l := range lines {
		k := keyLine{TypeNo: l.TypeNo, CtxNo: l.CtxNo, SigHash: l.SigHash}
		if !holds(keys, k) {
			keys = append(keys, k)
		}
	}
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `UPDATE dup_merge SET keys = $3::jsonb WHERE kg_id = $1 AND absorbed = $2`, kg.String(), rec.Absorbed, jsonText(keys))
		return e
	})
	return pgconn.DBErr(err, "give the key lines of a merge to its sides")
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

// chainLine is a key line a chain holds, with the source of the change that bound it and whether that was after the merge.
type chainLine struct {
	keyLine
	Source string
	Shape  string
	late   bool
}

// chainLines are the lines the objects of the chain hold.
func chainLines(ctx context.Context, tx *sql.Tx, schema string, chain []string, mergeSeq int64) ([]chainLine, error) {
	rows, err := tx.QueryContext(ctx, `SELECT k.type_no, k.ctx_no, encode(k.sig_hash, 'hex'), COALESCE(b.source_id, ''), k.bound_seq > $2, COALESCE(k.sig, '')
		FROM `+pgschema.Qualified(schema, pgschema.TableObjectKey)+` k
		JOIN `+pgschema.Qualified(schema, pgschema.TableObject)+` o ON o.obj_no = k.obj_no
		LEFT JOIN `+pgschema.Qualified(schema, pgschema.TableChangeBatch)+` b ON b.change_seq = k.bound_seq
		WHERE o.ref = ANY($1::text[]) ORDER BY k.bound_seq, k.type_no, k.ctx_no, k.sig_hash`, textArray(chain), mergeSeq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []chainLine
	for rows.Next() {
		var l chainLine
		var sig string
		if err := rows.Scan(&l.TypeNo, &l.CtxNo, &l.SigHash, &l.Source, &l.late, &sig); err != nil {
			return nil, err
		}
		l.Shape = shapeOf(sig)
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

// shapeOf is the name of the key a line was kept with the text of: the references of its parts, joined by +, as the key names of the objects are made (a context part is not part of
// the name). The text is [shape, values] and only the shape is read: a value is never taken from it. It is empty when the index kept no text or it is not of that form.
func shapeOf(text string) string {
	if text == "" {
		return ""
	}
	var doc []json.RawMessage
	if json.Unmarshal([]byte(text), &doc) != nil || len(doc) != 2 {
		return ""
	}
	var shape [][2]string
	if json.Unmarshal(doc[0], &shape) != nil {
		return ""
	}
	var refs []string
	for _, p := range shape {
		if p[0] != string(graph.PartContext) {
			refs = append(refs, p[1])
		}
	}
	return strings.Join(refs, "+")
}
