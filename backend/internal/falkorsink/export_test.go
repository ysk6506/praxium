package falkorsink_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/memstore"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// memCursors keeps the states in memory, as the database does.
type memCursors struct {
	mu sync.Mutex
	m  map[string]graph.ExportState
}

func (c *memCursors) ExportState(_ context.Context, kg graph.KGID, target string) (graph.ExportState, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.m[kg.String()+target]
	return s, ok, nil
}

func (c *memCursors) KeepExport(_ context.Context, kg graph.KGID, target string, s graph.ExportState) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]graph.ExportState{}
	}
	c.m[kg.String()+target] = s
	return nil
}

// rig is a KG of the fixture in a store with history, a fake FalkorDB and an exporter between them.
type rig struct {
	t     *testing.T
	ctx   context.Context
	fake  *falkorsink.Fake
	fx    *graph.Fixture
	store *memstore.Store
	kg    graph.KG
	a     *graph.Applier
	lease graph.Lease
	ex    *falkorsink.Exporter
	cur   *memCursors
}

func newRig(t *testing.T) *rig {
	t.Helper()
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	r := &rig{t: t, ctx: context.Background(), fx: fx, store: memstore.New(), fake: falkorsink.NewFake(t, "", "pw-for-the-test"), cur: &memCursors{}}
	if r.kg, err = graph.NewTestKG(r.ctx, r.store, fx.Reg, ids, clock, graph.KGSpec{Name: "main", Role: graph.RoleProduction}); err != nil {
		t.Fatal(err)
	}
	if r.a, err = graph.NewApplier(r.store, fx.Reg, graph.NewTestKeyProvider("k"), clock, ids, graph.Options{Semantic: 1}); err != nil {
		t.Fatal(err)
	}
	if r.lease, err = r.a.Acquire(r.ctx, r.kg.ID); err != nil {
		t.Fatal(err)
	}
	cfg := falkorsink.Config{Addr: r.fake.Addr(), Password: "pw-for-the-test", Timeout: 5 * time.Second}
	r.ex = &falkorsink.Exporter{Source: r.store, Cursors: r.cur, Registry: func() *model.Registry { return fx.Reg }, Target: "falkordb:test", Clock: clock,
		Dial: func(ctx context.Context) (falkorsink.Runner, error) { return falkorsink.Dial(ctx, cfg) }, BatchSize: 3}
	return r
}

func (r *rig) apply(b graph.Batch) {
	r.t.Helper()
	if _, err := r.a.Apply(r.ctx, r.kg.ID, r.lease, b); err != nil {
		r.t.Fatalf("apply: %v", err)
	}
}

func (r *rig) sync(full bool) (graph.ExportState, error) {
	r.t.Helper()
	return r.ex.Sync(r.ctx, r.kg, "praxium_main", full)
}

func (r *rig) queries() int {
	n := 0
	for _, c := range r.fake.Log() {
		if strings.HasPrefix(c, "GRAPH.QUERY") {
			n++
		}
	}
	return n
}

func (r *rig) must(full bool) graph.ExportState {
	r.t.Helper()
	out, err := r.sync(full)
	if err != nil {
		r.t.Fatalf("sync: %v", err)
	}
	return out
}

const powerName = "power_state"

// A KG goes into a graph whole the first time: an object is a node of the label of its type with its id, its name and its values, a
// volatile value included; a link is a relationship of the link type from the source to the target; the cursor keeps where the copy is.
//
// [REQ-460] [REQ-462]
func TestTheKGGoesIntoTheGraphWhole(t *testing.T) {
	r := newRig(t)
	r.apply(r.fx.World(1, 2, 2)) // 1 site, 2 racks, 4 servers: 7 objects, 6 links
	out := r.must(false)
	nodes, rels := r.fake.Nodes("praxium_main"), r.fake.Rels("praxium_main")
	if !out.OK || !out.Full || !out.Loaded || out.Nodes != 7 || out.Relations != 6 || len(nodes) != 7 || len(rels) != 6 {
		t.Fatalf("outcome %+v, %d nodes, %d relationships", out, len(nodes), len(rels))
	}
	server := r.fx.ServerID("SN-000000")
	n := nodes[server.String()]
	if n.Label != "PhysicalServer" || n.Props["praxium_id"] != server.String() || n.Props["praxium_name"] != "Server SN-000000" || n.Props["model"] != "M1" {
		t.Fatalf("the node of a server is %+v", n)
	}
	if p, ok := n.Props[powerName]; !ok {
		t.Fatalf("the volatile value is not there: %+v", n.Props)
	} else if p != "on" {
		t.Fatalf("power is %v", p)
	}
	rack := r.fx.RackID(r.fx.SiteID("S00"), "R00")
	rel := rels[r.fx.MountedInID(server, rack).String()]
	if rel.Type != "MOUNTED_IN" || rel.Src != server.String() || rel.Dst != rack.String() || rel.Props["praxium_id"] == nil {
		t.Fatalf("the relationship of a mount is %+v", rel)
	}
	if st, _, _ := r.cur.ExportState(r.ctx, r.kg.ID, "falkordb:test/praxium_main"); !st.Loaded || st.Seq == 0 || st.Generation != 1 || st.Graph != "praxium_main" {
		t.Fatalf("the cursor is %+v", st)
	}
	if line := falkorsink.Line(out); !strings.Contains(line, "falkordb: ok graph=praxium_main whole nodes=7 relationships=6") {
		t.Fatalf("the line is %q", line)
	}
	if got := strings.Join(r.fake.Log(), "\n"); strings.Contains(got, "pw-for-the-test") {
		t.Fatal("the password is in what the server received besides AUTH")
	}
}

