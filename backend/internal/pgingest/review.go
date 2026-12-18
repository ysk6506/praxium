package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The review of a run that is applied after confirmation, on PostgreSQL (ingest.ReviewKeeper, ADR-0183). The run waits in
// awaiting_confirmation holding no lease and not the gate of its KG: its staged rows are in the receiving partition of its source, which
// no other run of the source touches, and the tables of the computation are the KG's and may be emptied by another source's run, so a
// confirmed run computes again from the comparison with the raw records. The state of the review is under "review" in the counts of the run.

var _ ingest.ReviewKeeper = (*Store)(nil)

// reviewCounts is the state of the review as the counts keep it.
type reviewCounts struct {
	Digest    string `json:"digest"`
	Round     int    `json:"round"`
	Confirmed bool   `json:"confirmed"`
	Changed   bool   `json:"changed"`
}

func (c reviewCounts) state() ingest.ReviewState {
	return ingest.ReviewState{Digest: c.Digest, Round: c.Round, Confirmed: c.Confirmed, Changed: c.Changed}
}

// reviewDigestSQL reads the difference of the run as a count and a sum of the hashes of its rows. A row is its kind, type, ref, change, the
// hashes of its old and new content and the signature of a key: what it is and not the numbers a sequence gave it, so that the same
// difference computed twice has the same digest, and a sum does not depend on the order. The new hash of a row of the kind key has the number of
// the parent in it (KeyRowHash, ctx_no), and the number of a parent that the run made is one its sequence gave: a run that is confirmed computes
// again, so the number is another one and the digest changes with each confirm (ADR-0237). A key row is read by the id of its parent instead, and
// the hash kept in ingest_diff is left as it is. The hash is 64 bits of PostgreSQL's own, which is for finding that a difference has changed since
// a person saw it and not for keeping anything secret.
const reviewDigestSQL = "SELECT count(*), COALESCE(sum(hashtextextended(concat_ws('|', d.kind, d.type_no, d.ref, d.change_kind, " +
	"encode(d.old_hash, 'hex'), CASE WHEN d.kind = {KK} THEN encode(sha256(int2send(d.type_no) || convert_to(COALESCE(" +
	"(SELECT so.ref FROM {stobj} so WHERE so.obj_no = d.ctx_no), (SELECT o.ref FROM {obj} o WHERE o.obj_no = d.ctx_no), ''), 'UTF8') || d.sig_hash), 'hex') " +
	"ELSE encode(d.new_hash, 'hex') END, encode(d.sig_hash, 'hex')), 0)::numeric), 0)::text FROM {diff} d"

// ReviewDigest gives the digest of the difference of a run whose difference is done (and whose the tables of the computation are):
// see ingest.ReviewKeeper.
func (s *Store) ReviewDigest(ctx context.Context, no int64) (string, error) {
	var rows int64
	var sum string
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		var kgID string
		if err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColKGID+" FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1", no).Scan(&kgID); err != nil {
			return err
		}
		sp, err := s.spaceOfRun(ctx, tx, kgID)
		if err != nil {
			return err
		}
		var owns bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+sp.Ref(pgschema.TableCalcOwner)+" WHERE "+pgschema.ColRunNo+" = $1)", no).Scan(&owns); err != nil {
			return err
		}
		if !owns {
			return kernel.Errorf(ingest.CodeRunStage, "the tables of the computation are not the run %d's: its difference is not there to read", no)
		}
		q := strings.NewReplacer("{KK}", strconv.Itoa(int(pgschema.DiffKindKey)), "{diff}", sp.Ref(pgschema.TableIngestDiff),
			"{stobj}", sp.Ref(pgschema.TableStageObject), "{obj}", sp.Ref(pgschema.TableObject)).Replace(reviewDigestSQL)
		return tx.QueryRowContext(ctx, q).Scan(&rows, &sum)
	})
	if isNoRows(err) {
		return "", kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
	}
	if err != nil {
		return "", dbErr(err, "read the digest of the difference")
	}
	return fmt.Sprintf("%d:%s", rows, sum), nil
}

