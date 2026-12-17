package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// What the service of the runs (core.ingestsvc, ADR-0134) asks of the record of runs besides the runner's ports: a run opened with what the
// person asked of it, the cancel a person asks for (kept so that every server sees it), the runs a server takes over when it starts, the
// runs as a reader sees them (no owner, no lease), and the sources of a KG.

// OpenRunAsked opens a run as OpenRun does and keeps, in the same transaction, the safeguards the person accepted.
func (s *Store) OpenRunAsked(ctx context.Context, open ingest.RunOpen, accept []string) (ingest.RunLease, error) {
	if err := open.Validate(); err != nil {
		return ingest.RunLease{}, err
	}
	out := ingest.RunLease{Attempt: 1, Owner: open.Owner, Term: open.Term}
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		if err := openIn(ctx, tx, open, &out); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO "+pgschema.TableSyncRunRequest+" ("+pgschema.ColRunNo+", "+pgschema.ColAccept+") VALUES ($1, $2::text[])",
			out.No, textArray(sortedSet(accept)))
		return dbErr(err, "keep what the run was asked")
	})
	return out, err
}

// KeepRunSet keeps the definition set a run reads by now, under its lease (ADR-0162): a run that is taken over reads by the set the server
// that took it holds (ADR-0156), so the moves of the definitions of its KG see it as a run of that set and not of the set it was opened
// with. A lease that is lost or a run that is over changes nothing and says why.
func (s *Store) KeepRunSet(ctx context.Context, l ingest.RunLease, no int64, set kernel.Hash) error {
	if no < 0 || set == (kernel.Hash{}) {
		return kernel.Errorf(kernel.CodeInvalidValue, "a run keeps a definition set with a number of at least 0 and its effective hash")
	}
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "INSERT INTO "+pgschema.TableSyncRunDefinitions+" ("+strings.Join(pgschema.SyncRunDefinitionsColumns(), ", ")+
			") SELECT "+pgschema.ColRunNo+", $3, $4 FROM "+pgschema.TableSyncRun+" WHERE "+guard()+" ON CONFLICT ("+pgschema.ColRunNo+") DO UPDATE SET "+
			pgschema.ColDefSetNo+" = EXCLUDED."+pgschema.ColDefSetNo+", "+pgschema.ColDefSetHash+" = EXCLUDED."+pgschema.ColDefSetHash, l.No, l.Attempt, no, set[:])
		if err != nil {
			return dbErr(err, "keep the definition set of the run")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return miss(ctx, tx, l)
		}
		return nil
	})
}

// sortedSet is the values sorted, each once.
func sortedSet(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return slices.Compact(out)
}

// AskCancel keeps that a person asked to cancel the run, at the time the database says, once: a second ask keeps the first time. A run
// that is not there is not found, and one that is over is CodeRunStage. The run's row is not locked: a step of the computation holds it for as long as
// its statements run (minutes, on a large KG), and a cancel that waited for it would fail with a lock timeout instead of being kept. The ask goes to its own table
// (sync_run_request), and the runner reads it between its steps and when the service closes the context of the run that is driven.
func (s *Store) AskCancel(ctx context.Context, no int64) error {
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		var stage string
		err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColStage+" FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1", no).Scan(&stage)
		switch {
		case isNoRows(err):
			return kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
		case err != nil:
			return dbErr(err, "read the run")
		case ingest.RunStage(stage).Over():
			return kernel.Errorf(ingest.CodeRunStage, "the run %d is over (%s)", no, stage)
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO "+pgschema.TableSyncRunRequest+" ("+pgschema.ColRunNo+", "+pgschema.ColCancelAsked+") VALUES ($1, now()) ON CONFLICT ("+
			pgschema.ColRunNo+") DO UPDATE SET "+pgschema.ColCancelAsked+" = COALESCE("+pgschema.TableSyncRunRequest+"."+pgschema.ColCancelAsked+", now())", no)
		return dbErr(err, "keep the cancel of the run")
	})
}

