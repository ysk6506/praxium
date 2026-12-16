package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The record of the trial ingests (ADR-0245, migration 0031) and the schema each trial works in. A trial reads a source with a definition that is not
// stored and shows what a run would make of what it read. Its rows are kept in a schema of its own, trial_<number>, which no run and no KG shares: the
// tables of a KG (stage_*, calc_*, the raw records, the state of the source) are neither read nor written, so that nothing a trial does can reach a real
// run. The schema is made in the transaction that opens the trial and is dropped in the one that ends it; a schema that is still there after a trial
// ended or after a server was lost is dropped by SweepTrials.

// The stages of a trial: the two it works in and the three it ends in.
const (
	TrialReceiving = "receiving"
	TrialComputing = "computing"
	TrialSucceeded = "succeeded"
	TrialFailed    = "failed"
	TrialCanceled  = "canceled"
)

// TrialOver says whether a stage is one a trial ends in.
func TrialOver(stage string) bool {
	return stage == TrialSucceeded || stage == TrialFailed || stage == TrialCanceled
}

// TrialBusy is the refusal of a trial that would pass a limit of how many trials run at once: What is "source" (one trial of a source at a time) or
// "server" (trial_max_concurrent), and Limit is the number it is held to.
type TrialBusy struct {
	What  string
	Limit int
}

func (e *TrialBusy) Error() string {
	return "too many trials are open (" + e.What + ", at most " + strconv.Itoa(e.Limit) + ")"
}

// TrialWorkspaceError is a trial that could not get its schema, which is the case when the role of the server may not make one. State is the SQLSTATE of
// the refusal, which is all that is told of it.
type TrialWorkspaceError struct{ State string }

func (e *TrialWorkspaceError) Error() string {
	return "the schema of the trial could not be made (sqlstate " + e.State + ")"
}

// trialLock is the key of the advisory lock that makes the count of the open trials and the opening of a new one one step.
const trialLock = "praxium.trial_ingest"

// workspaceTable is the table of the rows a trial has read, in its schema.
const workspaceTable = "trial_row"

// TrialRow is one row of the record of trials. The documents are JSON the service of the trials writes and reads; this store does not look into them.
type TrialRow struct {
	No          int64
	KG, Source  string
	CreatedBy   string
	Owner       string
	Stage       string
	Read        string
	Candidate   json.RawMessage
	Limits      json.RawMessage
	Used        json.RawMessage
	Result      json.RawMessage
	CancelAsked bool
	StartedAt   time.Time
	// EndedAt is zero while the trial is not over.
	EndedAt   time.Time
	ExpiresAt time.Time
}

// TrialOpen is what a trial is opened with. MaxConcurrent is the most trials of the server that may be open (0 is no limit); one source has one at a time.
type TrialOpen struct {
	KG, Source, CreatedBy, Owner, Read string
	Candidate, Limits                  json.RawMessage
	Now                                time.Time
	Keep                               time.Duration
	MaxConcurrent                      int
}

// TrialFilter picks the trials a list gives, newest first. An empty CreatedBy is everyone's.
type TrialFilter struct {
	CreatedBy, Source, Stage string
	Before                   int64
	Limit                    int
}

// TrialSchema is the name of the schema a trial works in.
func TrialSchema(no int64) string { return "trial_" + strconv.FormatInt(no, 10) }

const trialColumns = "trial_no, kg_id, source_id, created_by, owner, stage, read_mode, candidate, limits, used, result, cancel_asked, started_at, ended_at, expires_at"

func scanTrial(row interface{ Scan(...any) error }) (TrialRow, error) {
	var t TrialRow
	var ended sql.NullTime
	err := row.Scan(&t.No, &t.KG, &t.Source, &t.CreatedBy, &t.Owner, &t.Stage, &t.Read, &t.Candidate, &t.Limits, &t.Used, &t.Result, &t.CancelAsked,
		&t.StartedAt, &ended, &t.ExpiresAt)
	if ended.Valid {
		t.EndedAt = ended.Time
	}
	return t, err
}

// OpenTrial records a trial and makes its schema, in one transaction: a trial the server may not give a schema to is not recorded. The limits are judged
// in the same step, so that two calls at once cannot both pass them.
func (s *Store) OpenTrial(ctx context.Context, o TrialOpen) (TrialRow, error) {
	var out TrialRow
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", trialLock); err != nil {
			return dbErr(err, "lock the trials")
		}
		if err := checkTrialRoom(ctx, tx, o); err != nil {
			return err
		}
		row := tx.QueryRowContext(ctx, "INSERT INTO trial_ingest (kg_id, source_id, created_by, owner, stage, read_mode, candidate, limits, started_at, expires_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING "+trialColumns,
			o.KG, o.Source, o.CreatedBy, o.Owner, TrialReceiving, o.Read, []byte(o.Candidate), []byte(o.Limits), o.Now, o.Now.Add(o.Keep))
		t, err := scanTrial(row)
		if err != nil {
			return dbErr(err, "record the trial")
		}
		out = t
		return makeWorkspace(ctx, tx, t.No)
	})
	return out, err
}