// PauseForReview moves a computing run to awaiting_confirmation and keeps the state of its review: see ingest.ReviewKeeper. The lease of
// the run is let go (it is no server's to hold) and the gate of the KG goes with the stage.
func (s *Store) PauseForReview(ctx context.Context, l ingest.RunLease, state ingest.ReviewState) error {
	text, err := json.Marshal(map[string]any{"review": reviewCounts{Digest: state.Digest, Round: state.Round, Confirmed: false, Changed: state.Changed}})
	if err != nil {
		return kernel.Wrap(kernel.CodeInternal, err, "write the review of the run")
	}
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSyncRun+" SET "+pgschema.ColStage+" = '"+string(ingest.RunAwaitingConfirmation)+"', "+pgschema.ColLeaseUntil+
			" = NULL, "+pgschema.ColUpdatedAt+" = now(), "+pgschema.ColCounts+" = "+pgschema.ColCounts+" || $3::jsonb WHERE "+guard()+" AND "+pgschema.ColStage+" = '"+
			string(ingest.RunComputing)+"'", l.No, l.Attempt, string(text))
		if err != nil {
			return dbErr(err, "hold the run for its review")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return miss(ctx, tx, l)
		}
		return nil
	})
}

// stepCounts are the keys of the counts that the steps of the computing keep their places and totals under: a run that computes again
// begins with none.
var stepCounts = []string{"raw_diff", "identify", "expand", "recompute", "recompute_links", "isolate", "diff", "problems"}

// ConfirmReview confirms a run that waits for its review and takes it for the owner: the run goes back to computing with the next
// attempt, takes the gate of its KG, forgets the places of its steps (it computes again from the comparison) and keeps that the person
// confirmed the difference whose digest it holds. The run reads by the definitions as they are now (set is their hash, which the run holds
// from now on): it computes again by them, and a difference they change is a difference that was not shown. It takes the definition set
// kept in the same transaction (the zero value keeps none), so that it is a run of that set from the moment it is at work (ADR-0260).
//
// The confirm is refused with CodeKGGateTaken, naming the run (ingest.WaitOf), while another run of the KG holds the gate, and while one is in flight and keeps
// no set or another one than the set the run takes: that run goes first, since a run of a set the KG moves to waits for the runs of the others to end (ADR-0156),
// and a run that took the gate and waited for it would be waited for in turn. A run that is not waiting is CodeRunStage.
func (s *Store) ConfirmReview(ctx context.Context, no int64, owner string, term time.Duration, set kernel.Hash, kept ingest.RunSet) (ingest.RunLease, error) {
	if owner == "" || term <= 0 {
		return ingest.RunLease{}, kernel.Errorf(kernel.CodeInvalidValue, "a run is confirmed by a server that names itself, for a term")
	}
	out := ingest.RunLease{No: no, Owner: owner, Term: term}
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		if err := confirmable(ctx, tx, no, kept); err != nil {
			return err
		}
		c := pgschema.ColCounts
		// the set of the source the run was opened with stays when the definitions are the ones it was opened with; when they changed while it
		// waited, the run goes on by the set of the bundle it holds now, and the next run of the source computes everything (ADR-0235)
		cleared := "(CASE WHEN " + pgschema.ColDefSetHash + " = $4 THEN " + c + " ELSE " + c + " - 'source_set' END)"
		for _, k := range stepCounts {
			cleared += " - '" + k + "'"
		}
		err := tx.QueryRowContext(ctx, "UPDATE "+pgschema.TableSyncRun+" SET "+pgschema.ColStage+" = '"+string(ingest.RunComputing)+"', "+pgschema.ColOwner+" = $2, "+
			pgschema.ColAttempt+" = "+pgschema.ColAttempt+" + 1, "+pgschema.ColLeaseUntil+" = "+lease("$3")+", "+pgschema.ColUpdatedAt+" = now(), "+
			pgschema.ColCalcJob+" = 0, "+pgschema.ColCalcPart+" = 0, "+pgschema.ColDefSetHash+" = $4, "+c+" = ("+cleared+") || jsonb_build_object('review', COALESCE("+c+" -> 'review', '{}'::jsonb) || "+
			"jsonb_build_object('confirmed', true)) WHERE "+pgschema.ColRunNo+" = $1 AND "+pgschema.ColStage+" = '"+string(ingest.RunAwaitingConfirmation)+"' RETURNING "+
			pgschema.ColAttempt, no, owner, term.Seconds(), set[:]).Scan(&out.Attempt)
		if pgconn.IsUniqueViolation(err) {
			return kernel.Errorf(ingest.CodeKGGateTaken, "another run of the KG is at work: the run %d goes on waiting for its review", no)
		}
		if isNoRows(err) {
			return reviewMiss(ctx, tx, no)
		}
		if err != nil {
			return dbErr(err, "confirm the run")
		}
		return keepSetIn(ctx, tx, no, kept)
	})
	return out, err
}

