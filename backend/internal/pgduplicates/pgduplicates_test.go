package pgduplicates_test

import (
	"context"
	"database/sql"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgduplicates"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

const (
	attrAddress  = 29
	attrHostname = 202
	attrUUID     = 201
)

// rig is a KG on PostgreSQL with the standard model, a pool for the unit, and the applier that writes it.
type rig struct {
	t     *testing.T
	ctx   context.Context
	fx    *graph.Fixture
	st    *pgstore.Store
	pool  *pgconn.Pool
	db    *sql.DB
	kg    graph.KG
	app   *graph.Applier
	lease graph.Lease
}

func newRig(t *testing.T) *rig {
	t.Helper()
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
	dsn, kg := pgstore.NewTestDatabaseWithKG(t, false, graph.KG{ID: id, Name: "dup", Role: graph.RoleTest, State: graph.StateBuilding,
		DefinitionSetHash: fx.Reg.Hash(), CreatedAt: time.Unix(1000, 0)}, "", nil)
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
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	r := &rig{t: t, ctx: ctx, fx: fx, st: st, pool: pool, db: db, kg: kg}
	if r.app, err = graph.NewApplier(st, fx.Reg, graph.NewTestKeyProvider("dup"), clock, ids, graph.Options{Semantic: 1}); err != nil {
		t.Fatal(err)
	}
	if r.lease, err = r.app.Acquire(ctx, kg.ID); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) apply(objs ...graph.ObjectUpsert) {
	r.t.Helper()
	if _, err := r.app.Apply(r.ctx, r.kg.ID, r.lease, graph.Batch{Objects: objs}); err != nil {
		r.t.Fatal(err)
	}
}

func str(v string) graph.Attr {
	return graph.Attr{Value: v, Grade: model.GradeFact, Basis: model.BasisConfigured}
}

func (r *rig) attrNo(id string) int {
	pid, err := kernel.ParseID[model.PropertyKind](id)
	if err != nil {
		r.t.Fatal(err)
	}
	ref, ok := r.fx.Reg.Property(pid)
	if !ok {
		r.t.Fatalf("no property %s", id)
	}
	return ref.Property.AttrNo
}

func (r *rig) bySerial(serial, address string) graph.ObjectUpsert {
	u := r.fx.Server(serial, "")
	u.Attrs = map[int]graph.Attr{attrAddress: str(address), r.attrNo("pr.serialized.manufacturer"): str("ACME"), r.attrNo("pr.serialized.serial_number"): str(serial)}
	return u
}

func (r *rig) byName(host, address string) graph.ObjectUpsert {
	u := r.fx.Server("x", "")
	u.Name = host
	u.Key = []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.physical_server.system_uuid", Value: "uuid-" + host}}
	u.Attrs = map[int]graph.Attr{attrAddress: str(address), attrHostname: str(host), attrUUID: str("uuid-" + host)}
	return u
}

func (r *rig) scanner(ix duplicates.Index, store duplicates.Store) *duplicates.Scanner {
	return &duplicates.Scanner{Reg: r.fx.Reg, Reader: r.st, Feed: r.st, Index: ix, Store: store, Opts: duplicates.Options{MaxBlock: 5}}
}

func (r *rig) pgIndex() *pgduplicates.Index {
	return pgduplicates.NewIndex(r.pool, r.kg.ID, func() *model.Registry { return r.fx.Reg })
}

// [REQ-1709]
// The scan with the index of the tables and the store of the database finds the same candidates as the scan with the index of a snapshot and the store in
// memory: the lookups by name, by identifier and by value come out the same.
func TestTheScanOnTheDatabaseFindsWhatTheScanInMemoryFinds(t *testing.T) {
	r := newRig(t)
	r.apply(r.bySerial("SN-1", "192.0.2.10"), r.byName("srv-1.example.test", "192.0.2.10"), r.bySerial("SN-2", "192.0.2.10"), r.bySerial("SN-3", "192.0.2.77"))
	snap, err := r.st.Snapshot(r.ctx, graph.ReadPoint{KG: r.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	mix, err := duplicates.BuildSnapshotIndex(r.ctx, r.fx.Reg, snap)
	if err != nil {
		t.Fatal(err)
	}
	mem, pg := duplicates.NewMemStore(), pgduplicates.NewStore(r.pool)
	want, err := r.scanner(mix, mem).Pass(r.ctx, r.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.scanner(r.pgIndex(), pg).Pass(r.ctx, r.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Seen != want.Seen || got.Candidates != want.Candidates || got.Conflicts != want.Conflicts || want.Candidates == 0 {
		t.Fatalf("on the database %+v, in memory %+v", got, want)
	}
	a, _ := mem.List(r.ctx, r.kg.ID, duplicates.Filter{}, "", 50)
	b, err := pg.List(r.ctx, r.kg.ID, duplicates.Filter{}, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != len(b) || len(a) != 2 {
		t.Fatalf("candidates in memory %d, on the database %d", len(a), len(b))
	}
	for i := range a {
		a[i].StaleAt, b[i].StaleAt = time.Time{}, time.Time{}
		if !reflect.DeepEqual(a[i], b[i]) {
			t.Fatalf("candidate %d differs:\n%+v\n%+v", i, a[i], b[i])
		}
	}
	// no value is kept, only its hash
	var stored string
	if err := r.db.QueryRowContext(r.ctx, `SELECT string_agg(evidence::text || sources::text, '') FROM dup_candidate`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "192.0.2") || strings.Contains(stored, "example.test") {
		t.Fatalf("the table keeps a value: %s", stored)
	}
	// an object of a candidate goes: the next pass makes the candidate stale on both
	if _, err := r.app.Apply(r.ctx, r.kg.ID, r.lease, graph.Batch{RetireObjects: []graph.ObjectID{a[0].A}}); err != nil {
		t.Fatal(err)
	}
	for _, run := range []*duplicates.Scanner{r.scanner(mix, mem), r.scanner(r.pgIndex(), pg)} {
		if _, err := run.Pass(r.ctx, r.kg.ID); err != nil {
			t.Fatal(err)
		}
	}
	for name, store := range map[string]duplicates.Store{"in memory": mem, "on the database": pg} {
		stale, err := store.List(r.ctx, r.kg.ID, duplicates.Filter{State: duplicates.StateStale}, "", 50)
		if err != nil || len(stale) == 0 || !slices.ContainsFunc(stale, func(c duplicates.Candidate) bool { return c.ID == a[0].ID }) {
			t.Fatalf("%s: stale candidates %+v, %v", name, stale, err)
		}
	}
}

// [REQ-1709]
// The store keeps a candidate by its pair, keeps what was decided, stales what lost its evidence, purges what is old, and answers as the store in memory does.
func TestTheStoreOfTheDatabaseAnswersAsTheStoreInMemoryDoes(t *testing.T) {
	r := newRig(t)
	ctx, kg := r.ctx, r.kg.ID
	pg, mem := duplicates.Store(pgduplicates.NewStore(r.pool)), duplicates.Store(duplicates.NewMemStore())
	ids := []graph.ObjectID{r.fx.ServerID("A"), r.fx.ServerID("B"), r.fx.ServerID("C")}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	a, b, c := ids[0], ids[1], ids[2]
	at := time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC)
	mk := func(x, y graph.ObjectID, score float64, src string) duplicates.Candidate {
		return duplicates.Candidate{ID: duplicates.CandidateID("server", x, y), Type: "server", A: x, B: y, Verdict: model.VerdictPossiblySame, Score: score,
			Evidence: []duplicates.Evidence{{Name: "management_address", ValueHash: "abc"}}, Sources: []string{src}, FirstSeq: 1, LastSeq: 2, State: duplicates.StateOpen}
	}
	for _, s := range []duplicates.Store{mem, pg} {
		for _, cd := range []duplicates.Candidate{mk(a, b, 0.5, "s1"), mk(a, c, 0.9, "s2"), mk(b, c, 0.7, "s1")} {
			if err := s.Upsert(ctx, kg, cd); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Decide(ctx, kg, "server", a, c, "different"); err != nil {
			t.Fatal(err)
		}
		if err := s.StaleExcept(ctx, kg, b, nil, at); err != nil {
			t.Fatal(err)
		}
	}
	filters := []duplicates.Filter{{}, {State: duplicates.StateOpen}, {State: duplicates.StateStale}, {MinScore: 0.6}, {Source: "s1"}, {Object: a}, {Type: "server"}}
	for _, f := range filters {
		x, e1 := mem.List(ctx, kg, f, "", 10)
		y, e2 := pg.List(ctx, kg, f, "", 10)
		if e1 != nil || e2 != nil || len(x) != len(y) {
			t.Fatalf("filter %+v: memory %d (%v), database %d (%v)", f, len(x), e1, len(y), e2)
		}
		for i := range x {
			if x[i].ID != y[i].ID || x[i].State != y[i].State || x[i].Decision != y[i].Decision {
				t.Fatalf("filter %+v at %d: %+v / %+v", f, i, x[i], y[i])
			}
		}
		n1, _ := mem.Count(ctx, kg, f, 100)
		n2, _ := pg.Count(ctx, kg, f, 100)
		if n1 != n2 {
			t.Fatalf("filter %+v: count %d / %d", f, n1, n2)
		}
	}
	for _, s := range []duplicates.Store{mem, pg} {
		n, err := s.Purge(ctx, kg, at.Add(time.Hour))
		if err != nil || n != 2 {
			t.Fatalf("purge %d %v: the two pairs of the object that went stale", n, err)
		}
	}
}

// [REQ-1709]
// The state of the scan and a rescan asked for a type are kept and come back as they were saved.
func TestTheStateOfTheScanIsKeptOnTheDatabase(t *testing.T) {
	r := newRig(t)
	ctx, kg := r.ctx, r.kg.ID
	pg := pgduplicates.NewStore(r.pool)
	st, err := pg.State(ctx, kg)
	if err != nil || st.Watermark != 0 {
		t.Fatalf("first state %+v %v", st, err)
	}
	if err := pg.SetState(ctx, kg, duplicates.ScanState{Watermark: 9, Passes: 2, Shared: 3, Conflicts: 1, CapReached: []string{"server"}}); err != nil {
		t.Fatal(err)
	}
	if err := pg.AskRescan(ctx, kg, "server"); err != nil {
		t.Fatal(err)
	}
	if err := pg.SetState(ctx, kg, duplicates.ScanState{Watermark: 12, Passes: 3}); err != nil {
		t.Fatal(err)
	}
	st, err = pg.State(ctx, kg)
	if err != nil || st.Watermark != 12 || st.Passes != 3 || len(st.Rescans) != 1 {
		t.Fatalf("state %+v %v: the save keeps the rescan that was asked", st, err)
	}
}

// [REQ-1710]
// The index finds a server by its management address with the index of the search set, not by reading the table: the server table has the index, and
// the planner uses it for the lookup.
func TestTheLookupByAddressUsesTheIndexOfTheSearchSet(t *testing.T) {
	r := newRig(t)
	r.apply(r.bySerial("SN-1", "192.0.2.10"), r.byName("srv-1.example.test", "192.0.2.10"), r.bySerial("SN-3", "192.0.2.77"))
	server, ok := r.fx.Reg.ObjectTypeByName("PhysicalServer")
	if !ok {
		t.Fatal("no server type")
	}
	ids, err := r.pgIndex().Find(r.ctx, server.ID, duplicates.SignFact("management_address"), "192.0.2.10", 10)
	if err != nil || len(ids) != 2 {
		t.Fatalf("found %v %v: want the two servers with the address", ids, err)
	}
	rows, err := r.pgIndex().Rows(r.ctx, ids)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows %d %v", len(rows), err)
	}
	var schema string
	if err := r.db.QueryRowContext(r.ctx, `SELECT schemaname FROM pg_indexes WHERE indexname = $1`, pgschema.SearchIndex(server.TypeNo, attrAddress)).Scan(&schema); err != nil {
		t.Fatalf("the server table has no index on the management address: %v", err)
	}
	tx, err := r.db.BeginTx(r.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(r.ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	expr, err := pgschema.Expr("doc", attrAddress, model.BaseString)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := tx.QueryContext(r.ctx, `EXPLAIN (COSTS OFF) SELECT obj_no FROM `+pgschema.Qualified(schema, pgschema.TypeTable(server.TypeNo))+` WHERE `+expr+` = $1`, "192.0.2.10")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rs.Close() }()
	var plan strings.Builder
	for rs.Next() {
		var line string
		if err := rs.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	if !strings.Contains(plan.String(), pgschema.SearchIndex(server.TypeNo, attrAddress)) {
		t.Fatalf("the lookup does not use the index:\n%s", plan.String())
	}
}
