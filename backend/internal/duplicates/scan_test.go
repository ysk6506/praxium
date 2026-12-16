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

func (w *world) retire(ids ...graph.ObjectID) {
	w.t.Helper()
	if _, err := w.a.Apply(w.ctx, w.kg.ID, w.lease, graph.Batch{RetireObjects: ids}); err != nil {
		w.t.Fatal(err)
	}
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
		if c.Verdict != model.VerdictPossiblySame || c.Score != 0.5 || len(c.Evidence) != 1 || c.Evidence[0].Name != "management_address" || c.Evidence[0].ValueHash == "" || c.State != duplicates.StateOpen {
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

// [REQ-1701]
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

// [REQ-1709]
// A candidate whose object is retired goes stale, a candidate whose evidence is gone goes stale, a stale one is let go after its days, and one that comes
// back is open again.
func TestACandidateGoesStaleWhenItsObjectOrItsEvidenceIsGone(t *testing.T) {
	w := newWorld(t)
	w.apply(w.bySerial("SN-1", "192.0.2.10"), w.byName("srv-1.example.test", "192.0.2.10"), w.bySerial("SN-3", "192.0.2.30"), w.byName("srv-3.example.test", "192.0.2.30"))
	store := duplicates.NewMemStore()
	clock := kernel.NewManualClock(epoch())
	run := func() {
		t.Helper()
		sc := w.scanner(store, duplicates.Options{})
		sc.Clock = clock
		if _, err := sc.Pass(w.ctx, w.kg.ID); err != nil {
			t.Fatal(err)
		}
	}
	run()
	states := func() map[string]int {
		all, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 10)
		out := map[string]int{}
		for _, c := range all {
			out[c.State]++
		}
		return out
	}
	if got := states(); got[duplicates.StateOpen] != 2 {
		t.Fatalf("states %v", got)
	}
	// the evidence is gone: the host-name server of the first pair has another address
	w.apply(w.byName("srv-1.example.test", "192.0.2.11"))
	run()
	if got := states(); got[duplicates.StateOpen] != 1 || got[duplicates.StateStale] != 1 {
		t.Fatalf("after the address changed: %v", got)
	}
	// the object of the second pair is retired
	w.retire(w.fx.ServerID("SN-3"))
	run()
	if got := states(); got[duplicates.StateOpen] != 0 || got[duplicates.StateStale] != 2 {
		t.Fatalf("after the retire: %v", got)
	}
	// a stale candidate is let go after its days, and not before
	clock.Advance(duplicates.PurgeAfter - time.Hour)
	w.apply(w.bySerial("SN-9", "192.0.2.90"))
	run()
	if got := states(); got[duplicates.StateStale] != 2 {
		t.Fatalf("too early: %v", got)
	}
	clock.Advance(2 * time.Hour)
	w.apply(w.bySerial("SN-8", "192.0.2.80"))
	run()
	if got := states(); len(got) != 0 {
		t.Fatalf("after the days: %v", got)
	}
}

// [REQ-1709]
// A type that has its limit of candidates keeps no new one and the state says so; the one it has is still kept up.
func TestATypeAtItsLimitOfCandidatesKeepsNoNewOne(t *testing.T) {
	w := newWorld(t)
	w.apply(w.bySerial("SN-1", "192.0.2.10"), w.byName("a.example.test", "192.0.2.10"), w.bySerial("SN-2", "192.0.2.20"), w.byName("b.example.test", "192.0.2.20"))
	store := duplicates.NewMemStore()
	if _, err := w.scanner(store, duplicates.Options{MaxPerType: 1}).Pass(w.ctx, w.kg.ID); err != nil {
		t.Fatal(err)
	}
	all, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 10)
	st, _ := store.State(w.ctx, w.kg.ID)
	if len(all) != 1 || len(st.CapReached) != 1 {
		t.Fatalf("candidates %+v state %+v", all, st)
	}
}

