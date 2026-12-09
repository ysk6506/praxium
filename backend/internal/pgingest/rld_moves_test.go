package pgingest

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the lock of the definitions of a KG that a move of them and the opening of a run share, and of the set a run that is taken
// over keeps (ADR-0162). The sets are made up. Every helper they add starts with rld, and they declare no method. Each side of a race is
// held at a point the test chooses: one side holds the lock in a transaction of the test, the other is a call of this unit or of the store
// of the KGs, and the test lets the first go once the second waits for the lock (pg_locks of this test's own database), so the order is
// the test's and not the clock's.

// rldSet is a made-up effective hash of the set no.
func rldSet(t *testing.T, no int64) kernel.Hash {
	t.Helper()
	h, err := kernel.ContentHash([]any{"rld", no})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// rldBytes is the bytes of a hash, as a statement of the test is given them.
func rldBytes(h kernel.Hash) []byte { return h[:] }

// rldMove moves the KG to the set no under a lease of its own, as a server's following does, and gives what the store said.
func rldMove(ctx context.Context, e *pgiEnv, kg graph.KG, no int64) error {
	reg, err := model.LoadStandard()
	if err != nil {
		return err
	}
	lease, err := e.pst.AcquireLease(ctx, graph.LeaseRequest{KG: kg.ID, Owner: "rld-follow", Semantic: 1, TTL: time.Minute, Now: time.Unix(2000, 0)})
	if err != nil {
		return err
	}
	set, _ := kernel.ContentHash([]any{"rld", no})
	_, err = e.pst.AdoptDefinitions(ctx, graph.AdoptRequest{KG: kg.ID, Lease: lease, SetNo: no, SetHash: set, ModelHash: reg.Hash(),
		Cause: graph.DefinitionsFollow, Now: time.Unix(2000, 0)})
	if rerr := e.pst.ReleaseLease(ctx, lease); err == nil {
		err = rerr
	}
	return err
}

// rldHold begins a transaction of the test that takes the lock of the definitions of the KG, alone or shared.
func rldHold(t *testing.T, e *pgiEnv, kg graph.KG, exclusive bool) *sql.Tx {
	t.Helper()
	tx, err := e.admin.BeginTx(e.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	if _, err := tx.ExecContext(e.ctx, pgschema.LockKGDefinitionsSQL(exclusive), kg.ID.String()); err != nil {
		t.Fatal(err)
	}
	return tx
}

// rldWaiting returns once a session of this test's database waits for an advisory lock: the lock of the definitions of the KG is the only
// one the test takes there.
func rldWaiting(t *testing.T, e *pgiEnv) {
	t.Helper()
	q := `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`
	for i := 0; i < 1000; i++ {
		if e.count(t, q) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no session waits for the lock of the definitions of the KG")
}

// [REQ-795] [REQ-415]
// A run of another set that is being opened while a move of the KG checks is seen by the move (ADR-0162): the opening holds the lock of the
// definitions of the KG shared, the move waits for it and then finds the run, so the KG does not move while the run is not over, and moves
// once it is. A move that holds the lock keeps an opening waiting, and a run of a set behind the one the KG then writes with is not opened
// (it would have nothing to apply with); a run of that set, and one that keeps no set, are.
func TestRldAMoveAndTheOpeningOfARunOfAnotherSetSeeEachOther(t *testing.T) {
	e := pgiOpen(t)
	kg := e.kg(t, 1)
	src := rrqPut(t, e, kg, "src_a")
	rrqPut(t, e, kg, "src_b")

	opening := rldHold(t, e, kg, false)
	var run int64
	if err := opening.QueryRowContext(e.ctx, `INSERT INTO sync_run (kg_id, src_no, stage, owner, attempt, lease_until) VALUES ($1, $2, 'receiving', 'rld-other', 1,
		now() + interval '1 minute') RETURNING run_no`, kg.ID.String(), src).Scan(&run); err != nil {
		t.Fatal(err)
	}
	if _, err := opening.ExecContext(e.ctx, `INSERT INTO sync_run_definitions (run_no, definition_set_no, definition_set_hash) VALUES ($1, 1, $2)`,
		run, rldBytes(rldSet(t, 1))); err != nil {
		t.Fatal(err)
	}
	moved := make(chan error, 1)
	go func() { moved <- rldMove(e.ctx, e, kg, 2) }()
	rldWaiting(t, e)
	if err := opening.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-moved; pgstore.MismatchReason(err) != pgstore.ReasonFollowPending {
		t.Fatalf("a move while a run of another set is being opened: %v", err)
	}
	if events, err := e.pst.DefinitionEvents(e.ctx, kg.ID); err != nil || len(events) != 0 {
		t.Fatalf("the KG moved while a run of another set was not over: %+v %v", events, err)
	}
	rhsEnd(t, e, ingest.RunLease{No: run, Attempt: 1, Owner: "rld-other"})
	if err := rldMove(e.ctx, e, kg, 2); err != nil {
		t.Fatalf("the move once the run is over: %v", err)
	}

	move := rldHold(t, e, kg, true)
	if _, err := move.ExecContext(e.ctx, `INSERT INTO kg_definition_event (kg_id, ordinal, definition_set_no, definition_set_hash, model_hash, from_seq, generation,
		cause, at) VALUES ($1, 2, 3, $2, $2, 1, 1, 'follow', now())`, kg.ID.String(), rldBytes(rldSet(t, 3))); err != nil {
		t.Fatal(err)
	}
	opened := make(chan error, 1)
	go func() {
		_, err := e.st.OpenRunAsked(e.ctx, ingest.RunOpen{KG: kg.ID, Source: "src_a", SetNo: 2, SetHash: rldSet(t, 2), Owner: "rld-srv", Term: time.Minute}, nil)
		opened <- err
	}()
	rldWaiting(t, e)
	if err := move.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-opened; !pgiCodeIs(err, ingest.CodeKGDefinitionsAhead) {
		t.Fatalf("the opening of a run of D-2 after the KG moved on to D-3: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM sync_run WHERE stage NOT IN ('succeeded', 'failed', 'canceled', 'discarded')`); n != 0 {
		t.Fatalf("%d runs were opened", n)
	}
	same, err := e.st.OpenRunAsked(e.ctx, ingest.RunOpen{KG: kg.ID, Source: "src_a", SetNo: 3, SetHash: rldSet(t, 3), Owner: "rld-srv", Term: time.Minute}, nil)
	if err != nil {
		t.Fatalf("a run of the set the KG writes with: %v", err)
	}
	if _, err := e.st.OpenRun(e.ctx, ingest.RunOpen{KG: kg.ID, Source: "src_b", Owner: "rld-srv", Term: time.Minute}); err != nil {
		t.Fatalf("a run that keeps no set: %v", err)
	}
	rhsEnd(t, e, same)
	if err := rldMove(e.ctx, e, kg, 4); pgstore.MismatchReason(err) != pgstore.ReasonFollowPending {
		t.Errorf("a move while a run that keeps no set is not over: %v", err)
	}
}

// [REQ-795]
// A run that is taken over keeps the set it reads by now (ADR-0162), in place of the one it was opened with, under its lease: another
// attempt, a run that is over and a set without a hash change nothing; a run opened without a set gets one. A move to that set then does
// not wait for the run.
func TestRldARunTakenOverKeepsTheSetItReadsByNow(t *testing.T) {
	e := pgiOpen(t)
	kg := e.kg(t, 1)
	rrqPut(t, e, kg, "src_a")
	rrqPut(t, e, kg, "src_b")
	first := rhsOpenSet(t, e, kg, "src_a", 1, rldSet(t, 1))
	e.expire(t, first.No)
	taken, err := e.st.AcquireRun(e.ctx, first.No, "rld-next", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.KeepRunSet(e.ctx, first, 2, rldSet(t, 2)); !pgiCodeIs(err, ingest.CodeRunLeaseLost) {
		t.Errorf("a set kept with the attempt before: %v", err)
	}
	if err := e.st.KeepRunSet(e.ctx, taken, 2, kernel.Hash{}); !pgiCodeIs(err, kernel.CodeInvalidValue) {
		t.Errorf("a set without a hash: %v", err)
	}
	if err := rldMove(e.ctx, e, kg, 2); pgstore.MismatchReason(err) != pgstore.ReasonFollowPending {
		t.Fatalf("a move to D-2 while the run reads by D-1: %v", err)
	}
	if err := e.st.KeepRunSet(e.ctx, taken, 2, rldSet(t, 2)); err != nil {
		t.Fatal(err)
	}
	if r := rrqRead(t, e, first.No); r.SetNo != 2 || r.SetHash != rldSet(t, 2) {
		t.Fatalf("the run taken over keeps D-%d %s", r.SetNo, r.SetHash)
	}
	if err := rldMove(e.ctx, e, kg, 2); err != nil {
		t.Errorf("a move to the set the run reads by now: %v", err)
	}
	plain := e.open(t, kg, "src_b", "rld-srv")
	if err := e.st.KeepRunSet(e.ctx, plain, 2, rldSet(t, 2)); err != nil {
		t.Fatal(err)
	}
	if r := rrqRead(t, e, plain.No); r.SetNo != 2 || r.SetHash != rldSet(t, 2) {
		t.Errorf("a run opened without a set keeps D-%d %s", r.SetNo, r.SetHash)
	}
	rhsEnd(t, e, plain)
	if err := e.st.KeepRunSet(e.ctx, plain, 3, rldSet(t, 3)); !pgiCodeIs(err, ingest.CodeRunStage) {
		t.Errorf("a set kept for a run that is over: %v", err)
	}
}
