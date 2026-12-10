package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The open runs of the streams, in the record of runs (migration 0028, ADR-0228): a run of events that succeeded is taken into the open run of its source,
// and the open run is closed into one run of the record.

var _ ingest.StreamRuns = (*Store)(nil)

const windowColumns = `w.window_no, w.kg_id, s.source_id, w.opened_at, w.last_at, w.chunks, w.loud, w.events, w.volatile_written, w.from_seq, w.to_seq,
	w.lag_max_ms, w.lag_sum_ms, w.set_no, w.set_hash, w.report`

const windowFrom = ` FROM stream_run w JOIN ` + pgschema.TableSourceState + ` s ON s.` + pgschema.ColSrcNo + ` = w.src_no`

func scanWindow(row scanner) (ingest.StreamWindow, error) {
	var (
		w                 ingest.StreamWindow
		kg                string
		opened, last      time.Time
		maxMs, sumMs      int64
		setHash, reportJS []byte
	)
	if err := row.Scan(&w.No, &kg, &w.Source, &opened, &last, &w.Chunks, &w.Loud, &w.Events, &w.VolatileWritten, &w.FromSeq, &w.ToSeq, &maxMs, &sumMs,
		&w.SetNo, &setHash, &reportJS); err != nil {
		return w, err
	}
	id, err := kernel.ParseID[graph.KGKind](kg)
	if err != nil {
		return w, kernel.Errorf(kernel.CodeInternal, "the open run %d names its KG in a way this unit did not write", w.No)
	}
	w.KG, w.Opened, w.Last = id, opened.UTC(), last.UTC()
	w.LagMax, w.LagSum = time.Duration(maxMs)*time.Millisecond, time.Duration(sumMs)*time.Millisecond
	if len(setHash) == len(w.SetHash) {
		copy(w.SetHash[:], setHash)
	}
	if err := json.Unmarshal(reportJS, &w.Report); err != nil {
		return w, kernel.Wrap(kernel.CodeInternal, err, "read the report of an open run")
	}
	return w, nil
}

// srcNoOf is the number of the source of the KG, and not found when it is not put there.
func srcNoOf(ctx context.Context, tx *sql.Tx, kg, source string) (int64, error) {
	var src int64
	err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColSrcNo+" FROM "+pgschema.TableSourceState+" WHERE "+pgschema.ColKGID+" = $1 AND "+pgschema.ColSourceID+" = $2", kg, source).Scan(&src)
	if isNoRows(err) {
		return 0, kernel.Errorf(kernel.CodeNotFound, "the source %q is not put to the KG %q", source, kg)
	}
	return src, dbErr(err, "find the source")
}

// FoldStreamChunk implements ingest.StreamRuns. The events of the run are marked applied here, before the run is removed (the foreign key would let them
// go back to the buffer), with the time the caller gives, which is the time the ids of the applied events are remembered from.
func (s *Store) FoldStreamChunk(ctx context.Context, c ingest.StreamChunk) (ingest.StreamWindow, error) {
	var out ingest.StreamWindow
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		src, err := foldedRunSource(ctx, tx, c.Run)
		if err != nil {
			return err
		}
		w, err := openWindowFor(ctx, tx, c, src)
		if err != nil {
			return err
		}
		w = w.Merge(c)
		if w.No, err = keepWindow(ctx, tx, c, src, w); err != nil {
			return err
		}
		if err := dropFoldedRun(ctx, tx, c); err != nil {
			return err
		}
		out = w
		return nil
	})
	return out, err
}

// foldedRunSource reads the source of a run that is taken into an open run, and refuses a run that is not a stream run that succeeded.
func foldedRunSource(ctx context.Context, tx *sql.Tx, run int64) (int64, error) {
	var src int64
	var stage, trigger string
	err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColSrcNo+", "+pgschema.ColStage+", "+pgschema.ColTrigger+" FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1 FOR UPDATE", run).
		Scan(&src, &stage, &trigger)
	switch {
	case isNoRows(err):
		return 0, kernel.Errorf(kernel.CodeNotFound, "no run %d", run)
	case err != nil:
		return 0, dbErr(err, "read the run to take in")
	case ingest.RunStage(stage) != ingest.RunSucceeded || trigger != ingest.TriggerStream:
		return 0, kernel.Errorf(ingest.CodeRunStage, "the run %d is a %s run that is %s: only a run of events that succeeded is taken into an open run", run, trigger, stage)
	}
	return src, nil
}

