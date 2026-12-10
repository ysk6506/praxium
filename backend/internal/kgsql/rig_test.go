package kgsql

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/devload"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/query"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
	"github.com/ysk6506/praxium/backend/internal/worldgen"
)

// The world of the tests: a generated world loaded into a KG of the PostgreSQL store, which has the query schemas; the reader on the executor over the same
// database, and the engine that reads the snapshots of the store (the one the reader replaces), which tells what the answers were.

type rig struct {
	t     *testing.T
	reg   *model.Registry
	store *pgstore.Store
	pool  *pgconn.Pool
	kg    graph.KG
	head  int64
	old   *query.Engine
	rd    *Reader
	exec  *queryexec.Executor
	clock *kernel.ManualClock
	dsn   string
}

var rigStart = time.Date(2031, 3, 1, 0, 0, 0, 0, time.UTC)

func newRig(t *testing.T, seed uint64, scale int64) *rig { return newRigWith(t, seed, scale, nil) }

// rigBatchItems is how many objects or links a change batch of the load of a rig holds; the measurement of a large world raises it.
var rigBatchItems = 200

// newRigWith is the world of the tests with the standard model changed by edit (nil: as it is).
func newRigWith(t *testing.T, seed uint64, scale int64, edit func(*model.Definitions)) *rig {
	t.Helper()
	ctx := context.Background()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		defs := reg.Definitions().Clone()
		edit(&defs)
		if reg, err = model.NewRegistry(defs); err != nil {
			t.Fatal(err)
		}
	}
	p := worldgen.DefaultParams(seed, scale)
	p.Imperfections = worldgen.Imperfections{}
	w, err := worldgen.Build(reg, p)
	if err != nil {
		t.Fatal(err)
	}
	ms := worldgen.NewMemStore()
	if _, err := w.Run(ms, worldgen.RunOptions{Truth: true, Views: true}); err != nil {
		t.Fatal(err)
	}
	truth := ms.Files[worldgen.TruthFile].Bytes()
	dsn := pgconn.NewMigratedTestDatabase(t)
	if dsn == "" {
		t.Skip("no PostgreSQL: the reads over the query schema need one (ADR-0198)")
	}
	cfg := pgstore.Config{DSN: dsn, LeaseClock: pgstore.LeaseClockCaller}
	if edit != nil {
		// a model that is not the standard one: the store makes the KG from it (with the search set of the model, as a server does)
		search, err := pgschema.DefaultSearchSet(reg)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Models = func(kernel.Hash) (pgstore.SchemaModel, error) {
			return pgstore.SchemaModel{Registry: reg, Search: search, WithStats: true}, nil
		}
	}
	store, err := pgstore.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	clock := kernel.NewManualClock(rigStart)
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	kg, err := devload.NewKG(ctx, store, reg, ids, clock, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (devload.Loader{Store: store, Reg: reg, Clock: clock, IDs: ids, BatchItems: rigBatchItems}).Load(ctx, kg.ID, bytes.NewReader(truth)); err != nil {
		t.Fatal(err)
	}
	head, err := store.Head(ctx, kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	old, err := query.New(store, reg, clock)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgconn.Open(ctx, pgconn.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if err := queryexec.Harden(ctx, pool.DB()); err != nil {
		t.Fatal(err)
	}
	exec, err := queryexec.New(ctx, queryexec.Config{Pool: pool, Audit: queryexec.NewMemoryAudit(0), Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	rd, err := New(Config{Exec: exec, Registry: reg, Resolve: Catalog(pool), Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	return &rig{t: t, reg: reg, store: store, pool: pool, kg: kg, head: head.ReadableThrough, old: old, rd: rd, exec: exec, clock: clock, dsn: dsn}
}

// who is a caller that reads everything.
var everything = kgread.Who{Account: "tester", Grade: model.SensitivityConfidential}

// show writes a value as the text it has on the wire, so that two answers can be compared in whole.
func show(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var back any
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(back)
	return string(out)
}
