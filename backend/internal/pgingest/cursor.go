package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The cursors of the incremental datasets (REQ-124, ADR-0189). source_dataset keeps, for each dataset, the cursor the last run that was
// applied left (cursor) and when the dataset was last read whole (captured_at). A run reads them when its receiving begins, decides for
// each incremental dataset whether to read it whole or after its cursor (ingest.PlanRead), and keeps what it read in its counts. The
// cursor moves only when the run succeeds, in the transaction that ends it, so a run that is canceled, discarded or failed leaves the cursor
// where it was and the next run reads the same rows again.

// loadCursors reads the cursor and the time of the last whole read of every dataset of the source.
func loadCursors(ctx context.Context, tx *sql.Tx, sink *Sink) error {
	sink.cursors = map[string]ingest.CursorState{}
	rows, err := tx.QueryContext(ctx, "SELECT "+pgschema.ColDatasetID+", COALESCE("+pgschema.ColCursor+", ''), "+pgschema.ColCapturedAt+" FROM "+
		pgschema.TableSourceDataset+" WHERE "+pgschema.ColSrcNo+" = $1", sink.srcNo)
	if err != nil {
		return dbErr(err, "read the cursors of the datasets")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, cursor string
		var at sql.NullTime
		if err := rows.Scan(&id, &cursor, &at); err != nil {
			return dbErr(err, "read the cursors of the datasets")
		}
		st := ingest.CursorState{Cursor: cursor}
		if at.Valid {
			st.FullAt = at.Time
		}
		sink.cursors[id] = st
	}
	return dbErr(rows.Err(), "read the cursors of the datasets")
}

// readsOf decides how each incremental dataset of the plan is read this time.
func (sink *Sink) readsOf(in ingest.Intake) map[string]ingest.ReadPlan {
	var now time.Time
	if in.Clock != nil {
		now = in.Clock.Now()
	}
	out := map[string]ingest.ReadPlan{}
	for _, ds := range in.Plan.Source.Datasets {
		if ds.IsIncremental() {
			out[ds.ID] = ingest.PlanRead(*ds.Incremental, sink.cursors[ds.ID], now, sink.whole)
		}
	}
	return out
}

// promoteCursors moves the cursors of the datasets the run read to what it saw, and the time of the last whole read of the datasets it read
// whole to the time of the run. It is the end of a run that succeeded, in the transaction that ends it. A dataset whose read did not reach its
// end whole has no CursorOut, so its cursor stays; a whole read that was not complete does not count as one.
func promoteCursors(ctx context.Context, tx *sql.Tx, lease ingest.RunLease) error {
	var text []byte
	var srcNo int64
	err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColSrcNo+", "+pgschema.ColCounts+" FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1", lease.No).Scan(&srcNo, &text)
	if err != nil {
		return dbErr(err, "read the counts of the run")
	}
	var counts struct {
		Run struct {
			At string `json:"at"`
		} `json:"run"`
		Receive struct {
			Datasets []datasetCount `json:"datasets"`
		} `json:"receive"`
	}
	if err := json.Unmarshal(text, &counts); err != nil {
		return kernel.Wrap(kernel.CodeInternal, err, "read the counts of the run")
	}
	var at any
	if counts.Run.At != "" {
		t, err := parseRunTime(counts.Run.At)
		if err != nil {
			return err
		}
		at = t
	}
	for _, d := range counts.Receive.Datasets {
		if d.DeclHash != "" {
			// the fingerprint of the declaration a dataset has none of is kept now that the run is applied (declare.go)
			if _, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSourceDataset+" SET "+pgschema.ColDeclHash+" = decode($3, 'hex') WHERE "+pgschema.ColSrcNo+" = $1 AND "+
				pgschema.ColDatasetID+" = $2 AND COALESCE(octet_length("+pgschema.ColDeclHash+"), 0) = 0", srcNo, d.Dataset, d.DeclHash); err != nil {
				return dbErr(err, "keep the declaration of a dataset")
			}
		}
		if d.Read == "" {
			continue
		}
		whole := d.Read == ingest.ReadFull && d.Coverage == ingest.CoverageComplete
		_, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSourceDataset+" SET "+pgschema.ColCursor+" = COALESCE(NULLIF($3, ''), "+pgschema.ColCursor+"), "+
			pgschema.ColCapturedAt+" = CASE WHEN $4 THEN COALESCE($5::timestamptz, now()) ELSE "+pgschema.ColCapturedAt+" END WHERE "+pgschema.ColSrcNo+" = $1 AND "+
			pgschema.ColDatasetID+" = $2", srcNo, d.Dataset, d.CursorOut, whole, at)
		if err != nil {
			return dbErr(err, "move the cursor of a dataset")
		}
	}
	return nil
}
