package main

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/memstore"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The events of the objects a run changed (REQ-1293, ADR-0227). Every name here starts with eob.

type eobRig struct {
	t     *testing.T
	ctx   context.Context
	fx    *graph.Fixture
	store *memstore.Store
	a     *graph.Applier
	lease graph.Lease
	kg    graph.KG
	log   *events.Log
	sink  *eventSink
}

func eobNew(t *testing.T) *eobRig {
	t.Helper()
	ctx := context.Background()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(3))
	store := memstore.New()
	kg, err := graph.NewTestKG(ctx, store, fx.Reg, ids, clock, graph.KGSpec{Name: "main", Role: graph.RoleProduction})
	if err != nil {
		t.Fatal(err)
	}
	a, err := graph.NewApplier(store, fx.Reg, graph.NewTestKeyProvider("eob"), clock, ids, graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := a.Acquire(ctx, kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	log, err := events.NewLog(events.Config{Clock: clock, Bytes: kernel.NewSeededBytes(3)})
	if err != nil {
		t.Fatal(err)
	}
	sink := &eventSink{log: log, kgs: store, lg: slog.New(slog.NewJSONHandler(io.Discard, nil)), reg: func() *model.Registry { return fx.Reg }}
	return &eobRig{t: t, ctx: ctx, fx: fx, store: store, a: a, lease: lease, kg: kg, log: log, sink: sink}
}

// versioned applies the batch and gives the change of the run that made it.
func (r *eobRig) versioned(b graph.Batch) ingestsvc.RunChange {
	r.t.Helper()
	res, err := r.a.Apply(r.ctx, r.kg.ID, r.lease, b)
	if err != nil {
		r.t.Fatal(err)
	}
	return ingestsvc.RunChange{Run: 5, KG: r.kg.ID, Source: "src_inventory", End: ingest.RunEnd{Stage: ingest.RunSucceeded},
		Applied: ingest.AppliedRange{FromSeq: res.FromSeq - 1, ToSeq: res.ToSeq}}
}

// volatile writes the values the way a run of a stream does and gives the change of that run: no chunk, the light change lines only.
func (r *eobRig) volatile(servers []graph.ObjectID, state string) ingestsvc.RunChange {
	r.t.Helper()
	before, err := r.store.LightChanges(r.ctx, r.kg.ID, 0, 1<<20)
	if err != nil {
		r.t.Fatal(err)
	}
	var b graph.Batch
	b.Kind, b.SourceID = graph.BatchSync, "fixture"
	for _, s := range servers {
		b.Volatile = append(b.Volatile, r.fx.Power(s, state, "2030-01-01T00:00:00Z"))
	}
	if _, err := r.a.Apply(r.ctx, r.kg.ID, r.lease, b); err != nil {
		r.t.Fatal(err)
	}
	after, err := r.store.LightChanges(r.ctx, r.kg.ID, 0, 1<<20)
	if err != nil || len(after) <= len(before) {
		r.t.Fatalf("the volatile values made no light change: %d then %d, %v", len(before), len(after), err)
	}
	return ingestsvc.RunChange{Run: 6, KG: r.kg.ID, Source: "src_inventory", End: ingest.RunEnd{Stage: ingest.RunSucceeded},
		Applied: ingest.AppliedRange{VolatileWritten: len(servers), VolatileFromSeq: after[len(before)].Seq, VolatileToSeq: after[len(after)-1].Seq}}
}

func (r *eobRig) told(c ingestsvc.RunChange) []events.Event {
	r.t.Helper()
	before := len(readAll(r.t, r.log))
	r.sink.objectsChanged(r.ctx, c, "main", r.kg)
	return readAll(r.t, r.log)[before:]
}

func eobServers(t *testing.T, b graph.Batch) []graph.ObjectID {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	server, _ := fx.Reg.ObjectTypeByName("PhysicalServer")
	var out []graph.ObjectID
	for _, o := range b.Objects {
		if o.Type == server.ID {
			id, err := graph.NewObjectID(o.Type, o.Key)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, id)
		}
	}
	return out
}

// [REQ-1293]
// A run that added objects tells them by type as versioned, and a run that wrote only volatile values tells the objects of them as volatile and moved no
// version; the events carry ids and nothing else.
func TestEobAVersionedRunAndAVolatileRunTellTheirObjectsApart(t *testing.T) {
	r := eobNew(t)
	world := r.fx.World(1, 2, 3)
	got := r.told(r.versioned(world))
	byType := map[string]events.Event{}
	for _, ev := range got {
		if ev.Kind != events.KindObjectsChanged || ev.Data["change"] != events.ChangeVersioned || ev.Data["truncated"] != false {
			t.Fatalf("an event of the world: %+v", ev)
		}
		byType[ev.Data["type"].(string)] = ev
	}
	if len(byType) != 3 || len(byType["Site"].Data["object_ids"].([]string)) != 1 || len(byType["Rack"].Data["object_ids"].([]string)) != 2 ||
		len(byType["PhysicalServer"].Data["object_ids"].([]string)) != 6 {
		t.Fatalf("the types told: %+v", byType)
	}
	servers := eobServers(t, world)
	c := r.volatile(servers[:2], "off")
	if c.Applied.FromSeq != 0 || c.Applied.ToSeq != 0 {
		t.Fatalf("a volatile run moved a chunk: %+v", c.Applied)
	}
	got = r.told(c)
	if len(got) != 1 || got[0].Data["type"] != "PhysicalServer" || got[0].Data["change"] != events.ChangeVolatile || len(got[0].Data["object_ids"].([]string)) != 2 ||
		got[0].Data["run_id"] != "R-000006" {
		t.Fatalf("the events of the volatile run: %+v", got)
	}
	if got := r.told(ingestsvc.RunChange{Run: 8, KG: r.kg.ID}); len(got) != 0 {
		t.Fatalf("a run that changed nothing told %+v", got)
	}
}

// [REQ-1293]
// More objects than an event carries are told by the first ones and the flag truncated, for the versioned and for the volatile kind.
func TestEobMoreObjectsThanAnEventCarriesAreTruncated(t *testing.T) {
	r := eobNew(t)
	world := r.fx.World(1, 1, events.MaxObjectIDs+50)
	got := r.told(r.versioned(world))
	var servers *events.Event
	for i := range got {
		if got[i].Data["type"] == "PhysicalServer" {
			servers = &got[i]
		}
	}
	if servers == nil || len(servers.Data["object_ids"].([]string)) != events.MaxObjectIDs || servers.Data["truncated"] != true {
		t.Fatalf("the servers of the world: %+v", servers)
	}
	got = r.told(r.volatile(eobServers(t, world), "off"))
	if len(got) != 1 || len(got[0].Data["object_ids"].([]string)) != events.MaxObjectIDs || got[0].Data["truncated"] != true || got[0].Data["change"] != events.ChangeVolatile {
		t.Fatalf("the volatile servers: %+v", got)
	}
}