// CancelAsked says whether a person asked to cancel the run. A run that is not there is not found.
func (s *Store) CancelAsked(ctx context.Context, no int64) (bool, error) {
	var asked bool
	err := s.read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT q."+pgschema.ColCancelAsked+" IS NOT NULL FROM "+pgschema.TableSyncRun+" r LEFT JOIN "+pgschema.TableSyncRunRequest+
			" q ON q."+pgschema.ColRunNo+" = r."+pgschema.ColRunNo+" WHERE r."+pgschema.ColRunNo+" = $1", no).Scan(&asked)
	})
	if isNoRows(err) {
		return false, kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
	}
	return asked, dbErr(err, "read whether the run is to be canceled")
}

// RunsToTakeOver lists, by number, the runs that are not over and that the owner may take over now (AcquireRun's rule): its own, and
// those whose lease ran out by the clock of the database or that no one holds.
func (s *Store) RunsToTakeOver(ctx context.Context, owner string) ([]int64, error) {
	var out []int64
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT "+pgschema.ColRunNo+" FROM "+pgschema.TableSyncRun+" WHERE "+notOver()+" AND ("+pgschema.ColOwner+" = $1 OR "+
			pgschema.ColLeaseUntil+" IS NULL OR "+pgschema.ColLeaseUntil+" < now()) ORDER BY "+pgschema.ColRunNo, owner)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var no int64
			if err := rows.Scan(&no); err != nil {
				return err
			}
			out = append(out, no)
		}
		return rows.Err()
	})
	return out, dbErr(err, "list the runs to take over")
}

// read runs fn in a reading transaction on the write pool, so that what a call wrote a moment ago is seen.
func (s *Store) read(ctx context.Context, fn func(*sql.Tx) error) error {
	if s.ledger == "" {
		return s.pool.TxOn(ctx, pgconn.WritePool, pgconn.RoleAPIRead, true, fn)
	}
	// a trial reads the record of runs it has a copy of, as the role that made the schema (see tx)
	return s.tx(ctx, roleApplier, fn)
}

// runColumns are what a reader is given of a run, from the run r, its source s and what was asked of it q.
var runColumns = strings.Join([]string{"r." + pgschema.ColRunNo, "r." + pgschema.ColKGID, "s." + pgschema.ColSourceID, "r." + pgschema.ColKind,
	"r." + pgschema.ColTrigger, "r." + pgschema.ColApplyMode, "r." + pgschema.ColStage, "r." + pgschema.ColStartedAt, "r." + pgschema.ColUpdatedAt,
	"r." + pgschema.ColEndedAt, "r." + pgschema.ColEndClass, "r." + pgschema.ColEndCode, "r." + pgschema.ColEndReason,
	"COALESCE(array_to_json(q." + pgschema.ColAccept + ")::text, '[]')", "q." + pgschema.ColCancelAsked, "r." + pgschema.ColCounts,
	"COALESCE(d." + pgschema.ColDefSetNo + ", 0)", "d." + pgschema.ColDefSetHash}, ", ")

// runFrom is the run with its source, what was asked of it and the definition set it took (ADR-0156).
var runFrom = " FROM " + pgschema.TableSyncRun + " r JOIN " + pgschema.TableSourceState + " s ON s." + pgschema.ColSrcNo + " = r." + pgschema.ColSrcNo +
	" LEFT JOIN " + pgschema.TableSyncRunRequest + " q ON q." + pgschema.ColRunNo + " = r." + pgschema.ColRunNo +
	" LEFT JOIN " + pgschema.TableSyncRunDefinitions + " d ON d." + pgschema.ColRunNo + " = r." + pgschema.ColRunNo

// ReadRun reads a run as a reader sees it. A run that is not there is not found.
func (s *Store) ReadRun(ctx context.Context, no int64) (ingest.RunRecord, error) {
	var out ingest.RunRecord
	err := s.read(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = scanRun(tx.QueryRowContext(ctx, "SELECT "+runColumns+runFrom+" WHERE r."+pgschema.ColRunNo+" = $1", no))
		return err
	})
	if isNoRows(err) {
		return out, kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
	}
	return out, dbErr(err, "read the run")
}

