package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The records of the administration of the KGs (migration 0036 of adapter.pgconn, ADR-0254): the jobs that move a KG to the hash key of the installation and the
// requests to delete a KG. They are kept here, beside the record of runs, in the database the KGs are in.

// Rekey job states.
const (
	RekeyRunning   = "running"
	RekeySucceeded = "succeeded"
	RekeyFailed    = "failed"
	RekeyCanceled  = "canceled"
)

// RekeyJob is one move of a KG to the hash key of the installation.
type RekeyJob struct {
	No          int64
	KG          graph.KGID
	State       string
	Owner       string
	RequestedBy string
	RequestedAt time.Time
	// EndedAt and CancelAskedAt are zero while the job runs and while no cancel was asked.
	EndedAt       time.Time
	CancelAskedAt time.Time
	Objects       int64
	Links         int64
	SealedVersion int64
	// Already says the KG had the key of the installation, so nothing was moved.
	Already   bool
	ErrorCode string
	ErrorText string
}

// RekeyEnd is how a job ended.
type RekeyEnd struct {
	State         string
	Objects       int64
	Links         int64
	SealedVersion int64
	Already       bool
	ErrorCode     string
	// ErrorText is taken out of the shapes of a secret before it is written.
	ErrorText string
}

const rekeyColumns = `job_no, kg_id, state, owner, requested_by, requested_at, ended_at, cancel_asked_at, objects, links, sealed_version, already, error_code, error_text`

func scanRekey(row interface{ Scan(...any) error }) (RekeyJob, error) {
	var (
		j             RekeyJob
		kg            string
		ended, cancel sql.NullTime
	)
	if err := row.Scan(&j.No, &kg, &j.State, &j.Owner, &j.RequestedBy, &j.RequestedAt, &ended, &cancel, &j.Objects, &j.Links, &j.SealedVersion, &j.Already, &j.ErrorCode, &j.ErrorText); err != nil {
		return RekeyJob{}, err
	}
	id, err := kernel.ParseID[graph.KGKind](kg)
	if err != nil {
		return RekeyJob{}, err
	}
	j.KG, j.RequestedAt, j.EndedAt, j.CancelAskedAt = id, j.RequestedAt.UTC(), ended.Time.UTC(), cancel.Time.UTC()
	if !ended.Valid {
		j.EndedAt = time.Time{}
	}
	if !cancel.Valid {
		j.CancelAskedAt = time.Time{}
	}
	return j, nil
}

// OpenRekeyJob writes a job in the state running. A KG that has a job running is a conflict, which the unique index of the table says even when two servers ask at once.
func (s *Store) OpenRekeyJob(ctx context.Context, kg graph.KGID, owner, by string, now time.Time) (RekeyJob, error) {
	var out RekeyJob
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		if _, err := kgNoOf(ctx, tx, kg); err != nil {
			return err
		}
		var open bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM kg_rekey_job WHERE kg_id = $1 AND state = 'running')`, kg.String()).Scan(&open); err != nil {
			return dbErr(err, "look for a running job")
		}
		if open {
			return kernel.Errorf(kernel.CodeConflict, "KG %s has a hash key move that is running", kg)
		}
		row := tx.QueryRowContext(ctx, `INSERT INTO kg_rekey_job (job_no, kg_id, state, owner, requested_by, requested_at) VALUES (nextval('kg_rekey_job_no'), $1, 'running', $2, $3, $4)
			RETURNING `+rekeyColumns, kg.String(), owner, by, now.UTC())
		j, err := scanRekey(row)
		out = j
		return dbErr(err, "write the job")
	})
	return out, err
}

// ReadRekeyJob reads a job of a KG; a job of another KG or none is not found.
func (s *Store) ReadRekeyJob(ctx context.Context, kg graph.KGID, no int64) (RekeyJob, error) {
	var out RekeyJob
	err := s.read(ctx, func(tx *sql.Tx) error {
		j, err := scanRekey(tx.QueryRowContext(ctx, `SELECT `+rekeyColumns+` FROM kg_rekey_job WHERE job_no = $1 AND kg_id = $2`, no, kg.String()))
		if isNoRows(err) {
			return kernel.Errorf(kernel.CodeNotFound, "no hash key move %d of the KG", no)
		}
		out = j
		return err
	})
	return out, dbErr(err, "read the job")
}

// ListRekeyJobs lists the jobs of a KG, newest first, those before the number given (0: from the newest) and at most limit.
func (s *Store) ListRekeyJobs(ctx context.Context, kg graph.KGID, before int64, limit int) ([]RekeyJob, error) {
	var out []RekeyJob
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+rekeyColumns+` FROM kg_rekey_job WHERE kg_id = $1 AND ($2 = 0 OR job_no < $2) ORDER BY job_no DESC LIMIT $3`, kg.String(), before, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			j, err := scanRekey(rows)
			if err != nil {
				return err
			}
			out = append(out, j)
		}
		return rows.Err()
	})
	return out, dbErr(err, "list the jobs")
}

// AskRekeyCancel marks that a cancel was asked of a job that runs and says whether it was: a job that is over is left as it is. The server that holds the job sees the
// mark at its next look (RekeyCancelAsked).
func (s *Store) AskRekeyCancel(ctx context.Context, kg graph.KGID, no int64, now time.Time) (bool, error) {
	var asked bool
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE kg_rekey_job SET cancel_asked_at = COALESCE(cancel_asked_at, $3) WHERE job_no = $1 AND kg_id = $2 AND state = 'running'`, no, kg.String(), now.UTC())
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		asked = n > 0
		return nil
	})
	return asked, dbErr(err, "ask the job to cancel")
}