// checkTrialRoom refuses a trial when the source has one that is open or the server has as many as it may.
func checkTrialRoom(ctx context.Context, tx *sql.Tx, o TrialOpen) error {
	var perSource, all int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FILTER (WHERE kg_id = $1 AND source_id = $2), count(*) FROM trial_ingest WHERE ended_at IS NULL",
		o.KG, o.Source).Scan(&perSource, &all); err != nil {
		return dbErr(err, "count the open trials")
	}
	if perSource > 0 {
		return &TrialBusy{What: "source", Limit: 1}
	}
	if o.MaxConcurrent > 0 && all >= o.MaxConcurrent {
		return &TrialBusy{What: "server", Limit: o.MaxConcurrent}
	}
	return nil
}

// makeWorkspace makes the schema of a trial and the table of the rows it reads. A refusal of the database (the role may not make a schema) is the
// workspace being unavailable.
func makeWorkspace(ctx context.Context, tx *sql.Tx, no int64) error {
	schema := pgschema.QuoteIdent(TrialSchema(no))
	for _, stmt := range []string{
		"CREATE SCHEMA " + schema,
		"CREATE TABLE " + schema + "." + workspaceTable + " (dataset text COLLATE \"C\" NOT NULL, ord bigint NOT NULL, doc jsonb NOT NULL, PRIMARY KEY (dataset, ord))",
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			state, _, _, _ := pgconn.ServerError(err)
			return &TrialWorkspaceError{State: state}
		}
	}
	return nil
}

// PutTrialRows keeps the rows a trial read of a dataset, in the order they were read; from is the number the first of them has.
func (s *Store) PutTrialRows(ctx context.Context, no int64, dataset string, from int64, rows []json.RawMessage) error {
	if len(rows) == 0 {
		return nil
	}
	docs := make([]string, len(rows))
	ords := make([]int64, len(rows))
	for i, r := range rows {
		docs[i], ords[i] = string(r), from+int64(i)
	}
	q := "INSERT INTO " + pgschema.QuoteIdent(TrialSchema(no)) + "." + workspaceTable +
		" (dataset, ord, doc) SELECT $1, o, d::jsonb FROM unnest($2::bigint[], $3::text[]) AS u(o, d)"
	return s.tx(ctx, roleBulk, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, q, dataset, int64Array(ords), textArray(docs))
		return dbErr(err, "keep the rows of the trial")
	})
}

// TrialRows gives the rows a trial kept of a dataset, in the order they were read.
func (s *Store) TrialRows(ctx context.Context, no int64, dataset string) ([]json.RawMessage, error) {
	var out []json.RawMessage
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		out = out[:0]
		rows, err := tx.QueryContext(ctx, "SELECT doc FROM "+pgschema.QuoteIdent(TrialSchema(no))+"."+workspaceTable+" WHERE dataset = $1 ORDER BY ord", dataset)
		if err != nil {
			return dbErr(err, "read the rows of the trial")
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var doc []byte
			if err := rows.Scan(&doc); err != nil {
				return dbErr(err, "read the rows of the trial")
			}
			out = append(out, json.RawMessage(doc))
		}
		return dbErr(rows.Err(), "read the rows of the trial")
	})
	return out, err
}

// MoveTrial gives the stage a trial is in and what it has used so far. A trial that is over is not moved.
func (s *Store) MoveTrial(ctx context.Context, no int64, stage string, used json.RawMessage) error {
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE trial_ingest SET stage = $2, used = $3 WHERE trial_no = $1 AND ended_at IS NULL", no, stage, []byte(used))
		return dbErr(err, "move the trial")
	})
}

// EndTrial ends a trial in a stage that is over, keeps its result and drops its schema, in one transaction. It gives false for a trial that was over
// already, which it leaves as it is.
func (s *Store) EndTrial(ctx context.Context, no int64, stage string, used, result json.RawMessage, now time.Time) (bool, error) {
	var ended bool
	used, result = jsonOrEmpty(used), jsonOrEmpty(result)
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE trial_ingest SET stage = $2, used = $3, result = $4, ended_at = $5 WHERE trial_no = $1 AND ended_at IS NULL",
			no, stage, []byte(used), []byte(result), now)
		if err != nil {
			return dbErr(err, "end the trial")
		}
		n, _ := res.RowsAffected()
		ended = n > 0
		if _, err := tx.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+pgschema.QuoteIdent(TrialSchema(no))+" CASCADE"); err != nil {
			return dbErr(err, "drop the schema of the trial")
		}
		return nil
	})
	return ended, err
}

// jsonOrEmpty is an empty object for no document: the columns of a trial are never null.
func jsonOrEmpty(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage(`{}`)
	}
	return b
}

