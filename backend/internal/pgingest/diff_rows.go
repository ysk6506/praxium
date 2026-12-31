package pgingest

import (
	"context"
	"database/sql"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The rows phase of the difference (ADR-0127): each source of what can change is read a range at a time by its key, and what differs from
// the KG is written to calc_diffrow.

// diffSource is a source of the rows phase: its number, its table and what else a row of it is, and what a unit does with a range of it.
type diffSource struct {
	col, from, cond string
	do              func(r *diffRun, ctx context.Context, tx *sql.Tx, lo, hi int64) error
}

// diffSources are the sources read by a number (the keys are read by their own place). The objects the run retires are read as a range of
// the objects of the run whatever their reason (the statements take the ones that retire), so that a unit reads the rows of its range
// however few of them retire.
var diffSources = map[string]diffSource{
	diffPartObjects: {"obj_no", "{stobj}", "", (*diffRun).objects},
	diffPartRetire:  {"obj_no", "{objrun}", "", (*diffRun).retire},
	diffPartLinks:   {"link_no", "{stlink}", "", (*diffRun).links},
	diffPartRefs:    {"rid", "{rec}", "", (*diffRun).refLinks},
	diffPartIso:     {"entity_no", "{iso}", "kind = {KLINK} AND ", (*diffRun).isoLinks},
	// a run that does not compute everything of its source reads none of them ({FULLSRC} is 0)
	diffPartOrphans: {"link_no", "{link}", "{FULLSRC} > 0 AND ", (*diffRun).orphanLinks},
}

// rowsUnit does the unit the place of the rows phase says: the next range of its source. A range shorter than a unit is the last of the
// source, and the place goes on to the next one.
func (r *diffRun) rowsUnit(ctx context.Context, tx *sql.Tx) error {
	if r.st.Part == diffPartKeys {
		return r.keys(ctx, tx)
	}
	src := diffSources[r.st.Part]
	var n int
	var hi int64
	if _, err := r.rangeEnd(ctx, tx, "find the end of the range of "+r.st.Part, diffExtentSQL(src.col, src.from, src.cond), []any{&n, &hi}, r.st.Cur, r.st.Size); err != nil {
		return err
	}
	if n > 0 {
		if err := src.do(r, ctx, tx, r.st.Cur, hi); err != nil {
			return err
		}
	}
	if n < r.st.Size {
		r.nextPart()
	} else {
		r.st.Cur = hi
	}
	return nil
}

// nextPart moves the place to the start of the next source.
func (r *diffRun) nextPart() {
	parts := diffParts()
	r.st.Part, r.st.Cur = parts[slices.Index(parts, r.st.Part)+1], 0
}

// typesOf reads the types of the rows of a range a statement gives (a row without a type is not one of the source).
func (r *diffRun) typesOf(ctx context.Context, tx *sql.Tx, what, query string, lo, hi int64) ([]int, error) {
	var out []int
	err := r.query(ctx, tx, what, query, func(rows *sql.Rows) error {
		var t sql.NullInt64
		if err := rows.Scan(&t); err != nil {
			return err
		}
		if t.Valid {
			out = append(out, int(t.Int64))
		}
		return nil
	}, lo, hi)
	slices.Sort(out)
	return out, err
}

// ofType is a statement of the rows of a type, which reads the table of the type.
func (r *diffRun) ofType(query string, typeNo int) string {
	return strings.ReplaceAll(query, "{T}", r.sp.Ref(pgschema.TypeTable(typeNo)))
}

// objects writes the objects of a range the run staged that are new or changed, a type at a time, and their identifiers that changed.
func (r *diffRun) objects(ctx context.Context, tx *sql.Tx, lo, hi int64) error {
	types, err := r.typesOf(ctx, tx, "read the types of the staged objects", diffStagedTypesSQL, lo, hi)
	if err != nil {
		return err
	}
	for _, t := range types {
		if err := r.written(ctx, tx, "compare the staged objects", r.ofType(diffObjectsSQL, t), lo, hi, t); err != nil {
			return err
		}
	}
	return r.written(ctx, tx, "compare the identifiers of the staged objects", diffIdentsSQL, lo, hi)
}

// retire writes the objects of a range the run retires that the KG has open, a type at a time, and closes their identifiers and the links at them.
func (r *diffRun) retire(ctx context.Context, tx *sql.Tx, lo, hi int64) error {
	types, err := r.typesOf(ctx, tx, "read the types of the objects that retire", diffRetireTypesSQL, lo, hi)
	if err != nil {
		return err
	}
	for _, t := range types {
		if err := r.written(ctx, tx, "retire the objects", r.ofType(diffRetireSQL, t), lo, hi, t); err != nil {
			return err
		}
	}
	if err := r.written(ctx, tx, "close the identifiers of the objects that retire", diffRetireIdentsSQL, lo, hi); err != nil {
		return err
	}
	return r.written(ctx, tx, "close the links of the objects that retire", diffRetireLinksSQL, lo, hi)
}

// links writes the links of a range the run staged that are new or changed.
func (r *diffRun) links(ctx context.Context, tx *sql.Tx, lo, hi int64) error {
	return r.written(ctx, tx, "compare the staged links", diffLinksSQL, lo, hi)
}

// refLinks closes the links of the KG that the records of a range of the run made and that neither the run staged again nor stay, and writes again the ones that stay and
// name a record that does not make them any more.
func (r *diffRun) refLinks(ctx context.Context, tx *sql.Tx, lo, hi int64) error {
	if err := r.written(ctx, tx, "close the links the records of the run made", diffRefLinksSQL, lo, hi); err != nil {
		return err
	}
	return r.written(ctx, tx, "take the records that do not make a link any more out of its list", diffGoneRefsSQL, lo, hi)
}

// isoLinks closes the links of the KG of a range the isolation took out.
func (r *diffRun) isoLinks(ctx context.Context, tx *sql.Tx, lo, hi int64) error {
	return r.written(ctx, tx, "close the links the isolation took out", diffIsoLinksSQL, lo, hi)
}

// orphanLinks closes the links of a range of the KG that only the source of the run made and that no record stands under, as a KG that was
// restored to an earlier state has them: the run reads every record of the source, and none is left to keep them.
func (r *diffRun) orphanLinks(ctx context.Context, tx *sql.Tx, lo, hi int64) error {
	return r.written(ctx, tx, "close the links of the source that no record stands under", diffOrphanLinksSQL, lo, hi)
}

// keys writes the keys the run binds that the index of the KG does not have, a range of them at a time in the order of the index of
// calc_newkey. It is the last source: after its last range the plan comes.
func (r *diffRun) keys(ctx context.Context, tx *sql.Tx) error {
	cur := r.st.Key
	sig, err := hex.DecodeString(cur.Sig)
	if err != nil {
		return kernel.Wrap(kernel.CodeInternal, err, "read the place in the keys")
	}
	var end diffKeyCur
	var endSig []byte
	found, err := r.rangeEnd(ctx, tx, "find the end of the range of the keys", diffKeyEndSQL, []any{&end.TypeNo, &end.CtxNo, &endSig}, cur.TypeNo, cur.CtxNo, sig, r.st.Size-1)
	if err != nil {
		return err
	}
	last := !found
	args := []any{cur.TypeNo, cur.CtxNo, sig}
	if !last {
		args = append(args, end.TypeNo, end.CtxNo, endSig)
	}
	if err := r.written(ctx, tx, "compare the keys the run binds", diffKeysSQL(last), args...); err != nil {
		return err
	}
	if err := r.written(ctx, tx, "compare the lines that move to another object", diffMovedSQL(last), args...); err != nil {
		return err
	}
	if last {
		if err := r.written(ctx, tx, "compare the lines of the disputed keys", diffDisputedSQL()); err != nil {
			return err
		}
		if err := r.written(ctx, tx, "compare the keys no record gives", diffUnheldSQL()); err != nil {
			return err
		}
		if err := r.written(ctx, tx, "compare the lines the decisions took the children from", diffLeftSQL()); err != nil {
			return err
		}
		if err := r.events(ctx, tx); err != nil {
			return err
		}
		r.st.Phase = ingest.DiffPhasePlan
		return nil
	}
	end.Sig = hex.EncodeToString(endSig)
	r.st.Key = end
	return nil
}
