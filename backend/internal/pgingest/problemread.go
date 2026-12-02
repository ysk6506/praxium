package pgingest

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// RecordProblem is a problem a record of a source has (record_problem, ADR-0128): the dataset, the natural key of the record, the field
// and the kind of the problem, and why. Unlike the report of a run, it holds a value of the source (the key, and what the reason says);
// the command line shows it to the person who ran the source, as the ingestion always did (ADR-0139).
type RecordProblem struct {
	Dataset string
	Key     string
	Field   string
	Kind    string
	Reason  string
}

// MaxSourceProblems is the most problems SourceProblems gives at once.
const MaxSourceProblems = 1000

// SourceProblems gives the problems the records of a source of a KG have now, the first limit of them in the order of the dataset, the
// key, the field, the kind and the reason, and how many there are in all. The cleaning of a run replaces the problems of the records it
// computed and keeps the others (ADR-0128 decision 7), so after a run they are the problems of the source as the KG stands. A source
// that is not put to the KG has none.
func (s *Store) SourceProblems(ctx context.Context, kg graph.KGID, source string, limit int) ([]RecordProblem, int, error) {
	if limit < 0 || limit > MaxSourceProblems {
		return nil, 0, kernel.Errorf(kernel.CodeInvalidValue, "the problems of a source are read at most %d at once", MaxSourceProblems)
	}
	var out []RecordProblem
	total := 0
	err := s.read(ctx, func(tx *sql.Tx) error {
		kgNo, srcNo, ok, err := sourceNumbers(ctx, tx, kg, source)
		if err != nil || !ok {
			return err
		}
		table := pgschema.Qualified(pgschema.SchemaName(kgNo), pgschema.TableRecordProblem)
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+table+" WHERE "+pgschema.ColSrcNo+" = $1", srcNo).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT d."+pgschema.ColDatasetID+", p."+pgschema.ColKey+", p."+pgschema.ColField+", p."+pgschema.ColKind+", p."+pgschema.ColReason+
			" FROM "+table+" p JOIN "+pgschema.TableSourceDataset+" d ON d."+pgschema.ColDatasetNo+" = p."+pgschema.ColDatasetNo+
			" WHERE p."+pgschema.ColSrcNo+" = $1 ORDER BY 1, 2, 3, 4, 5 LIMIT $2", srcNo, limit)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var p RecordProblem
			if err := rows.Scan(&p.Dataset, &p.Key, &p.Field, &p.Kind, &p.Reason); err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, total, dbErr(err, "read the problems of the source")
}

// sourceNumbers is the number of the KG and of the source in it; ok is false when the source is not put to the KG.
func sourceNumbers(ctx context.Context, tx *sql.Tx, kg graph.KGID, source string) (kgNo, srcNo int64, ok bool, err error) {
	err = tx.QueryRowContext(ctx, "SELECT c."+catalogKGNo+", s."+pgschema.ColSrcNo+" FROM "+catalogTable+" c JOIN "+pgschema.TableSourceState+
		" s ON s."+pgschema.ColKGID+" = c."+catalogKGID+" WHERE c."+catalogKGID+" = $1 AND s."+pgschema.ColSourceID+" = $2", kg.String(), source).Scan(&kgNo, &srcNo)
	if isNoRows(err) {
		return 0, 0, false, nil
	}
	return kgNo, srcNo, err == nil, err
}
