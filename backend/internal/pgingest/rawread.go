package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// fateText is the word of a fate number.
func fateText(f int16) string {
	switch f {
	case pgschema.FateUsed:
		return ingest.FateUsed
	case pgschema.FateProblem:
		return ingest.FateProblem
	case pgschema.FateFiltered:
		return ingest.FateFiltered
	}
	return ingest.FateUnused
}

// ReadRawRecords reads a page of the raw records of a dataset of a source of a KG, in the order of the keys (the collation "C", the bytes), from the key the
// query goes on after. A record whose cells were taken out has none (Cells nil). A source that is not put to the KG, or a dataset it does not have, gives an
// empty page that says it is not attached. The page reads its own rows and the count, when asked, the dataset's. Nothing is written.
func (s *Store) ReadRawRecords(ctx context.Context, kg graph.KGID, source string, q ingest.RawRecordQuery) (ingest.RawRecordPage, error) {
	if err := q.Validate(); err != nil {
		return ingest.RawRecordPage{}, err
	}
	out := ingest.RawRecordPage{Total: -1}
	err := s.read(ctx, func(tx *sql.Tx) error {
		kgNo, srcNo, ok, err := sourceNumbers(ctx, tx, kg, source)
		if err != nil || !ok {
			return err
		}
		var dsNo int64
		var rev int
		err = tx.QueryRowContext(ctx, "SELECT "+pgschema.ColDatasetNo+", "+pgschema.ColDeclRev+" FROM "+pgschema.TableSourceDataset+" WHERE "+pgschema.ColSrcNo+" = $1 AND "+
			pgschema.ColDatasetID+" = $2", srcNo, q.Dataset).Scan(&dsNo, &rev)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out.Attached = true
		table := pgschema.Qualified(pgschema.SchemaName(kgNo), pgschema.SourcePartition(pgschema.TableRawRecord, srcNo))
		if q.Count {
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+table+" WHERE "+pgschema.ColSrcNo+" = $1 AND "+pgschema.ColDatasetNo+" = $2", srcNo, dsNo).Scan(&out.Total); err != nil {
				return err
			}
		}
		records, err := readRawRows(ctx, tx, rawPlace{table: table, srcNo: srcNo, dsNo: dsNo, rev: rev}, q)
		if err != nil {
			return err
		}
		out.Records = records
		if len(out.Records) > q.Limit {
			out.Records = out.Records[:q.Limit]
			out.HasNext, out.Next = true, out.Records[q.Limit-1].Key
		}
		return nil
	})
	return out, dbErr(err, "read the raw records of a dataset")
}

// rawPlace is where the records of a dataset are: the partition of the source in the schema of the KG, the numbers of the source and the dataset, and the number of the declaration that is current.
type rawPlace struct {
	table       string
	srcNo, dsNo int64
	rev         int
}

// readRawRows reads the page of rows and one more, so that the caller knows whether another page follows. rev is the number of the declaration that is current.
func readRawRows(ctx context.Context, tx *sql.Tx, at rawPlace, q ingest.RawRecordQuery) ([]ingest.StoredRaw, error) {
	table := at.table
	args := []any{at.srcNo, at.dsNo, at.rev}
	after := ""
	if q.HasAfter {
		args = append(args, q.After)
		after = " AND " + pgschema.ColKey + " COLLATE \"C\" > $4"
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+pgschema.ColKey+", "+pgschema.ColFate+", "+pgschema.ColDeclRev+" = $3, array_to_json("+pgschema.ColFields+")::text FROM "+table+
		" WHERE "+pgschema.ColSrcNo+" = $1 AND "+pgschema.ColDatasetNo+" = $2"+after+" ORDER BY "+pgschema.ColKey+" COLLATE \"C\" LIMIT "+strconv.Itoa(q.Limit+1), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ingest.StoredRaw
	for rows.Next() {
		var key, text string
		var fate int16
		var current bool
		if err := rows.Scan(&key, &fate, &current, &text); err != nil {
			return nil, err
		}
		var cells []string
		if err := json.Unmarshal([]byte(text), &cells); err != nil {
			return nil, err
		}
		if len(cells) == 0 {
			cells = nil
		}
		out = append(out, ingest.StoredRaw{Key: key, Fate: fateText(fate), Current: current, Cells: cells})
	}
	return out, rows.Err()
}
