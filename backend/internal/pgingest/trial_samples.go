package pgingest

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// TrialSample is where a problem of a row of a trial is: the dataset, the kind of the problem, the column and the place of the row among the rows of the
// dataset the run took in (from 1). Never a value of the source.
type TrialSample struct {
	Dataset string `json:"dataset"`
	Feed    string `json:"feed"`
	Kind    string `json:"kind"`
	Field   string `json:"field"`
	Row     int    `json:"row"`
}

// TrialSamples gives the places of the first problems the rows of the source of a trial gave, from the tables of the computation of the trial (the run of a
// trial waits for its review there, so the problems are still in them).
func (s *Store) TrialSamples(ctx context.Context, src int64, limit int) ([]TrialSample, error) {
	sp := s.space(0)
	q := "SELECT d." + pgschema.ColDatasetID + ", p." + pgschema.ColKind + ", p." + pgschema.ColField + ", (SELECT count(*) FROM " + sp.Ref(pgschema.TableCalcRecord) + " x" +
		" WHERE x." + pgschema.ColSrcNo + " = r." + pgschema.ColSrcNo + " AND x." + pgschema.ColDatasetNo + " = r." + pgschema.ColDatasetNo +
		" AND (x." + pgschema.ColPage + ", x." + pgschema.ColRowNo + ") <= (r." + pgschema.ColPage + ", r." + pgschema.ColRowNo + "))" +
		" FROM " + sp.Ref(pgschema.TableCalcProblem) + " p JOIN " + sp.Ref(pgschema.TableCalcRecord) + " r ON r." + pgschema.ColRid + " = p." + pgschema.ColRid +
		" JOIN " + pgschema.TableSourceDataset + " d ON d." + pgschema.ColSrcNo + " = r." + pgschema.ColSrcNo + " AND d." + pgschema.ColDatasetNo + " = r." + pgschema.ColDatasetNo +
		" WHERE r." + pgschema.ColSrcNo + " = $1 ORDER BY d." + pgschema.ColDatasetID + ", r." + pgschema.ColPage + ", r." + pgschema.ColRowNo + ", p." + pgschema.ColKind + ", p." + pgschema.ColField +
		" LIMIT $2"
	out := []TrialSample{}
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, q, src, limit)
		if err != nil {
			return dbErr(err, "read the places of the problems of the trial")
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var t TrialSample
			if err := rows.Scan(&t.Dataset, &t.Kind, &t.Field, &t.Row); err != nil {
				return dbErr(err, "read the places of the problems of the trial")
			}
			out = append(out, t)
		}
		return dbErr(rows.Err(), "read the places of the problems of the trial")
	})
	return out, err
}
