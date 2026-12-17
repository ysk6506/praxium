package main

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgduplicates"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// [REQ-1709]
// The worker scans a KG on PostgreSQL by the change number: two servers that share a management address become a candidate, the watermark moves to the head, a rescan that
// is asked is done and cleared, and a scan of a KG with nothing new does nothing.
func TestTheScanWorkerFindsTheCandidatesOfAKGOnPostgres(t *testing.T) {
	pgconn.TestInParallel(t)
	ctx := context.Background()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	id, err := kernel.NewID[graph.KGKind](ids, "kg")
	if err != nil {
		t.Fatal(err)
	}
	dsn, kg := pgstore.NewTestDatabaseWithKG(t, false, graph.KG{ID: id, Name: "dup", Role: graph.RoleTest, State: graph.StateBuilding, DefinitionSetHash: fx.Reg.Hash(), CreatedAt: time.Unix(1000, 0)}, "", nil)
	models, err := pgstore.StandardModels(false)
	if err != nil {
		t.Fatal(err)
	}
	st, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, Models: models, LeaseClock: pgstore.LeaseClockCaller})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	pool, err := pgconn.Open(ctx, pgconn.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	app, err := graph.NewApplier(st, fx.Reg, graph.NewTestKeyProvider("dup"), clock, ids, graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := app.Acquire(ctx, kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	attr := func(v string) graph.Attr {
		return graph.Attr{Value: v, Grade: model.GradeFact, Basis: model.BasisConfigured}
	}
	a, b := fx.Server("SN-1", ""), fx.Server("SN-2", "")
	a.Attrs, b.Attrs = map[int]graph.Attr{29: attr("192.0.2.10")}, map[int]graph.Attr{29: attr("192.0.2.10")}
	b.Key = []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.physical_server.system_uuid", Value: "uuid-b"}}
	b.Attrs[201] = attr("uuid-b")
	if _, err := app.Apply(ctx, kg.ID, lease, graph.Batch{Objects: []graph.ObjectUpsert{a, b}}); err != nil {
		t.Fatal(err)
	}
	reg := func() *model.Registry { return fx.Reg }
	o := &dupDesk{Store: pgduplicates.NewStore(pool), pool: pool, kgs: st, reader: st, reg: reg, log: slog.New(slog.NewTextHandler(io.Discard, nil)), base: ctx, clock: clock,
		pending: map[string]graph.KGID{}, wake: make(chan struct{}, 1)}
	o.scanKG(nil, kg.ID)
	got, err := o.List(ctx, kg.ID, duplicates.Filter{}, "", 10)
	if err != nil || len(got) != 1 || got[0].Verdict != model.VerdictPossiblySame {
		t.Fatalf("the candidates: %+v %v", got, err)
	}
	state, _ := o.State(ctx, kg.ID)
	head, _ := st.Head(ctx, kg.ID)
	if state.Watermark != head.ReadableThrough || state.Passes != 1 {
		t.Fatalf("the watermark is %d, the head %d, passes %d", state.Watermark, head.ReadableThrough, state.Passes)
	}
	o.scanKG(nil, kg.ID)
	if again, _ := o.State(ctx, kg.ID); again.Passes != 1 {
		t.Fatalf("a scan with nothing new made a pass: %+v", again)
	}
	if err := o.AskRescan(ctx, kg.ID, got[0].Type); err != nil {
		t.Fatal(err)
	}
	if len(o.pending) != 1 {
		t.Fatal("the rescan did not wake the worker for the KG")
	}
	o.scanKG(nil, kg.ID)
	if done, _ := o.State(ctx, kg.ID); len(done.Rescans) != 0 {
		t.Fatalf("the rescan is not done: %+v", done.Rescans)
	}
}