// confirmable refuses the confirm of a run that does not wait for its review (CodeRunStage), or that has to wait for another run of its KG (CodeKGGateTaken). The
// lock of the definitions of the KG is shared, as the opening of a run shares it, so that no move of the KG comes between the look and the write of the set.
func confirmable(ctx context.Context, tx *sql.Tx, no int64, kept ingest.RunSet) error {
	var kg, stage string
	err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColKGID+", "+pgschema.ColStage+" FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1", no).Scan(&kg, &stage)
	switch {
	case isNoRows(err):
		return kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
	case err != nil:
		return dbErr(err, "read the run")
	case stage != string(ingest.RunAwaitingConfirmation):
		return kernel.Errorf(ingest.CodeRunStage, "the run %d is %s, not waiting for its review", no, stage)
	}
	if _, err := tx.ExecContext(ctx, pgschema.LockKGDefinitionsSQL(false), kg); err != nil {
		return dbErr(err, "share the lock of the definitions of the KG")
	}
	wait, found, err := waitIn(ctx, tx, no, ingest.RunAwaitingConfirmation, false, kept)
	if err != nil || !found {
		return err
	}
	if wait.Reason == ingest.WaitOlderDefinitions {
		return ingest.NewGateError(wait, "the run %d of the KG is not over and keeps no definition set, or another than the one the run %d takes: it goes first", wait.Run, no)
	}
	return ingest.NewGateError(wait, "another run of the KG is at work (the run %d): the run %d goes on waiting for its review", wait.Run, no)
}

// keepSetIn keeps the definition set a run reads by, in the transaction of the caller (KeepRunSet is the same under a lease); the zero set keeps none.
func keepSetIn(ctx context.Context, tx *sql.Tx, no int64, kept ingest.RunSet) error {
	if kept.Hash == (kernel.Hash{}) {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO "+pgschema.TableSyncRunDefinitions+" ("+strings.Join(pgschema.SyncRunDefinitionsColumns(), ", ")+") VALUES ($1, $2, $3) ON CONFLICT ("+
		pgschema.ColRunNo+") DO UPDATE SET "+pgschema.ColDefSetNo+" = EXCLUDED."+pgschema.ColDefSetNo+", "+pgschema.ColDefSetHash+" = EXCLUDED."+pgschema.ColDefSetHash,
		no, kept.No, kept.Hash[:])
	return dbErr(err, "keep the definition set of the run")
}

// reviewMiss says why a run could not be confirmed: it is not there, or it is not waiting.
func reviewMiss(ctx context.Context, tx *sql.Tx, no int64) error {
	var stage string
	err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColStage+" FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1", no).Scan(&stage)
	switch {
	case isNoRows(err):
		return kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
	case err != nil:
		return dbErr(err, "read the run")
	}
	return kernel.Errorf(ingest.CodeRunStage, "the run %d is %s, not waiting for its review", no, stage)
}

// ReviewsOlderThan lists the runs that have waited for their review longer than the time, by the clock of the database.
func (s *Store) ReviewsOlderThan(ctx context.Context, wait time.Duration) ([]int64, error) {
	var out []int64
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT "+pgschema.ColRunNo+" FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColStage+" = '"+string(ingest.RunAwaitingConfirmation)+
			"' AND "+pgschema.ColUpdatedAt+" < now() - make_interval(secs => $1::float8) ORDER BY "+pgschema.ColRunNo, wait.Seconds())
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
	return out, dbErr(err, "list the runs that waited too long")
}