// [REQ-1709]
// A pass stops at its time after a chunk of changes and the next goes on from there; the whole is the same as a pass that was not cut.
func TestAPassThatRunsOutOfTimeGoesOnFromWhereItStopped(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < 4; i++ {
		w.apply(w.bySerial(fmt.Sprintf("SN-%d", i), fmt.Sprintf("192.0.2.%d", 10+i)), w.byName(fmt.Sprintf("h%d.example.test", i), fmt.Sprintf("192.0.2.%d", 10+i)))
	}
	store := duplicates.NewMemStore()
	// every look at the clock costs a second, and a pass may take one
	tick := &ticking{at: epoch()}
	sc := w.scanner(store, duplicates.Options{MaxTime: time.Second})
	sc.Clock = tick
	passes := 0
	for {
		res, err := sc.Pass(w.ctx, w.kg.ID)
		if err != nil {
			t.Fatal(err)
		}
		passes++
		if !res.More || passes > 20 {
			break
		}
	}
	all, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 10)
	if passes < 2 || len(all) != 4 {
		t.Fatalf("passes %d candidates %d", passes, len(all))
	}
}

type ticking struct{ at time.Time }

func (c *ticking) Now() time.Time { c.at = c.at.Add(time.Second); return c.at }

// [REQ-1709]
// A rescan judges the objects of the type again from the first one, in passes, and the candidates are those the incremental scan found.
func TestARescanJudgesTheObjectsOfATypeAgain(t *testing.T) {
	w := newWorld(t)
	w.apply(w.bySerial("SN-1", "192.0.2.10"), w.byName("a.example.test", "192.0.2.10"))
	store := duplicates.NewMemStore()
	if _, err := w.scanner(store, duplicates.Options{}).Pass(w.ctx, w.kg.ID); err != nil {
		t.Fatal(err)
	}
	// the candidate is lost (a person's mistake or a changed definition) and the rescan finds it again
	all, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{}, "", 10)
	if err := store.StaleExcept(w.ctx, w.kg.ID, all[0].A, nil, epoch()); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := w.scanner(store, duplicates.Options{}).Rescan(w.ctx, w.kg.ID); ok || err != nil {
		t.Fatalf("no rescan was asked for: %v %v", ok, err)
	}
	if err := store.AskRescan(w.ctx, w.kg.ID, "ot.physical_server"); err != nil {
		t.Fatal(err)
	}
	res, ok, err := w.scanner(store, duplicates.Options{MaxObjects: 1}).Rescan(w.ctx, w.kg.ID)
	if !ok || err != nil || !res.More || res.Seen != 1 {
		t.Fatalf("first rescan pass %+v %v %v", res, ok, err)
	}
	res, ok, err = w.scanner(store, duplicates.Options{}).Rescan(w.ctx, w.kg.ID)
	if !ok || err != nil || res.More {
		t.Fatalf("second rescan pass %+v %v %v", res, ok, err)
	}
	open, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{State: duplicates.StateOpen}, "", 10)
	st, _ := store.State(w.ctx, w.kg.ID)
	if len(open) != 1 || len(st.Rescans) != 0 {
		t.Fatalf("open %+v state %+v", open, st)
	}
}

// [REQ-1709]
// The sources of a candidate are those of the references of its two objects, and a filter finds it by either.
func TestACandidateKnowsTheSourcesOfItsTwoObjects(t *testing.T) {
	w := newWorld(t)
	a, b := w.bySerial("SN-1", "192.0.2.10"), w.byName("a.example.test", "192.0.2.10")
	a.SourceRefs, b.SourceRefs = []string{"src-a/servers/SN-1"}, []string{"src-b/hosts/a"}
	w.apply(a, b)
	store := duplicates.NewMemStore()
	if _, err := w.scanner(store, duplicates.Options{}).Pass(w.ctx, w.kg.ID); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"src-a", "src-b"} {
		got, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{Source: src}, "", 10)
		if len(got) != 1 || len(got[0].Sources) != 2 {
			t.Fatalf("source %s: %+v", src, got)
		}
	}
	if got, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{Source: "src-c"}, "", 10); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	if got, _ := store.List(w.ctx, w.kg.ID, duplicates.Filter{Evidence: "management_address"}, "", 10); len(got) != 1 {
		t.Fatalf("%+v", got)
	}
}
