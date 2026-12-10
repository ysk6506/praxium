package pgingest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The buffer of the events of a stream, in the record of runs (migration 0027, ADR-0227, ADR-0212): an event is written here before its sender is
// answered, a run takes its rows over in the transaction that keeps its input, and the rows of a run that is over are settled by what the run came to.

var _ ingest.StreamBuffer = (*Store)(nil)

// errStreamFull makes the transaction of a push that does not fit roll back, so that nothing of it is kept.
var errStreamFull = errors.New("pgingest: the stream buffer is full")

// StreamInputKind is the kind of the input a run of events keeps in sync_run_input.
const StreamInputKind = "stream"

// AddStream implements ingest.StreamBuffer. The events are written in one statement, in the order they are given, and an event whose id the source
// has already (waiting or applied inside the window) is passed over; when the buffer then holds more than a limit the transaction is rolled back and
// nothing is kept.
func (s *Store) AddStream(ctx context.Context, kg, source string, events []ingest.ChangeEvent, now time.Time, lim ingest.StreamLimits) (ingest.StreamAdd, error) {
	var out ingest.StreamAdd
	if len(events) == 0 {
		return out, nil
	}
	given, err := streamRows(events, now)
	if err != nil {
		return out, err
	}
	err = s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO stream_event (kg_ref, source_id, event_id, dataset_id, record, observed_at, received_at)
			SELECT $1, $2, u.id, u.ds, u.rec, u.obs, $3 FROM jsonb_to_recordset($4::jsonb) AS u(id text, ds text, rec jsonb, obs timestamptz, n int)
			ORDER BY u.n ON CONFLICT (kg_ref, source_id, event_id) DO NOTHING`, kg, source, now, given)
		if err != nil {
			return dbErr(err, "keep the events of the stream")
		}
		n, _ := res.RowsAffected()
		out.Accepted, out.Duplicate = int(n), len(events)-int(n)
		if out.Accepted == 0 {
			return nil
		}
		out.Which, err = overStreamLimit(ctx, tx, kg, source, lim)
		if err == nil && out.Which != "" {
			err = errStreamFull
		}
		return err
	})
	if errors.Is(err, errStreamFull) {
		return ingest.StreamAdd{Full: true, Which: out.Which}, nil
	}
	if err != nil {
		return ingest.StreamAdd{}, err
	}
	return out, nil
}

// streamRows is the events as one JSON array the insert reads: the order they are given in, and the observed time or, without one, the time of the receipt.
func streamRows(events []ingest.ChangeEvent, now time.Time) (string, error) {
	type row struct {
		ID  string          `json:"id"`
		DS  string          `json:"ds"`
		Rec json.RawMessage `json:"rec"`
		Obs time.Time       `json:"obs"`
		N   int             `json:"n"`
	}
	rows := make([]row, len(events))
	for i, e := range events {
		raw, err := json.Marshal(e.Record)
		if err != nil {
			return "", kernel.Wrap(kernel.CodeInvalidValue, err, "the record of an event cannot be kept")
		}
		rows[i] = row{ID: e.ID, DS: e.Dataset, Rec: raw, Obs: e.Observed, N: i}
		if rows[i].Obs.IsZero() {
			rows[i].Obs = now
		}
	}
	given, err := json.Marshal(rows)
	if err != nil {
		return "", kernel.Wrap(kernel.CodeInvalidValue, err, "the events cannot be kept")
	}
	return string(given), nil
}

// overStreamLimit says which limit the events waiting for a run are over ("source", "total"), or "" when they are over none.
func overStreamLimit(ctx context.Context, tx *sql.Tx, kg, source string, lim ingest.StreamLimits) (string, error) {
	var total, mine int
	err := tx.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE kg_ref = $1 AND source_id = $2) FROM stream_event WHERE applied_at IS NULL`, kg, source).Scan(&total, &mine)
	if err != nil {
		return "", dbErr(err, "count the events of the stream")
	}
	switch {
	case lim.PerSource > 0 && mine > lim.PerSource:
		return "source", nil
	case lim.Total > 0 && total > lim.Total:
		return "total", nil
	}
	return "", nil
}

