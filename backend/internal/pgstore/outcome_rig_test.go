package pgstore_test

// The helpers that outcome_test.go shares with the tests that moved to pgstoreapply (ADR-0226): outcome_test.go needs the unexported
// hooks of export_outcome_test.go, which only a test of this folder can reach, so it stays and the few helpers it uses are here too.

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

func wantCode(t *testing.T, what string, err error, code kernel.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: no error, wanted %s", what, code)
	}
	if got := kernel.CodeOf(err); got != code {
		t.Fatalf("%s: code %s (%v), wanted %s", what, got, err, code)
	}
}

// rig is an applier on a PostgreSQL store with the test fixture's registry.
type rig struct {
	t     *testing.T
	ctx   context.Context
	s     *pgstore.Store
	fx    *graph.Fixture
	a     *graph.Applier
	kg    graph.KG
	lease graph.Lease
	clock *kernel.ManualClock
}

func newRigOn(t *testing.T, s *pgstore.Store, opts graph.Options) *rig {
	t.Helper()
	return newRigFrom(t, s, opts)
}

// newRigFrom is a rig on s, with the KG "main-kg" made in it (graph.NewTestKG). With no store it opens one on a copy of a template that
// holds that KG, made the same way (pgstore.NewTestStoreWithKG, ADR-0120): the KG is the same on every call, as its numbers come from a
// generator with a fixed seed and its time from the rig's clock.
func newRigFrom(t *testing.T, s *pgstore.Store, opts graph.Options) *rig {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, ctx: context.Background(), s: s, fx: fx, clock: kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))}
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(11))
	if s != nil {
		r.kg, err = graph.NewTestKG(r.ctx, r.s, fx.Reg, ids, r.clock, graph.KGSpec{Name: "main-kg", Role: graph.RoleProduction})
	} else {
		var id kernel.ID[graph.KGKind]
		if id, err = kernel.NewID[graph.KGKind](ids, "kg"); err == nil {
			r.s, r.kg = pgstore.NewTestStoreWithKG(t, graph.KG{ID: id, Name: "main-kg", Role: graph.RoleProduction, State: graph.StateBuilding,
				DefinitionSetHash: fx.Reg.Hash(), CreatedAt: r.clock.Now()})
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	opts.Semantic = 1
	if r.a, err = graph.NewApplier(r.s, fx.Reg, graph.NewTestKeyProvider("pg"), r.clock, ids, opts); err != nil {
		t.Fatal(err)
	}
	if r.lease, err = r.a.Acquire(r.ctx, r.kg.ID); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) apply(b graph.Batch) graph.Result {
	r.t.Helper()
	res, err := r.a.Apply(r.ctx, r.kg.ID, r.lease, b)
	if err != nil {
		r.t.Fatalf("apply: %v", err)
	}
	return res
}