// AskTrialCancel keeps that a person asked to cancel a trial, so that the server that runs it sees it. It gives false for a trial that is over or is not there.
func (s *Store) AskTrialCancel(ctx context.Context, no int64) (bool, error) {
	var asked bool
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE trial_ingest SET cancel_asked = true WHERE trial_no = $1 AND ended_at IS NULL", no)
		if err != nil {
			return dbErr(err, "ask the trial to cancel")
		}
		n, _ := res.RowsAffected()
		asked = n > 0
		return nil
	})
	return asked, err
}

// ReadTrial reads one trial; kernel.CodeNotFound when there is none.
func (s *Store) ReadTrial(ctx context.Context, no int64) (TrialRow, error) {
	var t TrialRow
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		var err error
		t, err = scanTrial(tx.QueryRowContext(ctx, "SELECT "+trialColumns+" FROM trial_ingest WHERE trial_no = $1 AND expires_at > now()", no))
		if isNoRows(err) {
			return kernel.Errorf(kernel.CodeNotFound, "no trial %d", no)
		}
		return dbErr(err, "read the trial")
	})
	return t, err
}

// ListTrials lists the trials as the filter says, newest first.
func (s *Store) ListTrials(ctx context.Context, f TrialFilter) ([]TrialRow, error) {
	limit := f.Limit
	if limit < 1 || limit > 100 {
		limit = 100
	}
	var out []TrialRow
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		out = out[:0]
		rows, err := tx.QueryContext(ctx, "SELECT "+trialColumns+" FROM trial_ingest WHERE expires_at > now() AND ($1 = '' OR created_by = $1) AND ($2 = '' OR source_id = $2) "+
			"AND ($3 = '' OR stage = $3) AND ($4 = 0 OR trial_no < $4) ORDER BY trial_no DESC LIMIT $5", f.CreatedBy, f.Source, f.Stage, f.Before, limit)
		if err != nil {
			return dbErr(err, "list the trials")
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			t, err := scanTrial(rows)
			if err != nil {
				return dbErr(err, "list the trials")
			}
			out = append(out, t)
		}
		return dbErr(rows.Err(), "list the trials")
	})
	return out, err
}

// SweepTrials lets go of what a trial leaves behind: the rows whose time is up, the open trials of a server that is not running them (those of owner, which
// is this server starting again, when owner is not empty: they are ended as failed with the result given), and every trial schema that no open trial owns.
// It gives how many schemas it dropped.
func (s *Store) SweepTrials(ctx context.Context, now time.Time, owner string, lost json.RawMessage) (int, error) {
	var dropped int
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", trialLock); err != nil {
			return dbErr(err, "lock the trials")
		}
		if owner != "" {
			if _, err := tx.ExecContext(ctx, "UPDATE trial_ingest SET stage = 'failed', result = $3, ended_at = $2 WHERE ended_at IS NULL AND owner = $1", owner, now, []byte(lost)); err != nil {
				return dbErr(err, "end the trials of a server that stopped")
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM trial_ingest WHERE expires_at <= $1", now); err != nil {
			return dbErr(err, "let go of the trials whose time is up")
		}
		names, err := strayWorkspaces(ctx, tx)
		if err != nil {
			return err
		}
		for _, name := range names {
			if _, err := tx.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+pgschema.QuoteIdent(name)+" CASCADE"); err != nil {
				return dbErr(err, "drop a schema of a trial")
			}
		}
		dropped = len(names)
		return nil
	})
	return dropped, err
}

// strayWorkspaces are the trial schemas of no open trial.
func strayWorkspaces(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT n.nspname FROM pg_namespace n WHERE n.nspname ~ '^trial_[0-9]+$' AND NOT EXISTS ("+
		"SELECT 1 FROM trial_ingest t WHERE t.ended_at IS NULL AND 'trial_' || t.trial_no::text = n.nspname) ORDER BY 1")
	if err != nil {
		return nil, dbErr(err, "look for the schemas of trials")
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, dbErr(err, "look for the schemas of trials")
		}
		out = append(out, name)
	}
	return out, dbErr(rows.Err(), "look for the schemas of trials")
}

// TrialSchemas names the schemas of trials the database has now.
func (s *Store) TrialSchemas(ctx context.Context) ([]string, error) {
	var out []string
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT nspname FROM pg_namespace WHERE nspname ~ '^trial_[0-9]+$' ORDER BY 1")
		if err != nil {
			return dbErr(err, "look for the schemas of trials")
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return dbErr(err, "look for the schemas of trials")
			}
			out = append(out, name)
		}
		return dbErr(rows.Err(), "look for the schemas of trials")
	})
	return out, err
}

// int64Array writes numbers as a PostgreSQL array literal.
func int64Array(v []int64) string {
	parts := make([]string, len(v))
	for i, n := range v {
		parts[i] = strconv.FormatInt(n, 10)
	}
	return "{" + strings.Join(parts, ",") + "}"
}
