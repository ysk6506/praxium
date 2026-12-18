package pgingest

import (
	"context"
	"database/sql"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The line of the runs of one KG at its gate, and what a run waits for in it (ADR-0260). A run at work holds the gate; the runs that are not
// at work and not waiting for a person go through it one at a time, the runs of older definition sets first (ADR-0156). A run that waits for a
// person is no part of the line: it holds no gate, makes no run yield to it and keeps no KG from moving to a newer set, since when it is
// confirmed it reads by the newest definitions and takes their set (ADR-0183, ADR-0235).

var _ ingest.RunWaiter = (*Store)(nil)

// inFlight is the condition that a run o is not over and not waiting for a person.
func inFlight(alias string) string {
	return alias + "." + pgschema.ColStage + " NOT IN " + overStages() + " AND " + alias + "." + pgschema.ColStage + " <> '" + pgschema.RunAwaitingConfirmation + "'"
}

// working is the condition that a run o holds the gate of its KG.
func working(alias string) string {
	stages := pgschema.RunHoldsKG()
	words := make([]string, 0, len(stages))
	for _, s := range stages {
		words = append(words, "'"+s+"'")
	}
	return alias + "." + pgschema.ColStage + " IN (" + strings.Join(words, ", ") + ")"
}

// holderOf is the run of the KG of run $1 that holds its gate, the lowest number, or none.
func holderOf(ctx context.Context, tx *sql.Tx, no int64) (int64, bool, error) {
	return firstRun(ctx, tx, "SELECT o."+pgschema.ColRunNo+" FROM "+pgschema.TableSyncRun+" r JOIN "+pgschema.TableSyncRun+" o ON o."+pgschema.ColKGID+" = r."+
		pgschema.ColKGID+" AND o."+pgschema.ColRunNo+" <> r."+pgschema.ColRunNo+" AND "+working("o")+" WHERE r."+pgschema.ColRunNo+" = $1 ORDER BY o."+
		pgschema.ColRunNo+" LIMIT 1", no)
}

// olderOf is the run of the KG of run $1 that goes before it for its definitions: one that is in flight and keeps an older set than the run's, or none. A run
// that keeps no set has none before it.
func olderOf(ctx context.Context, tx *sql.Tx, no int64) (int64, bool, error) {
	return firstRun(ctx, tx, "SELECT o."+pgschema.ColRunNo+" FROM "+pgschema.TableSyncRun+" r JOIN "+pgschema.TableSyncRunDefinitions+" rd ON rd."+
		pgschema.ColRunNo+" = r."+pgschema.ColRunNo+" JOIN "+pgschema.TableSyncRun+" o ON o."+pgschema.ColKGID+" = r."+pgschema.ColKGID+" AND o."+
		pgschema.ColRunNo+" <> r."+pgschema.ColRunNo+" AND "+inFlight("o")+" LEFT JOIN "+pgschema.TableSyncRunDefinitions+" od ON od."+pgschema.ColRunNo+
		" = o."+pgschema.ColRunNo+" WHERE r."+pgschema.ColRunNo+" = $1 AND (od."+pgschema.ColRunNo+" IS NULL OR od."+pgschema.ColDefSetNo+" < rd."+
		pgschema.ColDefSetNo+") ORDER BY o."+pgschema.ColRunNo+" LIMIT 1", no)
}

// otherSetOf is the run of the KG of run $1 that is in flight and keeps no set or another one than the set kept, or none: a run that is confirmed takes that set
// and so cannot go before it.
func otherSetOf(ctx context.Context, tx *sql.Tx, no int64, kept ingest.RunSet) (int64, bool, error) {
	if kept.Hash == (kernel.Hash{}) {
		return 0, false, nil
	}
	return firstRun(ctx, tx, "SELECT o."+pgschema.ColRunNo+" FROM "+pgschema.TableSyncRun+" r JOIN "+pgschema.TableSyncRun+" o ON o."+pgschema.ColKGID+" = r."+
		pgschema.ColKGID+" AND o."+pgschema.ColRunNo+" <> r."+pgschema.ColRunNo+" AND "+inFlight("o")+" LEFT JOIN "+pgschema.TableSyncRunDefinitions+" od ON od."+
		pgschema.ColRunNo+" = o."+pgschema.ColRunNo+" WHERE r."+pgschema.ColRunNo+" = $1 AND (od."+pgschema.ColRunNo+" IS NULL OR od."+pgschema.ColDefSetHash+
		" <> $2) ORDER BY o."+pgschema.ColRunNo+" LIMIT 1", no, kept.Hash[:])
}

// moveOf is the run of the KG of run $1 that keeps the KG from moving to the set the run keeps, when the KG writes with an older one: a run in flight that keeps no set, or another one of
// a number that is not above it (the same judgement as the move of the KG, pgschema.RunOfOtherSetSQL). A run at work whose KG has to move waits for it at the lease of the KG.
func moveOf(ctx context.Context, tx *sql.Tx, no int64) (int64, bool, error) {
	return firstRun(ctx, tx, "SELECT o."+pgschema.ColRunNo+" FROM "+pgschema.TableSyncRun+" r JOIN "+pgschema.TableSyncRunDefinitions+" rd ON rd."+pgschema.ColRunNo+" = r."+
		pgschema.ColRunNo+" JOIN "+pgschema.TableSyncRun+" o ON o."+pgschema.ColKGID+" = r."+pgschema.ColKGID+" AND o."+pgschema.ColRunNo+" <> r."+pgschema.ColRunNo+" AND "+inFlight("o")+
		" LEFT JOIN "+pgschema.TableSyncRunDefinitions+" od ON od."+pgschema.ColRunNo+" = o."+pgschema.ColRunNo+" WHERE r."+pgschema.ColRunNo+" = $1 AND (od."+pgschema.ColRunNo+
		" IS NULL OR (od."+pgschema.ColDefSetHash+" <> rd."+pgschema.ColDefSetHash+" AND od."+pgschema.ColDefSetNo+" <= rd."+pgschema.ColDefSetNo+")) AND COALESCE(("+
		strings.Replace(pgschema.KGSetNoSQL(), "$1", "r."+pgschema.ColKGID, 1)+"), 0) < rd."+pgschema.ColDefSetNo+" ORDER BY o."+pgschema.ColRunNo+" LIMIT 1", no)
}

// firstRun reads the number of the run a query finds, or says there is none.
func firstRun(ctx context.Context, tx *sql.Tx, query string, args ...any) (int64, bool, error) {
	var no int64
	err := tx.QueryRowContext(ctx, query, args...).Scan(&no)
	switch {
	case isNoRows(err):
		return 0, false, nil
	case err != nil:
		return 0, false, dbErr(err, "look for the run of the KG that goes first")
	}
	return no, true, nil
}

// RunWaitOf says what a run waits for in another run of its KG, by the record as it is now (ingest.RunWaiter). A run that is receiving waits only once its
// source is received: it is then at the gate, and waits for a run of older definitions before it, or for the run that holds the gate. A run that is computing
// or applying waits for a run of older definitions only when the KG has to move to its set and that run keeps it from moving. A run that waits for
// a person is told what its confirm would be refused for, the same two things in the order the confirm judges them.
func (s *Store) RunWaitOf(ctx context.Context, no int64, kept ingest.RunSet) (ingest.RunWait, bool, error) {
	var out ingest.RunWait
	var found bool
	err := s.read(ctx, func(tx *sql.Tx) error {
		var stage string
		var received bool
		err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColStage+", "+pgschema.ColCounts+" ? 'receive' FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1", no).
			Scan(&stage, &received)
		switch {
		case isNoRows(err):
			return kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
		case err != nil:
			return dbErr(err, "read the run")
		}
		out, found, err = waitIn(ctx, tx, no, ingest.RunStage(stage), received, kept)
		return err
	})
	return out, found, err
}

