package pgingest

import (
	"context"
	"database/sql"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// Signal marks that a source changed: the signal of a receiving webhook (ADR-0107). It sets the time of the first signal that has not been taken, and where it came from (ref),
// on every row of the source (the source may be put to more than one KG), and only where the time is empty, so a signal that comes again writes nothing and the ref is the
// first one's. A source that is put to no KG has no row and nothing to mark.
//
// It does not open a run: the service of the runs reads the mark (PendingSignals) and starts the run (ADR-0256 decision 3).
func (s *Store) Signal(ctx context.Context, sourceID, ref string) error {
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSourceState+" SET "+pgschema.ColSignalPending+" = now(), "+pgschema.ColSignalRef+" = NULLIF($2, '') WHERE "+
			pgschema.ColSourceID+" = $1 AND "+pgschema.ColSignalPending+" IS NULL", sourceID, ref); err != nil {
			return dbErr(err, "mark the signal of the source")
		}
		return nil
	})
}

// PendingSignals gives the marks of a source ("" for every source), the oldest first.
func (s *Store) PendingSignals(ctx context.Context, sourceID string) ([]ingest.PendingSignal, error) {
	var out []ingest.PendingSignal
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT "+pgschema.ColKGID+", "+pgschema.ColSourceID+", "+pgschema.ColSignalPending+", coalesce("+pgschema.ColSignalRef+", '') FROM "+
			pgschema.TableSourceState+" WHERE "+pgschema.ColSignalPending+" IS NOT NULL AND ($1 = '' OR "+pgschema.ColSourceID+" = $1) ORDER BY "+pgschema.ColSignalPending+", "+
			pgschema.ColSrcNo, sourceID)
		if err != nil {
			return dbErr(err, "read the marks of the signals")
		}
		defer rows.Close()
		for rows.Next() {
			var kg string
			var p ingest.PendingSignal
			var since time.Time
			if err := rows.Scan(&kg, &p.Source, &since, &p.Ref); err != nil {
				return dbErr(err, "read a mark of a signal")
			}
			id, err := kernel.ParseID[graph.KGKind](kg)
			if err != nil {
				return kernel.Errorf(kernel.CodeInternal, "the record of a source names its KG in a way this unit did not write")
			}
			p.KG, p.Since = id, since.UTC()
			out = append(out, p)
		}
		return dbErr(rows.Err(), "read the marks of the signals")
	})
	return out, err
}

// TakeSignal clears the mark of the source in the KG (and where it came from) and gives them; false when there was none (another server took it first).
func (s *Store) TakeSignal(ctx context.Context, kg graph.KGID, sourceID string) (ingest.PendingSignal, bool, error) {
	out := ingest.PendingSignal{KG: kg, Source: sourceID}
	taken := false
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		var since time.Time
		err := tx.QueryRowContext(ctx, "WITH old AS (SELECT "+pgschema.ColSrcNo+", "+pgschema.ColSignalPending+" AS since, coalesce("+pgschema.ColSignalRef+", '') AS ref FROM "+
			pgschema.TableSourceState+" WHERE "+pgschema.ColKGID+" = $1 AND "+pgschema.ColSourceID+" = $2 AND "+pgschema.ColSignalPending+" IS NOT NULL FOR UPDATE) "+
			"UPDATE "+pgschema.TableSourceState+" s SET "+pgschema.ColSignalPending+" = NULL, "+pgschema.ColSignalRef+" = NULL FROM old WHERE s."+pgschema.ColSrcNo+" = old."+pgschema.ColSrcNo+
			" RETURNING old.since, old.ref", kg.String(), sourceID).Scan(&since, &out.Ref)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return dbErr(err, "take the mark of the signal")
		}
		out.Since, taken = since.UTC(), true
		return nil
	})
	return out, taken, err
}

// PutSignalBack puts a mark that was taken back, with its time and where it came from, where there is none now (a signal that came in the meantime is the mark then).
func (s *Store) PutSignalBack(ctx context.Context, p ingest.PendingSignal) error {
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSourceState+" SET "+pgschema.ColSignalPending+" = $3, "+pgschema.ColSignalRef+" = NULLIF($4, '') WHERE "+
			pgschema.ColKGID+" = $1 AND "+pgschema.ColSourceID+" = $2 AND "+pgschema.ColSignalPending+" IS NULL", p.KG.String(), p.Source, p.Since, p.Ref)
		return dbErr(err, "put the mark of the signal back")
	})
}

// NoteSignalRefusal keeps why the run of the signal of the source in the KG was refused (nil for none: a run started) and says whether it is another cause than the one kept
// (another code), so that a cause that comes again is told once.
func (s *Store) NoteSignalRefusal(ctx context.Context, kg graph.KGID, sourceID string, r *ingest.SignalRefusal) (bool, error) {
	changed := false
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		var code, reason any
		var at any
		if r != nil {
			code, reason, at = r.Code, ingest.CleanCause(r.Reason), r.At
		}
		var old sql.NullString
		err := tx.QueryRowContext(ctx, "WITH old AS (SELECT "+pgschema.ColSrcNo+", "+pgschema.ColSignalRefusedCode+" AS code FROM "+pgschema.TableSourceState+" WHERE "+pgschema.ColKGID+" = $1 AND "+
			pgschema.ColSourceID+" = $2 FOR UPDATE) UPDATE "+pgschema.TableSourceState+" s SET "+pgschema.ColSignalRefusedCode+" = $3, "+pgschema.ColSignalRefusedReason+" = $4, "+
			pgschema.ColSignalRefusedAt+" = $5 FROM old WHERE s."+pgschema.ColSrcNo+" = old."+pgschema.ColSrcNo+" RETURNING old.code", kg.String(), sourceID, code, reason, at).Scan(&old)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return dbErr(err, "keep the cause that refused the run of a signal")
		}
		changed = r != nil && (!old.Valid || old.String != r.Code)
		return nil
	})
	return changed, err
}

// SignalStates gives what the record keeps of the signals of a source in each KG that has it.
func (s *Store) SignalStates(ctx context.Context, sourceID string) ([]ingest.SignalState, error) {
	var out []ingest.SignalState
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT "+pgschema.ColKGID+", "+pgschema.ColSignalPending+", coalesce("+pgschema.ColSignalRef+", ''), coalesce("+pgschema.ColSignalRefusedCode+", ''), coalesce("+
			pgschema.ColSignalRefusedReason+", ''), "+pgschema.ColSignalRefusedAt+" FROM "+pgschema.TableSourceState+" WHERE "+pgschema.ColSourceID+" = $1 ORDER BY "+
			pgschema.ColSignalPending+" NULLS LAST, "+pgschema.ColSrcNo, sourceID)
		if err != nil {
			return dbErr(err, "read the signals of the source")
		}
		defer rows.Close()
		for rows.Next() {
			var kg, code, reason string
			var since, at sql.NullTime
			var st ingest.SignalState
			if err := rows.Scan(&kg, &since, &st.Ref, &code, &reason, &at); err != nil {
				return dbErr(err, "read the signals of a source")
			}
			id, err := kernel.ParseID[graph.KGKind](kg)
			if err != nil {
				return kernel.Errorf(kernel.CodeInternal, "the record of a source names its KG in a way this unit did not write")
			}
			st.KG, st.Pending, st.Since = id, since.Valid, since.Time.UTC()
			if code != "" {
				st.Refused = &ingest.SignalRefusal{Code: code, Reason: reason, At: at.Time.UTC()}
			}
			out = append(out, st)
		}
		return dbErr(rows.Err(), "read the signals of a source")
	})
	return out, err
}
