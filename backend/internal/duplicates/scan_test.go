package duplicates_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/memstore"
	"github.com/ysk6506/praxium/backend/internal/model"
)

const (
	attrAddress  = 29 // pr.addressable.primary_address
	attrHostname = 202
	attrUUID     = 201
)

type world struct {
	t     *testing.T
	ctx   context.Context
	fx    *graph.Fixture
	store *memstore.Store
	kg    graph.KG
	a     *graph.Applier
	lease graph.Lease
}

func newWorld(t *testing.T) *world {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, ctx: context.Background(), fx: fx, store: memstore.New()}
	clock, ids := kernel.NewManualClock(epoch()), kernel.NewRandomIDs(kernel.NewSeededRng(7))
	w.kg, err = graph.NewTestKG(w.ctx, w.store, fx.Reg, ids, clock, graph.KGSpec{Name: "prod", Role: graph.RoleProduction})
	if err != nil {
		t.Fatal(err)
	}
	w.a, err = graph.NewApplier(w.store, fx.Reg, graph.NewTestKeyProvider("dup"), clock, ids, graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	if w.lease, err = w.a.Acquire(w.ctx, w.kg.ID); err != nil {
		t.Fatal(err)
	}
	return w
}

func epoch() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) }

func (w *world) apply(objs ...graph.ObjectUpsert) {
	w.t.Helper()
	if _, err := w.a.Apply(w.ctx, w.kg.ID, w.lease, graph.Batch{Objects: objs}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) attrNo(id string) int {
	pid, err := kernel.ParseID[model.PropertyKind](id)
	if err != nil {
		w.t.Fatal(err)
	}
	ref, ok := w.fx.Reg.Property(pid)
	if !ok {
		w.t.Fatalf("no property %s", id)
	}
	return ref.Property.AttrNo
}

func (w *world) str(v string) graph.Attr {
	return graph.Attr{Value: v, Grade: model.GradeFact, Basis: model.BasisConfigured}
}

// bySerial is a server a path of collection made from its serial number; byName one made by another path from its system UUID, which has the host
// name only as a value (the model gives a server no key of the host name: a host name is given again to another machine).
func (w *world) bySerial(serial, address string) graph.ObjectUpsert {
	u := w.fx.Server(serial, "")
	u.Attrs = map[int]graph.Attr{attrAddress: w.str(address), w.attrNo("pr.serialized.manufacturer"): w.str("ACME"), w.attrNo("pr.serialized.serial_number"): w.str(serial)}
	return u
}

func (w *world) byName(host, address string) graph.ObjectUpsert {
	u := w.fx.Server("x", "")
	u.Name = host
	u.Key = []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.physical_server.system_uuid", Value: "uuid-" + host}}
	u.Attrs = map[int]graph.Attr{attrAddress: w.str(address), attrHostname: w.str(host), attrUUID: w.str("uuid-" + host)}
	return u
}

func (w *world) scanner(store duplicates.Store, opts duplicates.Options) *duplicates.Scanner {
	w.t.Helper()
	snap, err := w.store.Snapshot(w.ctx, graph.ReadPoint{KG: w.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		w.t.Fatal(err)
	}
	ix, err := duplicates.BuildSnapshotIndex(w.ctx, w.fx.Reg, snap)
	if err != nil {
		w.t.Fatal(err)
	}
	return &duplicates.Scanner{Reg: w.fx.Reg, Reader: w.store, Feed: w.store, Index: ix, Store: store, Opts: opts}
}

// [REQ-1701]
// A server made from its serial and a server made from its host name that have the same management address are a candidate; a server with
// another serial and the same address is not (the keys differ), and a value that more objects share than the block holds says nothing.
func TestTwoPathsOfCollectionThatShareAnAddressAreACandidate(t *testing.T) {
	w := newWorld(t)
	w.apply(w.bySerial("SN-1", "192.0.2.10"), w.byName("srv-1.example.test", "192.0.2.10"), w.bySerial("SN-2", "192.0.2.10"))
	store := duplicates.NewMemStore()
	res, err := w.scanner(store, duplicates.Options{MaxBlock: 5}).Pass(w.ctx, w.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 10)
	if len(got) != 2 || res.Conflicts == 0 {
		t.Fatalf("candidates %+v, conflicts %d: want the host-name server paired with each of the two serial servers and the two serial servers in conflict", got, res.Conflicts)
	}
	for _, c := range got {
		if c.Verdict != model.VerdictPossiblySame || c.Score != 0.5 || len(c.Evidence) != 1 || c.Evidence[0] != "management_address" || c.State != duplicates.StateOpen {
			t.Fatalf("candidate %+v", c)
		}
	}
	// a pass with nothing new does nothing
	if again, err := w.scanner(store, duplicates.Options{}).Pass(w.ctx, w.kg.ID); err != nil || again.Seen != 0 {
		t.Fatalf("second pass %+v %v", again, err)
	}
}

// [REQ-1701]
// An address that more objects share than the block holds is a shared value: it makes no candidate and is counted.
func TestAValueThatManyObjectsShareMakesNoCandidate(t *testing.T) {
	w := newWorld(t)
	var objs []graph.ObjectUpsert
	for i := 0; i < 8; i++ {
		objs = append(objs, w.byName(fmt.Sprintf("h%d.example.test", i), "192.0.2.99"))
	}
	w.apply(objs...)
	store := duplicates.NewMemStore()
	res, err := w.scanner(store, duplicates.Options{MaxBlock: 5}).Pass(w.ctx, w.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 10); len(got) != 0 || res.Shared == 0 {
		t.Fatalf("candidates %+v shared %d", got, res.Shared)
	}
}

// [REQ-1704]
// A pair a person decided is not a candidate again, whatever the scan finds.
func TestADecidedPairIsNotShownAgain(t *testing.T) {
	w := newWorld(t)
	w.apply(w.bySerial("SN-1", "192.0.2.10"), w.byName("srv-1.example.test", "192.0.2.10"))
	store := duplicates.NewMemStore()
	if _, err := w.scanner(store, duplicates.Options{}).Pass(w.ctx, w.kg.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{State: duplicates.StateOpen}, "", 10)
	if len(got) != 1 {
		t.Fatalf("open candidates %+v", got)
	}
	if err := store.Decide(w.ctx, w.kg.ID, got[0].Type, got[0].A, got[0].B, "different"); err != nil {
		t.Fatal(err)
	}
	// the host-name server changes and is judged again
	w.apply(w.byName("srv-1.example.test", "192.0.2.10"))
	if _, err := w.scanner(store, duplicates.Options{}).Pass(w.ctx, w.kg.ID); err != nil {
		t.Fatal(err)
	}
	open, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{State: duplicates.StateOpen}, "", 10)
	all, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 10)
	if len(open) != 0 || len(all) != 1 || all[0].Decision != "different" {
		t.Fatalf("open %+v all %+v", open, all)
	}
}