// openWindowFor reads the open run of the source (or starts one) with the definition set of the run that is taken in.
func openWindowFor(ctx context.Context, tx *sql.Tx, c ingest.StreamChunk, src int64) (ingest.StreamWindow, error) {
	w, err := scanWindow(tx.QueryRowContext(ctx, "SELECT "+windowColumns+windowFrom+" WHERE w.kg_id = $1 AND w.src_no = $2 FOR UPDATE OF w", c.KG.String(), src))
	if err != nil && !isNoRows(err) {
		return w, dbErr(err, "read the open run")
	}
	if isNoRows(err) {
		w = ingest.StreamWindow{KG: c.KG, Source: c.Source}
	}
	var setHash []byte
	err = tx.QueryRowContext(ctx, "SELECT "+pgschema.ColDefSetNo+", "+pgschema.ColDefSetHash+" FROM "+pgschema.TableSyncRunDefinitions+" WHERE "+pgschema.ColRunNo+" = $1", c.Run).
		Scan(&w.SetNo, &setHash)
	if err != nil && !isNoRows(err) {
		return w, dbErr(err, "read the definition set of the run")
	}
	if err == nil && len(setHash) == len(w.SetHash) {
		copy(w.SetHash[:], setHash)
	}
	return w, nil
}

// keepWindow writes the open run as it is after the chunk and gives its number.
func keepWindow(ctx context.Context, tx *sql.Tx, c ingest.StreamChunk, src int64, w ingest.StreamWindow) (int64, error) {
	report, err := json.Marshal(w.Report)
	if err != nil {
		return 0, kernel.Wrap(kernel.CodeInternal, err, "the report of an open run cannot be kept")
	}
	var hash any
	if w.SetHash != (kernel.Hash{}) {
		hash = w.SetHash[:]
	}
	var no int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO stream_run (kg_id, src_no, opened_at, last_at, chunks, loud, events, volatile_written, from_seq, to_seq, lag_max_ms, lag_sum_ms, set_no, set_hash, report)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15::jsonb)
		ON CONFLICT (kg_id, src_no) DO UPDATE SET opened_at = EXCLUDED.opened_at, last_at = EXCLUDED.last_at, chunks = EXCLUDED.chunks, loud = EXCLUDED.loud,
			events = EXCLUDED.events, volatile_written = EXCLUDED.volatile_written, from_seq = EXCLUDED.from_seq, to_seq = EXCLUDED.to_seq,
			lag_max_ms = EXCLUDED.lag_max_ms, lag_sum_ms = EXCLUDED.lag_sum_ms, set_no = EXCLUDED.set_no, set_hash = EXCLUDED.set_hash, report = EXCLUDED.report
		RETURNING window_no`, c.KG.String(), src, w.Opened, w.Last, w.Chunks, w.Loud, w.Events, w.VolatileWritten, w.FromSeq, w.ToSeq,
		w.LagMax.Milliseconds(), w.LagSum.Milliseconds(), w.SetNo, hash, string(report)).Scan(&no); err != nil {
		return 0, dbErr(err, "keep the open run")
	}
	return no, nil
}

// dropFoldedRun marks the events of the run applied, before the run is removed (the foreign key would let them go back to the buffer), and removes the run.
func dropFoldedRun(ctx context.Context, tx *sql.Tx, c ingest.StreamChunk) error {
	if _, err := tx.ExecContext(ctx, `UPDATE stream_event SET applied_at = $1, record = NULL WHERE run_no = $2 AND applied_at IS NULL`, c.At, c.Run); err != nil {
		return dbErr(err, "mark the events of the run applied")
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1", c.Run); err != nil {
		return dbErr(err, "remove the run that was taken in")
	}
	return nil
}

// StreamWindows implements ingest.StreamRuns.
func (s *Store) StreamWindows(ctx context.Context) ([]ingest.StreamWindow, error) {
	var out []ingest.StreamWindow
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT "+windowColumns+windowFrom+" ORDER BY w.opened_at, w.window_no")
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			w, err := scanWindow(rows)
			if err != nil {
				return err
			}
			out = append(out, w)
		}
		return rows.Err()
	})
	return out, dbErr(err, "list the open runs of the streams")
}

// CloseStreamWindow implements ingest.StreamRuns.
func (s *Store) CloseStreamWindow(ctx context.Context, kg graph.KGID, source string, at time.Time) (ingest.StreamClosed, error) {
	var out ingest.StreamClosed
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		src, err := srcNoOf(ctx, tx, kg.String(), source)
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		w, err := scanWindow(tx.QueryRowContext(ctx, "SELECT "+windowColumns+windowFrom+" WHERE w.kg_id = $1 AND w.src_no = $2 FOR UPDATE OF w", kg.String(), src))
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return dbErr(err, "read the open run")
		}
		out.Window = w
		if w.Loud > 0 {
			if out.Run, err = insertStreamRun(ctx, tx, src, w, at); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM stream_run WHERE window_no = $1", w.No)
		return dbErr(err, "let go of the open run")
	})
	return out, err
}

// insertStreamRun makes the open run a run of the record: succeeded, of the kind and the trigger stream, with the reports of the chunks added up under "stream"
// in its counts, which a reader of the run gives as its report (ingest.RunTotals.Window).
func insertStreamRun(ctx context.Context, tx *sql.Tx, src int64, w ingest.StreamWindow, at time.Time) (int64, error) {
	counts, err := json.Marshal(map[string]any{"stream": streamCounts{Chunks: w.Chunks, Loud: w.Loud, Events: w.Events, VolatileWritten: w.VolatileWritten,
		FromSeq: w.FromSeq, ToSeq: w.ToSeq, LagMaxMs: w.LagMax.Milliseconds(), Report: &w.Report}})
	if err != nil {
		return 0, kernel.Wrap(kernel.CodeInternal, err, "the counts of a run of a stream cannot be kept")
	}
	var hash any
	if w.SetHash != (kernel.Hash{}) {
		hash = w.SetHash[:]
	}
	var no int64
	err = tx.QueryRowContext(ctx, "INSERT INTO "+pgschema.TableSyncRun+" ("+pgschema.ColKGID+", "+pgschema.ColSrcNo+", "+pgschema.ColKind+", "+pgschema.ColTrigger+", "+
		pgschema.ColApplyMode+", "+pgschema.ColStage+", "+pgschema.ColCounts+", "+pgschema.ColDefSetHash+", "+pgschema.ColStartedAt+", "+pgschema.ColUpdatedAt+", "+
		pgschema.ColEndedAt+") VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9, $10, $10) RETURNING "+pgschema.ColRunNo,
		w.KG.String(), src, ingest.RunKindStream, ingest.TriggerStream, ingest.ApplyAutomatic, string(ingest.RunSucceeded), string(counts), hash, w.Opened, at).Scan(&no)
	if err != nil {
		return 0, dbErr(err, "make the open run a run")
	}
	if w.SetHash != (kernel.Hash{}) {
		if _, err := tx.ExecContext(ctx, "INSERT INTO "+pgschema.TableSyncRunDefinitions+" ("+pgschema.ColRunNo+", "+pgschema.ColDefSetNo+", "+pgschema.ColDefSetHash+") VALUES ($1, $2, $3)",
			no, w.SetNo, w.SetHash[:]); err != nil {
			return 0, dbErr(err, "keep the definition set of the run")
		}
	}
	return no, pruneRuns(ctx, tx, src)
}

// streamCounts is what a run that is a closed open run of a stream counts under "stream".
type streamCounts struct {
	Chunks          int               `json:"chunks"`
	Loud            int               `json:"loud"`
	Events          int               `json:"events"`
	VolatileWritten int               `json:"volatile_written"`
	FromSeq         int64             `json:"from_seq,omitempty"`
	ToSeq           int64             `json:"to_seq,omitempty"`
	LagMaxMs        int64             `json:"lag_max_ms"`
	Report          *ingest.RunReport `json:"report"`
}
