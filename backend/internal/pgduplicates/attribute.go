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

// Attribute implements duplicates.Ledger (ADR-0255 decision 4). A key line that was made after the merge, while the two objects were one thing, is held by the survivor (or the
// object it went into): a source that changed a key value while the objects were merged made it. It belongs to the absorbed side when the source that made it (the change
// batch that bound it says which) has records only on that side, or has records on both sides and the key is one the values of the absorbed side's records make and the survivor
// side's do not. A line that is neither is left, and a line that is not clear stops the split.
func (s *Store) Attribute(ctx context.Context, kg graph.KGID, rec duplicates.MergeRecord, chain []string, origin duplicates.SplitOrigin) error {
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		schema, e := schemaOf(ctx, tx, kg)
		if e != nil {
			return e
		}
		var raw []byte
		if e := tx.QueryRowContext(ctx, `SELECT keys FROM dup_merge WHERE kg_id = $1 AND absorbed = $2`, kg.String(), rec.Absorbed).Scan(&raw); e != nil {
			return e
		}
		var have []keyLine
		if e := json.Unmarshal(raw, &have); e != nil {
			return e
		}
		lines, e := lateLines(ctx, tx, schema, chain, rec.MergeSeq)
		if e != nil {
			return e
		}
		var add []keyLine
		for _, l := range lines {
			if holds(have, l.keyLine) {
				continue
			}
			mine, e := absorbedLine(l, origin)
			if e != nil {
				return e
			}
			if mine {
				add = append(add, l.keyLine)
			}
		}
		if len(add) == 0 {
			return nil
		}
		_, e = tx.ExecContext(ctx, `UPDATE dup_merge SET keys = $3::jsonb WHERE kg_id = $1 AND absorbed = $2`, kg.String(), rec.Absorbed, jsonText(append(have, add...)))
		return e
	})
	if err == duplicates.ErrOriginUnclear {
		return err
	}
	return pgconn.DBErr(err, "attribute the key lines made while merged")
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

// absorbedLine says whether a line made while merged is the absorbed side's, and ErrOriginUnclear when it cannot be told.
func absorbedLine(l lateLine, o duplicates.SplitOrigin) (bool, error) {
	if l.Source == "" {
		return false, nil // no source made it: a change of the KG that is not an ingest
	}
	mine, theirs := o.Absorbed.Sources[l.Source], o.Survivor.Sources[l.Source]
	switch {
	case mine && !theirs:
		return true, nil
	case !mine:
		return false, nil
	}
	inMine, inTheirs := l.CtxNo == 0 && o.Absorbed.Keys[l.SigHash], l.CtxNo == 0 && o.Survivor.Keys[l.SigHash]
	switch {
	case inMine && !inTheirs:
		return true, nil
	case inTheirs && !inMine:
		return false, nil
	}
	return false, duplicates.ErrOriginUnclear
}