// ListRuns lists the runs the filter picks, newest first, one page.
func (s *Store) ListRuns(ctx context.Context, f ingest.RunFilter) ([]ingest.RunRecord, error) {
	kg := ""
	if !f.KG.IsZero() {
		kg = f.KG.String()
	}
	stages := make([]string, 0, len(f.Stages))
	for _, st := range f.Stages {
		stages = append(stages, string(st))
	}
	out := []ingest.RunRecord{}
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT "+runColumns+runFrom+" WHERE ($1 = '' OR r."+pgschema.ColKGID+" = $1) AND ($2 = '' OR s."+pgschema.ColSourceID+
			" = $2) AND (cardinality($3::text[]) = 0 OR r."+pgschema.ColStage+" = ANY($3::text[])) AND ($4::bigint = 0 OR r."+pgschema.ColRunNo+" < $4) ORDER BY r."+
			pgschema.ColRunNo+" DESC LIMIT $5", kg, f.Source, textArray(stages), f.Before, f.PageLimit())
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			r, err := scanRun(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, dbErr(err, "list the runs")
}

// scanner is a row of a query or one of many.
type scanner interface{ Scan(dest ...any) error }

// scanRun reads the columns of runColumns.
func scanRun(row scanner) (ingest.RunRecord, error) {
	var (
		out                     ingest.RunRecord
		kgID, stage, accept     string
		ended, canceled         sql.NullTime
		class, code, reason     sql.NullString
		counts, setHash         []byte
		started, updated        time.Time
		kind, trigger, applyMod string
	)
	if err := row.Scan(&out.No, &kgID, &out.Source, &kind, &trigger, &applyMod, &stage, &started, &updated, &ended, &class, &code, &reason, &accept,
		&canceled, &counts, &out.SetNo, &setHash); err != nil {
		return out, err
	}
	if setHash != nil {
		if len(setHash) != len(out.SetHash) {
			return out, kernel.Errorf(kernel.CodeInternal, "the record of the run %d keeps a definition set this unit did not write", out.No)
		}
		copy(out.SetHash[:], setHash)
	}
	id, err := kernel.ParseID[graph.KGKind](kgID)
	if err != nil {
		return out, kernel.Errorf(kernel.CodeInternal, "the record of the run %d names its KG in a way this unit did not write", out.No)
	}
	out.KG, out.Kind, out.Trigger, out.ApplyMode, out.Stage = id, kind, trigger, applyMod, ingest.RunStage(stage)
	out.StartedAt, out.UpdatedAt, out.EndedAt, out.CancelAskedAt = started.UTC(), updated.UTC(), utcOrZero(ended), utcOrZero(canceled)
	out.EndClass, out.EndCode, out.EndReason = ingest.EndClass(class.String), code.String, reason.String
	if err := json.Unmarshal([]byte(accept), &out.Accept); err != nil {
		return out, kernel.Wrap(kernel.CodeInternal, err, "read what the run was asked")
	}
	out.Totals, err = totalsOf(counts)
	out.EndCause = out.Totals.EndCause
	return out, err
}

func utcOrZero(t sql.NullTime) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time.UTC()
}

// PutSource puts a source to a KG as AttachSource does and gives the number it has there.
func (s *Store) PutSource(ctx context.Context, kg graph.KGID, source string, datasets []string) (int64, error) {
	ref, err := s.AttachSource(ctx, kg, source, datasets)
	return ref.SrcNo, err
}

// AppliedSources gives the id of every source of the KG that a run of has been applied to it: the cleaning of a run that succeeded writes the definition
// set the source applied last, and a source has none before its first apply (ADR-0130). A source that was put to the KG by a start that then failed, was
// refused or is still on its first run is not one (REQ-478, ADR-0218).
func (s *Store) AppliedSources(ctx context.Context, kg graph.KGID) (map[string]bool, error) {
	out := map[string]bool{}
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT "+pgschema.ColSourceID+" FROM "+pgschema.TableSourceState+" WHERE "+pgschema.ColKGID+" = $1 AND applied_definition_set IS NOT NULL",
			kg.String())
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out[id] = true
		}
		return rows.Err()
	})
	return out, dbErr(err, "read the sources of the KG that were applied")
}

// SourcesOf gives the number of every source put to the KG, by its id.
func (s *Store) SourcesOf(ctx context.Context, kg graph.KGID) (map[string]int64, error) {
	out := map[string]int64{}
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT "+pgschema.ColSourceID+", "+pgschema.ColSrcNo+" FROM "+pgschema.TableSourceState+" WHERE "+pgschema.ColKGID+" = $1",
			kg.String())
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			var no int64
			if err := rows.Scan(&id, &no); err != nil {
				return err
			}
			out[id] = no
		}
		return rows.Err()
	})
	return out, dbErr(err, "read the sources of the KG")
}