// decodeEvent reads the record of a row as the sender gave it: numbers stay numbers of their own text.
func decodeEvent(id, dataset string, raw []byte, observed time.Time) (ingest.ChangeEvent, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var rec map[string]any
	if err := dec.Decode(&rec); err != nil {
		return ingest.ChangeEvent{}, kernel.Wrap(kernel.CodeInternal, err, "the record of an event kept is not an object")
	}
	return ingest.ChangeEvent{ID: id, Dataset: dataset, Record: rec, Observed: observed.UTC()}, nil
}

const streamColumns = `seq, event_id, dataset_id, record, observed_at, received_at`

func scanStored(rows *sql.Rows) ([]ingest.StreamStored, error) {
	var out []ingest.StreamStored
	for rows.Next() {
		var st ingest.StreamStored
		var id, ds string
		var raw []byte
		var obs time.Time
		if err := rows.Scan(&st.Seq, &id, &ds, &raw, &obs, &st.Received); err != nil {
			return nil, err
		}
		ev, err := decodeEvent(id, ds, raw, obs)
		if err != nil {
			return nil, err
		}
		st.Event, st.Received = ev, st.Received.UTC()
		out = append(out, st)
	}
	return out, rows.Err()
}

// NextStream implements ingest.StreamBuffer.
func (s *Store) NextStream(ctx context.Context, kg, source string, limit int) ([]ingest.StreamStored, error) {
	var out []ingest.StreamStored
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+streamColumns+` FROM stream_event WHERE kg_ref = $1 AND source_id = $2 AND applied_at IS NULL AND run_no IS NULL
			ORDER BY seq LIMIT $3`, kg, source, limit)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		out, err = scanStored(rows)
		return err
	})
	return out, dbErr(err, "read the events of the stream")
}

// KeepStreamRun implements ingest.StreamBuffer.
func (s *Store) KeepStreamRun(ctx context.Context, no int64, seqs []int64) error {
	seqJSON, err := json.Marshal(seqs)
	if err != nil {
		return kernel.Wrap(kernel.CodeInternal, err, "the events of the run cannot be named")
	}
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE stream_event SET run_no = $1 WHERE seq IN (SELECT jsonb_array_elements_text($2::jsonb)::bigint) AND run_no IS NULL AND applied_at IS NULL`, no, string(seqJSON))
		if err != nil {
			return dbErr(err, "give the events to the run")
		}
		if n, _ := res.RowsAffected(); int(n) != len(seqs) {
			return kernel.Errorf(kernel.CodeConflict, "%d of the %d events of the run are not there any more", len(seqs)-int(n), len(seqs))
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO sync_run_input (run_no, kind, payload) VALUES ($1, $2, $3) ON CONFLICT (run_no) DO UPDATE SET kind = $2, payload = $3`,
			no, StreamInputKind, []byte("{}"))
		return dbErr(err, "keep the input of the run of events")
	})
}

// ReadStreamRun implements ingest.StreamBuffer.
func (s *Store) ReadStreamRun(ctx context.Context, no int64) ([]ingest.ChangeEvent, error) {
	var out []ingest.ChangeEvent
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+streamColumns+` FROM stream_event WHERE run_no = $1 AND applied_at IS NULL ORDER BY seq`, no)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		stored, err := scanStored(rows)
		for _, st := range stored {
			out = append(out, st.Event)
		}
		return err
	})
	if err == nil && len(out) == 0 {
		return nil, kernel.Errorf(kernel.CodeNotFound, "the run %d has no events kept", no)
	}
	return out, dbErr(err, "read the events of the run")
}

