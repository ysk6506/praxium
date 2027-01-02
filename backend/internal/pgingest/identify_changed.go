package pgingest

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
)

// The objects of the decisions that changed or were withdrawn (ADR-0266 decisions 6 and 9): what the range of a run takes for them beside the decisions its records
// stand at (identify_places.go).

// followSQL are the objects the ids of $1 stand for by the history: themselves and what each went into by its last event, while that is a merge.
const followSQL = "WITH RECURSIVE f(no, hop) AS (SELECT o.obj_no, 0 FROM {obj} o WHERE o.ref = ANY($1::text::text[]) UNION SELECT e.into_obj_no, f.hop + 1 FROM f " +
	"CROSS JOIN LATERAL (SELECT x.event_kind, x.into_obj_no FROM {idev} x WHERE x.retired_obj_no = f.no ORDER BY x.change_seq DESC, x.ord DESC LIMIT 1) e " +
	"WHERE e.event_kind = 'merge' AND f.hop < 64) SELECT DISTINCT no FROM f"

// standingFor are the numbers of the objects the ids stand for.
func (r *identRun) standingFor(ctx context.Context, tx *sql.Tx, refs []string) ([]int64, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	query := r.q(followSQL)
	r.saw(tx, "read the objects of the decisions that changed", query, textArray(refs))
	rows, err := tx.QueryContext(ctx, query, textArray(refs))
	if err != nil {
		return nil, dbErr(err, "read the objects of the decisions that changed")
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var no int64
		if err := rows.Scan(&no); err != nil {
			return nil, dbErr(err, "read the number of an object")
		}
		out = append(out, no)
	}
	return out, dbErr(rows.Err(), "read the objects of the decisions that changed")
}

// markFound marks the keys the places of an object were found by.
func markFound(m *marks, hits []placeHit) {
	for _, h := range hits {
		if h.ctx >= 0 {
			m.add(xkKeyAt, h.ctx*scopeCtxStep+int64(h.key.typ), h.key.raw)
		}
	}
}

// decidedGoneSQL marks as objects the records may move away from (identify_gone.go) the ones of $1 that may be parents: a decision moves records without their having
// changed, and what stands on the object is identified again as it is when a key of the object changed. They are marked xkDecided too: the object of a decision itself
// does not stand on anything, so the mark does not close it when it is left with no record (ADR-0266 decision 8).
const decidedGoneSQL = "INSERT INTO {xkey} (kind, key_no, key_hash) SELECT m.kind::smallint, o.obj_no, ''::bytea FROM {obj} o CROSS JOIN (VALUES ({XG}), ({XD})) m(kind) " +
	"WHERE o.obj_no = ANY($1::text::bigint[]) AND (o.type_no = ANY({parents}) OR EXISTS (SELECT 1 FROM {okey} k WHERE k.type_no = ANY({ctxtypes}) AND k.ctx_no = o.obj_no) " +
	"OR EXISTS (SELECT 1 FROM {link} l WHERE l.dst = o.obj_no AND l.type_no = ANY({ctxlinks}))) ON CONFLICT DO NOTHING"

// shakeDecided notes the objects of the decisions that changed, whose dependents are read again.
func (r *identRun) shakeDecided(ctx context.Context, tx *sql.Tx, standing []int64) error {
	if len(standing) == 0 {
		return nil
	}
	nos := make([]string, len(standing))
	for i, n := range standing {
		nos[i] = strconv.FormatInt(n, 10)
	}
	n, err := r.exec(ctx, tx, "note the objects the decisions move records of", r.goneQuery(decidedGoneSQL), textArray(nos))
	r.st.Lost += n
	return err
}

// markChanged marks the keys the due rows keep of their objects, and gives the ids of the objects of the rows that changed or were withdrawn.
func (r *identRun) markChanged(m *marks) []string {
	due := map[[2]string]bool{}
	for _, p := range r.st.Due {
		due[p] = true
	}
	changed := r.st.changedObjects()
	for _, row := range r.st.Decisions {
		if !due[pairOfRow(row)] {
			continue
		}
		for _, side := range row.Sides {
			for _, k := range side.Keys {
				m.add(xkKeyAt, int64(row.Type), k)
			}
		}
	}
	return changed
}

// changedObjects are the ids of the objects of the decisions that changed or were withdrawn since the KG was computed under them: those of the pairs the KG has no
// result of the row for, and those of the pairs no row decides any more.
func (st *identState) changedObjects() []string {
	var out []string
	for _, p := range st.Withdrawn {
		out = append(out, p[0], p[1])
	}
	for _, p := range st.Due {
		out = append(out, p[0], p[1])
	}
	return out
}

// markTouched marks the objects and the keys of the rows a record of the run stands at, and of the ones the KG last told as contradicted.
func (r *identRun) markTouched(ctx context.Context, tx *sql.Tx, m *marks, found map[string][]placeHit) error {
	var refs []string
	rows := touched(r.st.Decisions, found)
	for _, row := range r.st.Decisions {
		if slices.Contains(r.st.Stuck, pairOfRow(row)) {
			rows = append(rows, row)
		}
	}
	for _, row := range rows {
		refs = append(refs, row.Sides[0].Object, row.Sides[1].Object)
	}
	numbers, err := r.numbersByRef(ctx, tx, refs)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if no, ok := numbers[ref]; ok {
			m.add(xkObjNew, no, "")
		}
		markFound(m, found[ref])
	}
	return nil
}