// The next copy writes only what changed: nothing when nothing did, one node for a changed value or a changed volatile value, and a retired
// object goes with its relationships while the others stay.
//
// [REQ-463]
func TestTheNextCopyWritesOnlyWhatChanged(t *testing.T) {
	r := newRig(t)
	r.apply(r.fx.World(1, 2, 2))
	r.must(false)
	before := r.queries()
	if out := r.must(false); !out.OK || out.Full || out.Nodes+out.Relations+out.Removed != 0 || r.queries() != before {
		t.Fatalf("nothing changed, yet %+v and %d queries more", out, r.queries()-before)
	}
	server := r.fx.ServerID("SN-000000")
	r.apply(graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", Objects: []graph.ObjectUpsert{r.fx.Server("SN-000000", "M2")}})
	out := r.must(false)
	if out.Full || out.Nodes != 1 || out.Relations != 0 || out.Removed != 0 || r.fake.Nodes("praxium_main")[server.String()].Props["model"] != "M2" {
		t.Fatalf("a changed value: %+v", out)
	}
	r.apply(graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", Volatile: []graph.VolatileWrite{r.fx.Power(server, "off", "2030-01-02T00:00:00Z")}})
	if out := r.must(false); out.Nodes != 1 || r.fake.Nodes("praxium_main")[server.String()].Props[powerName] != "off" {
		t.Fatalf("a changed volatile value: %+v %v", out, r.fake.Nodes("praxium_main")[server.String()].Props)
	}
	rack := r.fx.RackID(r.fx.SiteID("S00"), "R00")
	r.apply(graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", RetireObjects: []graph.ObjectID{server}, RetireLinks: []graph.LinkID{r.fx.MountedInID(server, rack)}})
	out = r.must(false)
	nodes, rels := r.fake.Nodes("praxium_main"), r.fake.Rels("praxium_main")
	if _, there := nodes[server.String()]; there || len(nodes) != 6 || len(rels) != 5 || out.Removed < 1 || out.Full {
		t.Fatalf("a retired object stays in the graph: %+v, %d nodes, %d relationships", out, len(nodes), len(rels))
	}
	r.apply(graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", RetireLinks: []graph.LinkID{r.fx.MountedInID(r.fx.ServerID("SN-000001"), rack)}})
	if out := r.must(false); out.Removed != 1 || len(r.fake.Rels("praxium_main")) != 4 || len(r.fake.Nodes("praxium_main")) != 6 {
		t.Fatalf("a retired link: %+v", out)
	}
}

// A copy that fails leaves the KG applied, keeps the cursor where it was and says why; the next copy catches up, and a whole load can be asked
// for and makes the graph again from the KG.
//
// [REQ-464]
func TestAFailedCopyIsCaughtUpByTheNextOne(t *testing.T) {
	r := newRig(t)
	r.apply(r.fx.World(1, 1, 2))
	fail := true
	r.fake.SetFault(func(args []string) string {
		if fail && args[0] == "GRAPH.QUERY" && strings.Contains(args[2], "MERGE") {
			return "ERR Out of memory"
		}
		return ""
	})
	out, err := r.sync(false)
	if err == nil || out.OK || out.Loaded || out.Code != string(falkorsink.CodeQuery) || !strings.Contains(falkorsink.Line(out), "code=falkordb_query_failed") {
		t.Fatalf("the first copy must fail and not be loaded: %+v %v", out, err)
	}
	fail = false
	out = r.must(false)
	if !out.OK || !out.Full || len(r.fake.Nodes("praxium_main")) != 4 {
		t.Fatalf("the next copy must load whole: %+v", out)
	}
	seq := out.Seq
	server := r.fx.ServerID("SN-000000")
	r.apply(graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", Objects: []graph.ObjectUpsert{r.fx.Server("SN-000000", "M9")}})
	fail = true
	if out, err := r.sync(false); err == nil || out.OK || out.Seq != seq || !out.Loaded {
		t.Fatalf("a failed catch-up keeps the cursor: %+v %v", out, err)
	}
	if r.fake.Nodes("praxium_main")[server.String()].Props["model"] == "M9" {
		t.Fatal("the failed copy wrote")
	}
	fail = false
	if out := r.must(false); !out.OK || out.Full || r.fake.Nodes("praxium_main")[server.String()].Props["model"] != "M9" {
		t.Fatalf("the next copy must catch up: %+v", out)
	}
	if out := r.must(true); !out.Full || !out.OK || len(r.fake.Nodes("praxium_main")) != 4 || len(r.fake.Rels("praxium_main")) != 3 {
		t.Fatalf("a whole load that is asked for: %+v", out)
	}
	if log := strings.Join(r.fake.Log(), "\n"); !strings.Contains(log, "GRAPH.DELETE praxium_main") {
		t.Fatal("a whole load makes the graph again")
	}
}

// A refused connection is a failure of the copy with a code and no panic, and the state says so.
//
// [REQ-464]
func TestACopyToAServerThatIsNotThereFailsWithACode(t *testing.T) {
	r := newRig(t)
	r.apply(r.fx.World(1, 1, 1))
	r.ex.Dial = func(ctx context.Context) (falkorsink.Runner, error) {
		return falkorsink.Dial(ctx, falkorsink.Config{Addr: "127.0.0.1:1", Timeout: time.Second})
	}
	out, err := r.sync(false)
	if err == nil || out.OK || out.Code != string(falkorsink.CodeUnreachable) {
		t.Fatalf("%+v %v", out, err)
	}
	if st, ok, _ := r.cur.ExportState(r.ctx, r.kg.ID, "falkordb:test/praxium_main"); !ok || st.OK || st.Code != string(falkorsink.CodeUnreachable) {
		t.Fatalf("the state kept is %+v", st)
	}
}

// A whole load that does not finish leaves a graph that holds part of the KG, and the next try does not catch up over it: the cursor says the graph holds
// nothing whole from the moment the load begins, so the next try loads whole and the half graph is never marked as complete. While it is half made the
// graph has no meta node, which the reads of the graph ask for (ADR-0212).
//
// [REQ-1194]
func TestAWholeLoadThatFailsHalfWayIsFollowedByAWholeLoadAndNeverByACatchUp(t *testing.T) {
	r := newRig(t)
	r.apply(r.fx.World(1, 2, 2))
	r.must(false)
	nodes0, rels0 := len(r.fake.Nodes("praxium_main")), len(r.fake.Rels("praxium_main"))
	r.apply(graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", Objects: []graph.ObjectUpsert{r.fx.Server("SN-000000", "M2")}})
	hasMeta := func() bool {
		cli, err := falkorsink.Dial(r.ctx, falkorsink.Config{Addr: r.fake.Addr(), Password: "pw-for-the-test", Timeout: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cli.Close() }()
		_, found, err := cli.MetaRead(r.ctx, "praxium_main")
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	if !hasMeta() {
		t.Fatal("a loaded graph has no meta node")
	}

	// the load fails after the first batch of nodes
	merges := 0
	failing := true
	r.fake.SetFault(func(args []string) string {
		if failing && args[0] == "GRAPH.QUERY" && strings.Contains(args[2], "MERGE") {
			if merges++; merges > 1 {
				return "ERR Out of memory"
			}
		}
		return ""
	})
	out, err := r.sync(true)
	if err == nil || out.OK || out.Loaded || out.Seq != 0 {
		t.Fatalf("a whole load that fails: %+v %v", out, err)
	}
	if st, ok, _ := r.cur.ExportState(r.ctx, r.kg.ID, "falkordb:test/praxium_main"); !ok || st.Loaded || st.OK {
		t.Fatalf("the cursor after the failed load: %+v", st)
	}
	if hasMeta() {
		t.Fatal("a graph that is half made says it is whole")
	}
	if n := len(r.fake.Nodes("praxium_main")); n == nodes0 {
		t.Fatalf("the failure did not leave a half graph (%d nodes)", n)
	}

	// the next try, asked for nothing special, loads whole
	failing = false
	out = r.must(false)
	if !out.OK || !out.Full || !hasMeta() || len(r.fake.Nodes("praxium_main")) != nodes0 || len(r.fake.Rels("praxium_main")) != rels0 {
		t.Fatalf("the try after the failure: %+v, %d nodes, %d relationships (wanted %d and %d)", out, len(r.fake.Nodes("praxium_main")), len(r.fake.Rels("praxium_main")), nodes0, rels0)
	}
	if r.fake.Nodes("praxium_main")[r.fx.ServerID("SN-000000").String()].Props["model"] != "M2" {
		t.Error("the whole load did not carry the change that came meanwhile")
	}

	// the server going down in the middle is the same: the mark is made before the graph is deleted
	r.fake.SetFault(func(args []string) string {
		if args[0] == "GRAPH.DELETE" {
			return "ERR connection lost"
		}
		return ""
	})
	if out, err := r.sync(true); err == nil || out.Loaded {
		t.Fatalf("a load that cannot delete the graph: %+v %v", out, err)
	}
	r.fake.SetFault(nil)
	if out := r.must(false); !out.Full || !out.OK {
		t.Fatalf("the try after a load that was cut: %+v", out)
	}
}
