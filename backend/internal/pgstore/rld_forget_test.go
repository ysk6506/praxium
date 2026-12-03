package pgstore

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of the accesses the store keeps of the KGs when the model the provider gives changes (ADR-0162): a server that holds another
// bundle of the definitions drops them all, so that no read or write is judged by what was kept before; and of a move of the definitions
// of a KG while a run reads it by another set. Every helper and type they add starts with rld, and the type declares no method of a name
// another test file of this folder declares or calls.

// rldSwitch is a provider whose model the test changes, and which holds a call that asks it (once hold is set) until the test lets it go:
// the call gives the model it read when it came in.
type rldSwitch struct {
	mu      sync.Mutex
	m       SchemaModel
	hold    chan struct{}
	entered chan struct{}
}

func (p *rldSwitch) rldGive(kernel.Hash) (SchemaModel, error) {
	p.mu.Lock()
	m, hold, entered := p.m, p.hold, p.entered
	p.hold = nil
	p.mu.Unlock()
	if hold != nil {
		close(entered)
		<-hold
	}
	return m, nil
}

func (p *rldSwitch) rldTo(m SchemaModel) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.m = m
}

// rldHoldNext makes the next call that asks the provider wait inside it; entered is closed once it does, and closing the result lets it go.
func (p *rldSwitch) rldHoldNext() (entered chan struct{}, release chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hold, p.entered = make(chan struct{}), make(chan struct{})
	return p.entered, p.hold
}

// [REQ-796]
// Once the accesses are dropped, the next read and write of a KG are judged by the model the provider gives then and not by what the store
// kept: a model ahead of the shape waits (follow_pending), one that conflicts with it is not read (not_additive), and the model of the shape
// writes again. A judgement that was being made with the model before while the accesses were dropped is not kept (the epoch it asked the
// provider in is gone), so the next call is judged again; the test holds that call inside the provider while the model changes.
func TestRldAKGIsJudgedAgainByTheModelOfTheProviderOnceTheAccessesAreDropped(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	p := &rldSwitch{m: r.std}
	st, err := Open(ctx, Config{DSN: r.dsn, Models: p.rldGive})
	noErr(t, "open", err)
	t.Cleanup(func() { _ = st.Close() })
	noErr(t, "a write of the model of the shape", st.WriteRefusal(ctx, r.kg))

	p.rldTo(r.org)
	st.ForgetAccesses()
	oiaReason(t, "a write of a model ahead of the shape", st.WriteRefusal(ctx, r.kg), ReasonFollowPending)
	_, err = st.Snapshot(ctx, graph.ReadPoint{KG: r.kg, Kind: graph.ReadLatest})
	noErr(t, "a read of a model ahead of the shape", err)
	p.rldTo(oiaRetypedModel(t, r.std))
	st.ForgetAccesses()
	_, err = st.Snapshot(ctx, graph.ReadPoint{KG: r.kg, Kind: graph.ReadLatest})
	oiaReason(t, "a read of a model that conflicts with the shape", err, ReasonNotAdditive)
	p.rldTo(r.std)
	st.ForgetAccesses()
	noErr(t, "a write of the model of the shape again", st.WriteRefusal(ctx, r.kg))

	st.ForgetAccesses()
	entered, release := p.rldHoldNext()
	done := make(chan error, 1)
	go func() { done <- st.WriteRefusal(ctx, r.kg) }()
	<-entered
	p.rldTo(r.org)
	st.ForgetAccesses()
	close(release)
	noErr(t, "the write that asked before the change", <-done)
	oiaReason(t, "the next write after the change", st.WriteRefusal(ctx, r.kg), ReasonFollowPending)
}

// [REQ-795]
// A move of the definitions of a KG looks, in its transaction, for a run of the KG that reads by another set and is not over: while there
// is one the KG does not move (follow_pending, and the message names the run), and once it is over the KG moves.
func TestRldAKGDoesNotMoveWhileARunReadsItByAnotherSet(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	ahead := pxtWriterOf(t, r.dsn, oiaFixed(r.org), r.org.Registry, 3)
	_, err := ahead.st.ExtendStorageSchema(ctx, r.kg, r.org)
	noErr(t, "the physical addition", err)
	var run int64
	err = r.admin.QueryRowContext(ctx, `WITH s AS (INSERT INTO source_state (kg_id, source_id) VALUES ($1, 'src_rld') RETURNING src_no)
		INSERT INTO sync_run (kg_id, src_no, stage, owner, attempt, lease_until) SELECT $1, src_no, 'receiving', 'rld-run', 1, now() + interval '1 hour'
		FROM s RETURNING run_no`, r.kg.String()).Scan(&run)
	noErr(t, "a run of the KG", err)
	_, err = r.admin.ExecContext(ctx, `INSERT INTO sync_run_definitions (run_no, definition_set_no, definition_set_hash) VALUES ($1, 0, $2)`,
		run, hashBytes(r.std.definitionSet()))
	noErr(t, "the set the run reads by", err)
	err = oiaAdopt(t, ahead, r.kg, r.org)
	oiaReason(t, "a move while a run reads by another set", err, ReasonFollowPending)
	if !strings.Contains(err.Error(), "the run ") || !strings.Contains(err.Error(), "moves to D-1 once it is") {
		t.Errorf("the refusal does not name the run: %v", err)
	}
	if evs, err := ahead.st.DefinitionEvents(ctx, r.kg); err != nil || len(evs) != 0 {
		t.Fatalf("the refused move wrote: %+v, %v", evs, err)
	}
	_, err = r.admin.ExecContext(ctx, `UPDATE sync_run SET stage = 'succeeded', ended_at = now() WHERE run_no = $1`, run)
	noErr(t, "the end of the run", err)
	noErr(t, "the move once the run is over", oiaAdopt(t, ahead, r.kg, r.org))
}