// RekeyCancelAsked says whether a cancel was asked of the job.
func (s *Store) RekeyCancelAsked(ctx context.Context, no int64) (bool, error) {
	var asked bool
	err := s.read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT cancel_asked_at IS NOT NULL FROM kg_rekey_job WHERE job_no = $1`, no).Scan(&asked)
	})
	if isNoRows(err) {
		return false, nil
	}
	return asked, dbErr(err, "read the cancel of the job")
}

// EndRekeyJob writes how a job ended. A job that is over is left as it is (the end that came first holds).
func (s *Store) EndRekeyJob(ctx context.Context, no int64, end RekeyEnd, now time.Time) error {
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE kg_rekey_job SET state = $2, ended_at = $3, objects = $4, links = $5, sealed_version = $6, already = $7, error_code = $8, error_text = $9
			WHERE job_no = $1 AND state = 'running'`, no, end.State, now.UTC(), end.Objects, end.Links, end.SealedVersion, end.Already, end.ErrorCode, ingest.CleanCause(end.ErrorText))
		return dbErr(err, "write the end of the job")
	})
}

// FailOwnRekeyJobs ends as failed the jobs of this owner that are still running: a server that starts again holds none, so a job it left is one that stopped with it.
func (s *Store) FailOwnRekeyJobs(ctx context.Context, owner string, now time.Time) (int, error) {
	var n int64
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE kg_rekey_job SET state = 'failed', ended_at = $2, error_code = 'server_stopped',
			error_text = 'the server stopped while the job ran; start it again, the rows that were moved are left' WHERE owner = $1 AND state = 'running'`, owner, now.UTC())
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	return int(n), dbErr(err, "end the jobs a stopped server left")
}

// Deletion request states.
const (
	DeletionAwaiting = "awaiting_approval"
	DeletionDeleting = "deleting"
	DeletionDeleted  = "deleted"
	DeletionCanceled = "canceled"
	DeletionFailed   = "failed"
)

// DeletionRequest is a request to delete a KG. Approvals is the JSON of the approvals that were given, which the server that judges them reads and writes.
type DeletionRequest struct {
	No          int64
	KG          graph.KGID
	KGName      string
	State       string
	RequestedBy string
	Reason      string
	RequestedAt time.Time
	// ContentHash is what an approval is about: the KG, by id and name.
	ContentHash string
	Approvals   json.RawMessage
	// Solo says the single approval of a test deployment was what let it go (the server's solo_approval).
	Solo      bool
	EndedAt   time.Time
	ErrorCode string
	ErrorText string
	// GraphCopy says what became of the copy of the KG in a graph store: "" while it is not known, "none" (the KG was copied nowhere), "removed", "left" (the KG is
	// deleted and the copy remains) or "not_removed" (the copy could not be removed, so the KG was not deleted). GraphName is the name of the copy, when there is one.
	GraphCopy string
	GraphName string
}

const deletionColumns = `request_no, kg_id, kg_name, state, requested_by, reason, requested_at, content_hash, approvals, solo, ended_at, error_code, error_text, graph_copy, graph_name`

func scanDeletion(row interface{ Scan(...any) error }) (DeletionRequest, error) {
	var (
		d     DeletionRequest
		kg    string
		ended sql.NullTime
		appr  []byte
	)
	if err := row.Scan(&d.No, &kg, &d.KGName, &d.State, &d.RequestedBy, &d.Reason, &d.RequestedAt, &d.ContentHash, &appr, &d.Solo, &ended, &d.ErrorCode, &d.ErrorText, &d.GraphCopy, &d.GraphName); err != nil {
		return DeletionRequest{}, err
	}
	id, err := kernel.ParseID[graph.KGKind](kg)
	if err != nil {
		return DeletionRequest{}, err
	}
	d.KG, d.RequestedAt, d.Approvals = id, d.RequestedAt.UTC(), appr
	if ended.Valid {
		d.EndedAt = ended.Time.UTC()
	}
	return d, nil
}

// DeletionAsk is what a request to delete a KG is written with: the KG by id and name, who asks and why, and what an approval is about.
type DeletionAsk struct {
	KG                            graph.KGID
	Name, By, Reason, ContentHash string
}

// OpenDeletionRequest writes a request that waits for its approvals. A KG that has a request that is open is a conflict (the unique index says it even when two servers ask at once).
func (s *Store) OpenDeletionRequest(ctx context.Context, ask DeletionAsk, now time.Time) (DeletionRequest, error) {
	kg, name, by, reason, contentHash := ask.KG, ask.Name, ask.By, ask.Reason, ask.ContentHash
	var out DeletionRequest
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		var open bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM kg_deletion_request WHERE kg_id = $1 AND state IN ('awaiting_approval', 'deleting'))`, kg.String()).Scan(&open); err != nil {
			return dbErr(err, "look for an open request")
		}
		if open {
			return kernel.Errorf(kernel.CodeConflict, "KG %s has a request to delete it that is open", kg)
		}
		d, err := scanDeletion(tx.QueryRowContext(ctx, `INSERT INTO kg_deletion_request (request_no, kg_id, kg_name, state, requested_by, reason, requested_at, content_hash)
			VALUES (nextval('kg_deletion_request_no'), $1, $2, 'awaiting_approval', $3, $4, $5, $6) RETURNING `+deletionColumns, kg.String(), name, by, reason, now.UTC(), contentHash))
		out = d
		return dbErr(err, "write the request")
	})
	return out, err
}