// DueStreams implements ingest.StreamBuffer.
func (s *Store) DueStreams(ctx context.Context) ([]ingest.StreamDue, error) {
	var out []ingest.StreamDue
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT kg_ref, source_id, count(*), min(received_at) FROM stream_event WHERE applied_at IS NULL AND run_no IS NULL
			GROUP BY kg_ref, source_id ORDER BY min(received_at), kg_ref, source_id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var d ingest.StreamDue
			if err := rows.Scan(&d.KG, &d.Source, &d.Waiting, &d.Oldest); err != nil {
				return err
			}
			d.Oldest = d.Oldest.UTC()
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, dbErr(err, "look for the events of the streams that wait")
}

// WaitingStream implements ingest.StreamBuffer.
func (s *Store) WaitingStream(ctx context.Context, kg, source string) (int, error) {
	var n int
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM stream_event WHERE kg_ref = $1 AND source_id = $2 AND applied_at IS NULL AND run_no IS NULL`, kg, source).Scan(&n)
	})
	return n, dbErr(err, "count the events of the stream that wait")
}

// SettleStreams implements ingest.StreamBuffer. The runs that succeeded keep the id of their events for the window and let the record go; a run
// that failed gives its events back (until they have been tried MaxAttempts times, then they are dropped); one that was canceled or discarded
// drops them, so that the sender may send them again.
func (s *Store) SettleStreams(ctx context.Context, now time.Time, o ingest.StreamSettle) (ingest.StreamSettled, error) {
	var out ingest.StreamSettled
	max := o.MaxAttempts
	if max <= 0 {
		max = 5
	}
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		count := func(what, q string, args ...any) (int, error) {
			res, err := tx.ExecContext(ctx, q, args...)
			if err != nil {
				return 0, dbErr(err, what)
			}
			n, _ := res.RowsAffected()
			return int(n), nil
		}
		var err error
		if out.Applied, err = count("settle the events of the runs that succeeded", `UPDATE stream_event e SET applied_at = $1, record = NULL FROM sync_run r
			WHERE e.run_no = r.run_no AND e.applied_at IS NULL AND r.stage = 'succeeded'`, now); err != nil {
			return err
		}
		if out.Returned, err = count("give back the events of the runs that failed", `UPDATE stream_event e SET run_no = NULL, attempts = e.attempts + 1 FROM sync_run r
			WHERE e.run_no = r.run_no AND e.applied_at IS NULL AND r.stage = 'failed' AND e.attempts + 1 < $1`, max); err != nil {
			return err
		}
		if out.Dropped, err = count("drop the events of the runs that did not apply them", `DELETE FROM stream_event e USING sync_run r
			WHERE e.run_no = r.run_no AND e.applied_at IS NULL AND (r.stage IN ('canceled', 'discarded') OR r.stage = 'failed')`); err != nil {
			return err
		}
		out.Forgotten, err = count("forget the ids of the events that were applied", `DELETE FROM stream_event WHERE applied_at IS NOT NULL AND applied_at < $1`, now.Add(-o.Window))
		return err
	})
	return out, err
}

// StreamRunLag implements ingest.StreamBuffer.
func (s *Store) StreamRunLag(ctx context.Context, no int64, end time.Time) (ingest.StreamLag, error) {
	var lag ingest.StreamLag
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		var maxS, meanS sql.NullFloat64
		err := tx.QueryRowContext(ctx, `SELECT count(*), max(extract(epoch FROM ($2::timestamptz - received_at))), avg(extract(epoch FROM ($2::timestamptz - received_at)))
			FROM stream_event WHERE run_no = $1`, no, end).Scan(&lag.Events, &maxS, &meanS)
		lag.Max = time.Duration(maxS.Float64 * float64(time.Second))
		lag.Mean = time.Duration(meanS.Float64 * float64(time.Second))
		return err
	})
	return lag, dbErr(err, "read how long the events of a run waited")
}
