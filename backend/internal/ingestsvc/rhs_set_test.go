package ingestsvc_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of a run and the definition set it takes (ADR-0156). The sets, the rows and the names are made up. Every helper and type they
// add starts with rhs; the types declare no method of a name another test file of this folder declares or calls.

// rhsHeld are the sources of the env as a server's are: every setup is of the set the test gives, and a KG is brought to it by the function
// the test gives (nil brings nothing).
type rhsHeld struct {
	*svcSources
	rhsMu   sync.Mutex
	set     ingestsvc.Definitions
	bring   func(ctx context.Context, kg graph.KGID) error
	brought int
}

func (h *rhsHeld) DefinitionsOf(ingestsvc.Setup) ingestsvc.Definitions {
	h.rhsMu.Lock()
	defer h.rhsMu.Unlock()
	return h.set
}

func (h *rhsHeld) Bring(ctx context.Context, _ ingestsvc.Setup, kg graph.KGID) error {
	h.rhsMu.Lock()
	h.brought++
	bring := h.bring
	h.rhsMu.Unlock()
	if bring == nil {
		return nil
	}
	return bring(ctx, kg)
}

// rhsSet is a made-up effective hash of the set no.
func rhsSet(t *testing.T, no int64) ingestsvc.Definitions {
	t.Helper()
	h, err := kernel.ContentHash([]any{"rhs", no})
	if err != nil {
		t.Fatal(err)
	}
	return ingestsvc.Definitions{No: no, Hash: h}
}

// rhsSources makes the sources of the env held ones of the set, and gives them.
func rhsSources(e *svcEnv, set ingestsvc.Definitions) *rhsHeld {
	return &rhsHeld{svcSources: e.src, set: set}
}

// rhsMove moves the KG to the set of the model under a lease of its own, as a server's following does.
func rhsMove(ctx context.Context, st *pgstore.Store, kg graph.KGID, set ingestsvc.Definitions, reg *model.Registry) error {
	lease, err := st.AcquireLease(ctx, graph.LeaseRequest{KG: kg, Owner: "rhs-move", Semantic: ingestsvc.Semantic, TTL: time.Minute, Now: svcT0})
	if err != nil {
		return err
	}
	_, err = st.AdoptDefinitions(ctx, graph.AdoptRequest{KG: kg, Lease: lease, SetNo: set.No, SetHash: set.Hash, ModelHash: reg.Hash(),
		Cause: graph.DefinitionsFollow, Now: svcT0})
	if rerr := st.ReleaseLease(ctx, lease); err == nil {
		err = rerr
	}
	return err
}

// rhsLastVersion is the set the last version of the KG carries.
func rhsLastVersion(t *testing.T, st graph.Store, kg graph.KGID) kernel.Hash {
	t.Helper()
	vs, err := st.Versions(context.Background(), kg)
	if err != nil || len(vs) == 0 {
		t.Fatalf("the versions of the KG: %d %v", len(vs), err)
	}
	return vs[len(vs)-1].DefinitionSetHash
}

// rhsOrg is the standard model with an organization property on the physical server.
func rhsOrg(t *testing.T) *model.Registry {
	t.Helper()
	defs, err := model.StandardDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	id, err := kernel.ParseID[model.PropertyKind]("pr.org.physical_server.rhs_team")
	if err != nil {
		t.Fatal(err)
	}
	vt, err := kernel.ParseID[model.ValueTypeKind]("vt.string")
	if err != nil {
		t.Fatal(err)
	}
	p := model.Property{ID: id, AttrNo: model.OrgNumberBase, Name: "org.rhs_team", ValueType: vt, ChangeClass: model.ChangeSlow}
	org, errs := model.ComposeRegistry(defs, []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{p})})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	return org
}