// ReadDeletionRequest reads a request by its number.
func (s *Store) ReadDeletionRequest(ctx context.Context, no int64) (DeletionRequest, error) {
	var out DeletionRequest
	err := s.read(ctx, func(tx *sql.Tx) error {
		d, err := scanDeletion(tx.QueryRowContext(ctx, `SELECT `+deletionColumns+` FROM kg_deletion_request WHERE request_no = $1`, no))
		if isNoRows(err) {
			return kernel.Errorf(kernel.CodeNotFound, "no request %d to delete a KG", no)
		}
		out = d
		return err
	})
	return out, dbErr(err, "read the request")
}

// OpenDeletionOf reads the request that is open for a KG; found is false when there is none.
func (s *Store) OpenDeletionOf(ctx context.Context, kg graph.KGID) (d DeletionRequest, found bool, err error) {
	err = s.read(ctx, func(tx *sql.Tx) error {
		var e error
		d, e = scanDeletion(tx.QueryRowContext(ctx, `SELECT `+deletionColumns+` FROM kg_deletion_request WHERE kg_id = $1 AND state IN ('awaiting_approval', 'deleting')`, kg.String()))
		if isNoRows(e) {
			return nil
		}
		found = e == nil
		return e
	})
	return d, found, dbErr(err, "read the open request of the KG")
}

// ListDeletionRequests lists the requests, newest first, those before the number given (0: from the newest), of one state when it is not empty.
func (s *Store) ListDeletionRequests(ctx context.Context, state string, before int64, limit int) ([]DeletionRequest, error) {
	var out []DeletionRequest
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+deletionColumns+` FROM kg_deletion_request WHERE ($1 = '' OR state = $1) AND ($2 = 0 OR request_no < $2) ORDER BY request_no DESC LIMIT $3`, state, before, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDeletion(rows)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, dbErr(err, "list the requests")
}

// DeletionMove is a step of a request: it is written when the request is in the state From, and goes to the state To with the approvals and, when it ends, how.
type DeletionMove struct {
	No        int64
	From, To  string
	Approvals json.RawMessage
	Solo      bool
	End       *DeletionEnd
}

// MoveDeletion writes the approvals of a request and its state, when it is in the state it was read in (from): another server's step that came first makes it a conflict.
func (s *Store) MoveDeletion(ctx context.Context, m DeletionMove, now time.Time) error {
	no, from, to, approvals, solo, end := m.No, m.From, m.To, m.Approvals, m.Solo, m.End
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		var ended any
		var code, text, copied, graphName string
		if end != nil {
			ended, code, text, copied, graphName = now.UTC(), end.Code, ingest.CleanCause(end.Text), end.GraphCopy, end.GraphName
		}
		if len(approvals) == 0 {
			approvals = json.RawMessage("[]")
		}
		res, err := tx.ExecContext(ctx, `UPDATE kg_deletion_request SET state = $3, approvals = $4, solo = $5, ended_at = $6, error_code = $7, error_text = $8, graph_copy = $9, graph_name = $10 WHERE request_no = $1 AND state = $2`,
			no, from, to, []byte(approvals), solo, ended, code, text, copied, graphName)
		if err != nil {
			return dbErr(err, "write the request")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return kernel.Errorf(kernel.CodeConflict, "the request %d is not %s any more", no, from)
		}
		return nil
	})
}

// DeletionEnd is the end of a request: the code and the words of a failure, empty for the others, and what became of the copy in a graph store (DeletionRequest.GraphCopy).
type DeletionEnd struct{ Code, Text, GraphCopy, GraphName string }
