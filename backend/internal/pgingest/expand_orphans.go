package pgingest

import (
	"context"
	"database/sql"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The objects no record stands under (TD-0020). The computation of everything reads every open record of the sources of the run, so an object that
// only one of those sources made, that no reference of a record (of the KG, or of the run) is bound to, and that a feed that retires made, has
// nobody left to hold it: it is what a KG that was restored to an earlier state has of the objects its records forgot. The other rules judge the
// objects the records of the run are bound to (calc_object); this one adds these to it as candidates for retirement, a type at a time, because the
// sources of an object are in the table of its type. An object of another source, of several, or of none (put by another way) is left as it is,
// as is every object of a run that is not the computation of everything.

// expOrphansTypesSQL is the types that have an object open.
const expOrphansTypesSQL = "SELECT DISTINCT type_no FROM {obj} WHERE retired_seq IS NULL ORDER BY type_no"

// expOrphansSQL adds the objects of a type ({T}) that no record stands under to the objects the run retires. The retirement mark is what expRetirable
// says (the object is in object_retire: a feed that retires made it once), and no candidate is made when the identification left pairs unsettled.
var expOrphansSQL = "INSERT INTO {objrun} (obj_no, why) SELECT t.obj_no, " + whyRetire + " FROM {T} t JOIN {obj} o ON o.obj_no = t.obj_no WHERE {canretire} AND o.retired_seq IS NULL" +
	" AND " + expOnlyOfSources("t") +
	" AND NOT EXISTS (SELECT 1 FROM {rref} s WHERE s.target_no = t.obj_no AND s.role = " + roleIdent + " AND s.state = " + stateFound + ")" +
	" AND NOT EXISTS (SELECT 1 FROM {cref} b WHERE b.target_no = t.obj_no AND b.role = " + roleIdent + " AND b.state = " + stateFound + ")" +
	" AND EXISTS (SELECT 1 FROM {retire} p WHERE p.obj_no = t.obj_no) ON CONFLICT DO NOTHING"

// expOnlyOfSources is the condition that every reference of the row r (the id of the source, then the dataset and the key of the record) is of
// one source of the run, the row has one, and no record that stands now (one of the run that is not closed) is one of them: an object whose record is
// still read is not one the record forgot, and a reference that was lost for it is the identification's to give back.
func expOnlyOfSources(r string) string {
	closed := expNum(pgschema.CalcWhyClosed)
	return "EXISTS (SELECT 1 FROM " + pgschema.TableSourceState + " s WHERE s." + pgschema.ColSrcNo + " = ANY({sources}) AND jsonb_array_length(" + r + ".source_refs) > 0 AND NOT EXISTS (" +
		"SELECT 1 FROM jsonb_array_elements_text(" + r + ".source_refs) e WHERE left(e, length(s." + pgschema.ColSourceID + ") + 1) <> s." + pgschema.ColSourceID + " || '/'" +
		" OR EXISTS (SELECT 1 FROM {rec} c JOIN {ds} d ON d.dataset_no = c.dataset_no WHERE c.src_no = s." + pgschema.ColSrcNo + " AND c.why <> " + closed +
		" AND e = s." + pgschema.ColSourceID + " || '/' || d.dataset_id || '/' || replace(c.key, chr(31), '|'))))"
}

// orphanObjects is the unit of the rule: one pass over the types, in the one transaction (a type is one statement), and then the next rule.
func (e *expRun) orphanObjects(ctx context.Context, tx *sql.Tx) error {
	if !e.skipped(ruleOrphans) {
		types, err := e.types(ctx, tx)
		if err != nil {
			return err
		}
		for _, t := range types {
			n, err := e.exec(ctx, tx, "the objects of the source that no record stands under", e.ofType(expOrphansSQL, t))
			if err != nil {
				return err
			}
			e.st.Counts.OrphanObjects += n
		}
	}
	return e.enter(ctx, tx, ruleOrphans)
}

// ofType is a statement of the rows of a type, which reads the table of the type.
func (e *expRun) ofType(query string, typeNo int) string {
	return strings.ReplaceAll(query, "{T}", pgschema.TableRef(e.kgNo, pgschema.TypeTable(typeNo)))
}

func (e *expRun) types(ctx context.Context, tx *sql.Tx) ([]int, error) {
	q := e.q(expOrphansTypesSQL)
	e.saw(tx, "the types that have an object", q)
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return nil, dbErr(err, "read the types that have an object")
	}
	defer func() { _ = rows.Close() }()
	var out []int
	for rows.Next() {
		var t int
		if err := rows.Scan(&t); err != nil {
			return nil, dbErr(err, "read the types that have an object")
		}
		out = append(out, t)
	}
	return out, dbErr(rows.Err(), "read the types that have an object")
}