// [REQ-795] [REQ-794]
// A start whose definitions have organization properties is not refused any more (ADR-0156 takes back the refusal of ADR-0139): the KG
// main is made with the effective hash of the set of the run and writes with that set from its first change (its record says so), the
// run reads its organization property into the KG, and the record of the run keeps the number and the effective hash of the set.
func TestRhsAStartOnAModelWithOrgPropertiesMakesMainOfItsSetAndKeepsTheSet(t *testing.T) {
	pgconn.TestInParallel(t)
	dsn := pgconn.NewMigratedTestDatabase(t)
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	e := svcOn(t, dsn, reg)
	org := rhsOrg(t)
	set := rhsSet(t, 2)
	base, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	if err != nil {
		t.Fatal(err)
	}
	held, err := pgstore.Open(e.ctx, pgstore.Config{DSN: dsn, Models: func(h kernel.Hash) (pgstore.SchemaModel, error) {
		m, err := base(h)
		m.Registry, m.DefinitionSet, m.DefinitionSetNo = org, set.Hash, set.No
		return m, err
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	src, _ := svcSmallSource("src_o")
	mapping := `{"feeds":[{"id":"f_src_o","dataset":"ds_src_o","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
	  "attributes":[{"attribute":"serial_number","column":"serial"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"name","column":"asset_id"},
	    {"attribute":"org.rhs_team","column":"asset_id"}],
	  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`
	e.src.svcAdd(svcPlan(t, org, src, mapping), svcSmallRows("src_o"))
	e.src.mu.Lock()
	e.src.reg = org
	e.src.mu.Unlock()
	sources := rhsSources(e, set)
	s, _ := e.svcService("srv-o", func(c *ingestsvc.Config) { c.KGs, c.Sources = held, sources })
	no, err := s.Start(e.ctx, graph.MainAlias, "src_o", nil)
	if err != nil {
		t.Fatalf("a start on a model with organization properties: %v", err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	kg, err := held.GetKG(e.ctx, graph.MainAlias)
	if err != nil || kg.DefinitionSetHash != set.Hash {
		t.Fatalf("the KG main: %+v %v", kg, err)
	}
	events, err := held.DefinitionEvents(e.ctx, kg.ID)
	if err != nil || len(events) != 1 || events[0].SetNo != set.No || events[0].SetHash != set.Hash || events[0].ModelHash != org.Hash() || events[0].FromSeq != 1 {
		t.Fatalf("the KG says the set it is made with: %+v %v", events, err)
	}
	table := fmt.Sprintf("s_%d.t_%d", e.svcInt(`SELECT kg_no FROM kg_catalog WHERE kg_id = $1`, kg.ID.String()), rhsTypeNo(t, org, "PhysicalServer"))
	if n := e.svcInt(`SELECT count(*) FROM `+table+` WHERE doc ? $1`, fmt.Sprint(model.OrgNumberBase)); n != 2 {
		t.Errorf("%d servers have a value of the organization property, not 2", n)
	}
	run, err := s.Get(e.ctx, no)
	if err != nil || run.Definitions != set {
		t.Fatalf("the run keeps the set it took: %+v %v", run.Definitions, err)
	}
	if rhsLastVersion(t, held, kg.ID) != set.Hash {
		t.Errorf("the version of the run carries %s, not its set", rhsLastVersion(t, held, kg.ID))
	}
	if sources.brought != 1 {
		t.Errorf("the KG was brought %d times, not once at the open", sources.brought)
	}
}

// rhsTypeNo is the number of the object type of the name.
func rhsTypeNo(t *testing.T, reg *model.Registry, name string) int {
	t.Helper()
	ot, ok := reg.ObjectTypeByName(name)
	if !ok {
		t.Fatalf("no object type %s", name)
	}
	return ot.TypeNo
}

// [REQ-795]
// The lease of a run asks for the set of the run. A KG that cannot be brought when the run is opened (another holds its lease) is left as
// it is and the run is opened; its lease is then refused for the definitions, the KG is brought once and the lease asked for once more, so
// that the run applies with its set and its version carries it.
func TestRhsTheLeaseOfARunAsksForItsSetAndBringsTheKGOnceWhenRefused(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("src_l")
	set := rhsSet(t, 3)
	sources := rhsSources(e, set)
	calls := 0
	sources.bring = func(ctx context.Context, kg graph.KGID) error {
		calls++
		if calls == 1 {
			return kernel.Errorf(graph.CodeLeaseHeld, "a run applies to the KG")
		}
		return rhsMove(ctx, e.kgs, kg, set, e.reg)
	}
	s, _ := e.svcService("srv-l", func(c *ingestsvc.Config) { c.Sources = sources })
	no, err := s.Start(e.ctx, "svc", "src_l", nil)
	if err != nil {
		t.Fatalf("a start whose KG cannot be brought yet: %v", err)
	}
	if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	if calls != 2 {
		t.Errorf("the KG was brought %d times, not at the open and once at the lease", calls)
	}
	if rhsLastVersion(t, e.kgs, e.kg.ID) != set.Hash {
		t.Errorf("the version of the run carries %s, not its set", rhsLastVersion(t, e.kgs, e.kg.ID))
	}
	if again, err := s.Start(e.ctx, "svc", "src_l", nil); err != nil || e.svcAwait(again).res.End.Stage != ingest.RunSucceeded || calls != 3 {
		t.Fatalf("a run on the KG that writes with its set: %v, brought %d", err, calls)
	}
}

// [REQ-795]
// A KG that writes with a set ahead of the run's refuses the start before a run is opened, as a setting, and so does one that cannot be
// brought; a refusal of the record of runs refuses it too. A run whose KG cannot be brought when its lease is refused ends as failed (config)
// with the code and the words of what to do next; one whose KG stays held is left where it is after the waits of its lease.
func TestRhsAStartOrARunWhoseKGCannotBeBroughtIsRefusedOrEnded(t *testing.T) {
	e := svcOpen(t)
	e.svcDefineSmall("src_r")
	sources := rhsSources(e, rhsSet(t, 4))
	fail := &svcFailStore{Store: e.store, fail: map[string]error{}}
	s, _ := e.svcService("srv-r", func(c *ingestsvc.Config) {
		c.Sources, c.Store = sources, fail
		c.Wait = ingest.FlowWait{Interval: time.Millisecond, Tries: 2}
	})
	for _, code := range []kernel.Code{ingest.CodeKGDefinitionsAhead, ingest.CodeKGDefinitionsNotMoved} {
		sources.bring = func(context.Context, graph.KGID) error { return kernel.Errorf(code, "the KG %s", code) }
		if _, err := s.Start(e.ctx, "svc", "src_r", nil); !svcCodeIs(err, code) || ingestsvc.ClassOf(err) != ingest.EndConfig {
			t.Errorf("a start whose KG is %s: %v", code, err)
		}
	}
	sources.bring = nil
	fail.svcFail("ListRuns", 0, svcBroken)
	if _, err := s.Start(e.ctx, "svc", "src_r", nil); err != svcBroken {
		t.Errorf("a start whose runs of the KG cannot be read: %v", err)
	}
	fail.svcFail("ListRuns", 0, nil)
	if n := e.svcInt(`SELECT count(*) FROM sync_run`); n != 0 {
		t.Fatalf("%d runs were opened by refused starts", n)
	}

	at := 0
	sources.bring = func(context.Context, graph.KGID) error {
		at++
		if at == 1 {
			return nil
		}
		return kernel.Errorf(ingest.CodeKGDefinitionsNotMoved, "the KG cannot hold the model")
	}
	no, err := s.Start(e.ctx, "svc", "src_r", nil)
	if err != nil {
		t.Fatal(err)
	}
	d := e.svcAwait(no)
	run, err := s.Get(e.ctx, no)
	if err != nil || d.res.End.Stage != ingest.RunFailed || run.End.Class != string(ingest.EndConfig) || run.End.Code != string(ingest.CodeKGDefinitionsNotMoved) ||
		!strings.Contains(run.End.Reason, "could not be brought") {
		t.Fatalf("a run whose KG cannot be brought: %+v %+v %v", d.res, run.End, err)
	}

	sources.bring = func(context.Context, graph.KGID) error { return kernel.Errorf(graph.CodeLeaseHeld, "held") }
	no, err = s.Start(e.ctx, "svc", "src_r", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(no); d.res.Left != ingest.LeftKGLease {
		t.Fatalf("a run whose KG stays held: %+v %v", d.res, d.err)
	}
}

// [REQ-795]
// The KG does not move while a run of another set is not over (ADR-0156): a run of the set D-1 that is receiving goes to its end with D-1,
// and its version carries it, while a run of D-2 opened meanwhile leaves the KG as it is; once the first is over, the second brings the KG
// to D-2 when its lease is refused, and its version carries D-2. The runs of a KG are read a page at a time.
func TestRhsTheKGDoesNotMoveWhileARunOfAnotherSetIsNotOver(t *testing.T) {
	e := svcOpen(t)
	ra := e.svcDefineSmall("src_a")
	e.svcDefineSmall("src_b")
	one, two := rhsSet(t, 1), rhsSet(t, 2)
	gate := ra.svcHold()
	first := rhsSources(e, one)
	first.bring = func(ctx context.Context, kg graph.KGID) error { return rhsMove(ctx, e.kgs, kg, one, e.reg) }
	sa, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Sources = first })
	a, err := sa.Start(e.ctx, "svc", "src_a", nil)
	if err != nil {
		t.Fatal(err)
	}
	<-ra.entered
	second := rhsSources(e, two)
	second.bring = func(ctx context.Context, kg graph.KGID) error { return rhsMove(ctx, e.kgs, kg, two, e.reg) }
	sb, _ := e.svcService("srv-b", func(c *ingestsvc.Config) { c.Sources = second })
	b, err := sb.Start(e.ctx, "svc", "src_b", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ingestsvc.RunWithOtherSet(e.ctx, e.store, e.kg.ID, two.Hash, b); err != nil || got != a {
		t.Fatalf("the run of another set: %d %v, want %d", got, err, a)
	}
	if kg, err := e.kgs.GetKG(e.ctx, "svc"); err != nil || kg.DefinitionSetHash != one.Hash || second.brought != 0 {
		t.Fatalf("the KG moved while a run of another set was not over: %s %v, brought %d", kg.DefinitionSetHash, err, second.brought)
	}
	close(gate)
	if d := e.svcAwait(a); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run of D-1: %+v %v", d.res, d.err)
	}
	afterA, err := e.kgs.Versions(e.ctx, e.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(b); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run of D-2: %+v %v", d.res, d.err)
	}
	all, err := e.kgs.Versions(e.ctx, e.kg.ID)
	if err != nil || len(afterA) == 0 || len(all) <= len(afterA) {
		t.Fatalf("the versions: %d then %d, %v", len(afterA), len(all), err)
	}
	if afterA[len(afterA)-1].DefinitionSetHash != one.Hash && all[len(afterA)-1].DefinitionSetHash != one.Hash {
		t.Errorf("the version of the run of D-1 does not carry D-1")
	}
	if all[len(all)-1].DefinitionSetHash != two.Hash || second.brought != 1 {
		t.Errorf("the version of the run of D-2 carries %s, brought %d", all[len(all)-1].DefinitionSetHash, second.brought)
	}

	// more runs that are not over than a page holds: the one of another set is found on the second page
	e.svcExec(`WITH s AS (INSERT INTO source_state (kg_id, source_id) SELECT $1, 'src_rhs_' || g FROM generate_series(1, $2::int) g RETURNING src_no),
		r AS (INSERT INTO sync_run (kg_id, src_no, stage, owner, attempt, lease_until) SELECT $1, src_no, 'receiving', 'rhs-elsewhere', 1, now() + interval '1 hour'
		FROM s ORDER BY src_no RETURNING run_no)
		INSERT INTO sync_run_definitions (run_no, definition_set_no, definition_set_hash) SELECT run_no, 2, $3 FROM r`, e.kg.ID.String(), ingest.MaxRunListLimit+1, two.Hash[:])
	if got, err := ingestsvc.RunWithOtherSet(e.ctx, e.store, e.kg.ID, two.Hash, 0); err != nil || got != 0 {
		t.Fatalf("runs of the same set: %d %v", got, err)
	}
	low := e.svcInt(`SELECT min(run_no) FROM sync_run_definitions WHERE definition_set_no = 2 AND run_no > $1`, b)
	e.svcExec(`UPDATE sync_run_definitions SET definition_set_no = 1, definition_set_hash = $2 WHERE run_no = $1`, low, one.Hash[:])
	if got, err := ingestsvc.RunWithOtherSet(e.ctx, e.store, e.kg.ID, two.Hash, 0); err != nil || got != low {
		t.Fatalf("the run of another set on the second page: %d %v, want %d", got, err, low)
	}
}
