package pgingest

import (
	"context"
	"database/sql"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

var _ ingest.RecordsUnder = (*Store)(nil)

// recordsUnderSQL are the objects asked for with the lines that stand under each: the references of the identity that are solved, with the cells of the raw record (NULL when
// they were kept under another declaration than the dataset has now). It is the half of the lines of a run that does not depend on the run (rcpKept).
var recordsUnderSQL = "SELECT t.ref, s.src_no, s.dataset_no, d.dataset_id, s.key, " +
	"CASE WHEN w.decl_rev = d.decl_rev THEN w.fields END, w.opened_seq, s.def_no " +
	"FROM {obj} t JOIN {rref} s ON s.target_no = t.obj_no AND s.role = {IDENT} AND s.state = {FOUND} " +
	"JOIN {raw} w ON w.src_no = s.src_no AND w.dataset_no = s.dataset_no AND w.key = s.key " +
	"JOIN {ds} d ON d.dataset_no = s.dataset_no WHERE t.ref = ANY($1::text[]) ORDER BY t.ref, s.src_no, s.dataset_no, s.key, s.def_no"

// objectsAskedSQL are the objects asked for, with what the computation needs of each besides its lines.
const objectsAskedSQL = "SELECT t.ref, t.type_no, t.name, COALESCE(t.first_key::text, ''), EXISTS (SELECT 1 FROM {retire} p WHERE p.obj_no = t.obj_no) FROM {obj} t WHERE t.ref = ANY($1::text[])"

// RecordsUnder reads the records that stand under the objects (ingest.RecordsUnder), in one read-only transaction. An object the KG does not have gives no line and is not in the
// answer.
func (s *Store) RecordsUnder(ctx context.Context, kg graph.KGID, objects []string) (ingest.ObjectRecords, error) {
	out := ingest.ObjectRecords{Objects: map[string]ingest.StoredObject{}}
	if len(objects) == 0 {
		return out, nil
	}
	err := s.read(ctx, func(tx *sql.Tx) error {
		var no int64
		err := tx.QueryRowContext(ctx, "SELECT "+catalogKGNo+" FROM "+catalogTable+" WHERE "+catalogKGID+" = $1", kg.String()).Scan(&no)
		if isNoRows(err) {
			return kernel.Errorf(graph.CodeKGNotFound, "KG %q is not there", kg.String())
		}
		if err != nil {
			return dbErr(err, "read the number of the KG")
		}
		sp := s.space(no)
		replacer := strings.NewReplacer("{obj}", sp.Ref(pgschema.TableObject), "{retire}", sp.Ref(pgschema.TableObjectRetire), "{rref}", sp.Ref(pgschema.TableRecordRef), "{raw}", sp.Ref(pgschema.TableRawRecord), "{ds}", pgschema.TableSourceDataset,
			"{IDENT}", roleIdent, "{FOUND}", stateFound)
		if err := readObjectsAsked(ctx, tx, replacer.Replace(objectsAskedSQL), objects, out.Objects); err != nil {
			return err
		}
		out.Lines, err = readLinesUnder(ctx, tx, replacer.Replace(recordsUnderSQL), objects)
		return err
	})
	return out, err
}

// readObjectsAsked reads what the computation needs of the objects asked for besides their lines.
func readObjectsAsked(ctx context.Context, tx *sql.Tx, query string, objects []string, into map[string]ingest.StoredObject) error {
	rows, err := tx.QueryContext(ctx, query, textArray(objects))
	if err != nil {
		return dbErr(err, "read the objects whose records are read")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ref, name, first string
		var typeNo int
		var retirable bool
		if err := rows.Scan(&ref, &typeNo, &name, &first, &retirable); err != nil {
			return dbErr(err, "read an object whose records are read")
		}
		into[ref] = ingest.StoredObject{TypeNo: typeNo, Name: name, FirstKey: []byte(first), Retirable: retirable}
	}
	return dbErr(rows.Err(), "read the objects whose records are read")
}

// readLinesUnder reads the records that stand under the objects, as the lines a computation makes values from.
func readLinesUnder(ctx context.Context, tx *sql.Tx, query string, objects []string) ([]ingest.StoredLine, error) {
	rows, err := tx.QueryContext(ctx, query, textArray(objects))
	if err != nil {
		return nil, dbErr(err, "read the records that stand under objects")
	}
	defer func() { _ = rows.Close() }()
	var out []ingest.StoredLine
	for rows.Next() {
		var ref string
		var ln ingest.RecomputeLine
		var cells sql.NullString
		if err := rows.Scan(&ref, &ln.SrcNo, &ln.DatasetNo, &ln.Dataset, &ln.Key, &cells, &ln.OpenedSeq, &ln.Feed); err != nil {
			return nil, dbErr(err, "read a record that stands under an object")
		}
		ln.Why = -1
		if cells.Valid {
			if ln.Fields, err = parseTextArray(cells.String); err != nil {
				return nil, err
			}
		}
		out = append(out, ingest.StoredLine{Under: ref, Line: ln})
	}
	return out, dbErr(rows.Err(), "read the records that stand under objects")
}
