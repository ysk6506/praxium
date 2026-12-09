package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// StoredRecords reads the records a KG keeps for a dataset of a source: at most limit of them, the natural key and the cells of each, in the order of the
// key (REQ-219, ADR-0195). When the KG keeps more, the records are a sample: those whose key has a given remainder of its hash, so the same limit gives
// the same records, and Total says how many there are. It is one read in a read-only transaction; it reads no source and writes nothing. A source or a
// dataset the KG does not have gives no record and Total 0.
func (s *Store) StoredRecords(ctx context.Context, kg graph.KGID, source, dataset string, limit int) (ingest.StoredRecords, error) {
	var out ingest.StoredRecords
	if limit < 1 {
		return out, kernel.Errorf(kernel.CodeInvalidValue, "the records of a dataset are read at least one at a time")
	}
	err := s.read(ctx, func(tx *sql.Tx) error {
		kgNo, srcNo, ok, err := sourceNumbers(ctx, tx, kg, source)
		if err != nil || !ok {
			return err
		}
		var dsNo int64
		err = tx.QueryRowContext(ctx, "SELECT "+pgschema.ColDatasetNo+" FROM "+pgschema.TableSourceDataset+" WHERE "+pgschema.ColSrcNo+" = $1 AND dataset_id = $2",
			srcNo, dataset).Scan(&dsNo)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		table := pgschema.Qualified(pgschema.SchemaName(kgNo), pgschema.SourcePartition(pgschema.TableRawRecord, srcNo))
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+table+" WHERE "+pgschema.ColSrcNo+" = $1 AND "+pgschema.ColDatasetNo+" = $2", srcNo, dsNo).
			Scan(&out.Total); err != nil {
			return err
		}
		every := (out.Total + int64(limit) - 1) / int64(limit)
		out.Sampled = every > 1
		where := ""
		if out.Sampled {
			where = " AND abs(hashtextextended(" + pgschema.ColKey + ", 0)) % " + strconv.FormatInt(every, 10) + " = 0"
		}
		rows, err := tx.QueryContext(ctx, "SELECT "+pgschema.ColKey+", array_to_json("+pgschema.ColFields+")::text FROM "+table+" WHERE "+pgschema.ColSrcNo+" = $1 AND "+
			pgschema.ColDatasetNo+" = $2"+where+" ORDER BY "+pgschema.ColKey+" COLLATE \"C\" LIMIT "+strconv.Itoa(limit), srcNo, dsNo)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var key, text string
			var cells []string
			if err := rows.Scan(&key, &text); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(text), &cells); err != nil {
				return err
			}
			out.Keys, out.Cells = append(out.Keys, key), append(out.Cells, cells)
		}
		return rows.Err()
	})
	return out, dbErr(err, "read the records of a dataset")
}