// waitIn is RunWaitOf in a transaction.
func waitIn(ctx context.Context, tx *sql.Tx, no int64, stage ingest.RunStage, received bool, kept ingest.RunSet) (ingest.RunWait, bool, error) {
	var steps []func() (int64, bool, error)
	var reasons []string
	switch {
	case stage == ingest.RunReceiving && received:
		steps = append(steps, func() (int64, bool, error) { return olderOf(ctx, tx, no) }, func() (int64, bool, error) { return holderOf(ctx, tx, no) })
		reasons = []string{ingest.WaitOlderDefinitions, ingest.WaitKGBusy}
	case stage == ingest.RunComputing || stage == ingest.RunApplying:
		steps = append(steps, func() (int64, bool, error) { return moveOf(ctx, tx, no) })
		reasons = []string{ingest.WaitOlderDefinitions}
	case stage == ingest.RunAwaitingConfirmation:
		steps = append(steps, func() (int64, bool, error) { return holderOf(ctx, tx, no) }, func() (int64, bool, error) { return otherSetOf(ctx, tx, no, kept) })
		reasons = []string{ingest.WaitKGBusy, ingest.WaitOlderDefinitions}
	default:
		return ingest.RunWait{}, false, nil
	}
	for i, step := range steps {
		run, ok, err := step()
		if err != nil || ok {
			return ingest.RunWait{Run: run, Reason: reasons[i]}, ok, err
		}
	}
	return ingest.RunWait{}, false, nil
}

// gateFree refuses with CodeKGGateTaken, naming the run that holds the gate, a move to computing while another run of the KG is at work. The unique index of the
// table is the judge when two moves come at once; this look only says which run it is.
func gateFree(ctx context.Context, tx *sql.Tx, no int64, from ingest.RunStage) error {
	holder, found, err := holderOf(ctx, tx, no)
	if err != nil || !found {
		return err
	}
	return ingest.NewGateError(ingest.RunWait{Run: holder, Reason: ingest.WaitKGBusy}, "another run of the KG is at work: the run %d stays in %s", no, from)
}
