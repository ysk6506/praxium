package pgingest

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// MaskRawRecords takes the content out of raw records of a source of a KG (REQ-238): the cells of a record are left out of the record and
// what stays is its key (its place), its hash (so that a run that reads the same row finds the same input) and its fate. A record whose
// cells are gone has an empty list of cells, which no record that was read has, since every record has a cell for each declared column.
// The keys are written as a person writes them, with | between the parts of a key of several columns. It says how many records were
// masked; a record that is not there, or was masked, is not counted. The caller says why and who, in the audit log.
func (s *Store) MaskRawRecords(ctx context.Context, kg graph.KGID, source, dataset string, keys []string) (int64, error) {
	if source == "" || dataset == "" || len(keys) == 0 {
		return 0, kernel.Errorf(kernel.CodeInvalidValue, "masking names a source, a dataset and some keys")
	}
	raw := make([]string, len(keys))
	for i, k := range keys {
		raw[i] = ingest.KeyFromText(k)
	}
	var masked int64
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		kgNo, err := kgNoOf(ctx, tx, kg)
		if err != nil {
			return err
		}
		var srcNo, datasetNo int64
		err = tx.QueryRowContext(ctx, "SELECT s."+pgschema.ColSrcNo+", d."+pgschema.ColDatasetNo+" FROM "+pgschema.TableSourceState+" s JOIN "+pgschema.TableSourceDataset+
			" d ON d."+pgschema.ColSrcNo+" = s."+pgschema.ColSrcNo+" WHERE s."+pgschema.ColKGID+" = $1 AND s."+pgschema.ColSourceID+" = $2 AND d."+pgschema.ColDatasetID+" = $3",
			kg.String(), source, dataset).Scan(&srcNo, &datasetNo)
		if isNoRows(err) {
			return kernel.Errorf(kernel.CodeNotFound, "the KG has no dataset %q of the source %q", dataset, source)
		}
		if err != nil {
			return dbErr(err, "find the dataset")
		}
		table := pgschema.Qualified(pgschema.SchemaName(kgNo), pgschema.TableRawRecord)
		res, err := tx.ExecContext(ctx, "UPDATE "+table+" SET "+pgschema.ColFields+" = '{}' WHERE "+pgschema.ColSrcNo+" = $1 AND "+pgschema.ColDatasetNo+" = $2 AND "+
			pgschema.ColKey+" = ANY($3::text[]) AND cardinality("+pgschema.ColFields+") > 0", srcNo, datasetNo, textArray(raw))
		if err != nil {
			return dbErr(err, "take the content out of the raw records")
		}
		masked, err = res.RowsAffected()
		return err
	})
	return masked, err
}
