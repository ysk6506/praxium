package ingestsvc_test

import (
	"context"
	"database/sql"
	"fmt"
	"iter"
	"maps"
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
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the service of the runs on a real server (ADR-0134). The definitions, the rows and the names are made up. Every helper
// and type they add starts with svc.

// svcSourceJSON is a source of three datasets: places with racks, servers mounted in the racks, and virtual machines.
const svcSourceJSON = `{"id":"src_inv","name":"inventory","adapter":"file","datasets":[
 {"id":"ds_places","parser":"csv","natural_key":["row_id"],"columns":[{"name":"row_id"},{"name":"site"},{"name":"building"},{"name":"floor"},{"name":"room"},{"name":"rack"},{"name":"tag"}]},
 {"id":"ds_servers","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"rack_tag"}]},
 {"id":"ds_vms","parser":"json_lines","natural_key":["uuid"],"columns":[{"name":"uuid"},{"name":"name"}]}
]}`

const svcMappingJSON = `{"feeds":[
 {"id":"f_rack","dataset":"ds_places","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack"},{"attribute":"asset_tag","column":"tag"}],
  "identity":[{"components":[{"context":"LOCATED_IN","parent":{"object_type":"Room","identity":{"components":[{"context":"LOCATED_IN","parent":{"object_type":"Floor","identity":{"components":[{"context":"LOCATED_IN","parent":{"object_type":"Building","identity":{"components":[{"context":"LOCATED_IN","parent":{"object_type":"Site","identity":{"components":[{"property":"site_code","column":"site"}]}}},{"property":"name","column":"building"}]}}},{"property":"name","column":"floor"}]}}},{"property":"name","column":"room"}]}}},{"property":"name","column":"rack"}],"priority":1},
   {"components":[{"property":"asset_tag","column":"tag"}],"priority":2}]},
 {"id":"f_server","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"serial_number","column":"serial"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_vm","dataset":"ds_vms","object_type":"VirtualMachine","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"name"}],
  "identity":[{"scheme":"vm_instance_uuid","column":"uuid","priority":1}]}
],
"links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_server","columns":["rack_tag"]},"to":{"feed":"f_rack","columns":["tag"]},"condition":"same_key","basis":"declared"}]}`

// svcInventory are the rows of the source.
var svcInventory = map[string]string{
	"ds_places":  "row_id,site,building,floor,room,rack,tag\n1,HQ,B1,F1,R1,rack a,RK1\n2,HQ,B1,F1,R1,rack b,RK2\n3,HQ,B1,F2,R2,rack c,RK3\n",
	"ds_servers": "asset_id,serial,manufacturer,rack_tag\nSV1,sn1,Zorvane,RK1\nSV2,sn2,Zorvane,RK2\nSV3,sn3,Zorvane,RK3\nSV4,sn4,Qelmar,RK1\n",
	"ds_vms":     "{\"uuid\":\"u-1\",\"name\":\"vm one\"}\n{\"uuid\":\"u-2\",\"name\":\"vm two\"}\n",
}

// svcSmallSource is a source of one dataset of servers, by its id; its feed has an id of its own.
func svcSmallSource(id string) (string, string) {
	src := fmt.Sprintf(`{"id":%q,"name":%q,"adapter":"file","datasets":[{"id":"ds_%s","parser":"csv","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"}]}]}`, id, id, id)
	m := fmt.Sprintf(`{"feeds":[{"id":"f_%s","dataset":"ds_%s","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
	  "attributes":[{"attribute":"serial_number","column":"serial"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"name","column":"asset_id"}],
	  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`, id, id)
	return src, m
}

// svcSmallRows are rows of the small source of id: two servers of a manufacturer of its own.
func svcSmallRows(id string) map[string]string {
	return map[string]string{"ds_" + id: fmt.Sprintf("asset_id,serial,manufacturer\n%s-1,sn1,Maker-%s\n%s-2,sn2,Maker-%s\n", id, id, id, id)}
}

// svcT0 is the time of the runs of the tests.
var svcT0 = time.Date(2031, 3, 1, 9, 0, 0, 0, time.UTC)

// svcEnv is a database with the stores of a server and the definitions of the tests.
type svcEnv struct {
	t     *testing.T
	ctx   context.Context
	kgs   *pgstore.Store
	store *pgingest.Store
	admin *sql.DB
	kg    graph.KG
	reg   *model.Registry
	src   *svcSources
	done  chan svcDone
}

// svcDone is how a run came out of a service.
type svcDone struct {
	no  int64
	res ingest.FlowResult
	err error
}

// svcKG is the KG of the template of the tests.
func svcKG(t *testing.T, reg *model.Registry) graph.KG {
	t.Helper()
	id, err := kernel.ParseID[graph.KGKind]("kg-00000000000005c1")
	if err != nil {
		t.Fatal(err)
	}
	return graph.KG{ID: id, Name: "svc", Role: graph.RoleTest, DefinitionSetHash: reg.Hash(), CreatedAt: time.Unix(1000, 0)}
}

// svcOpen is a database with the KG of the tests, a copy of a template (ADR-0120); svcOpenEmpty is one with no KG.
func svcOpen(t *testing.T) *svcEnv {
	t.Helper()
	pgconn.TestInParallel(t)
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	dsn, kg := pgstore.NewTestDatabaseWithKG(t, true, svcKG(t, reg), "ingestsvc", nil)
	e := svcOn(t, dsn, reg)
	e.kg = kg
	return e
}

func svcOpenEmpty(t *testing.T) *svcEnv {
	t.Helper()
	pgconn.TestInParallel(t)
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	return svcOn(t, pgconn.NewMigratedTestDatabase(t), reg)
}

func svcOn(t *testing.T, dsn string, reg *model.Registry) *svcEnv {
	t.Helper()
	ctx := context.Background()
	models, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	if err != nil {
		t.Fatal(err)
	}
	kgs, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, Models: models})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kgs.Close() })
	pool, err := pgconn.Open(ctx, pgconn.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	e := &svcEnv{t: t, ctx: ctx, kgs: kgs, store: pgingest.New(pool), admin: admin, reg: reg, done: make(chan svcDone, 64)}
	e.src = &svcSources{reg: reg, readers: map[string]ingest.PageReader{}}
	return e
}

// svcPlan compiles a source and its mapping for the new flow.
func svcPlan(t *testing.T, reg *model.Registry, source, mapping string) *ingest.Plan {
	t.Helper()
	src, err := ingest.ParseSource(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ingest.ParseMapping(strings.NewReader(mapping))
	if err != nil {
		t.Fatal(err)
	}
	p, err := ingest.CompileScale(reg, src, m)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// svcDefine adds the source of the inventory with its rows; svcDefineSmall a small source of id.
func (e *svcEnv) svcDefine() *svcReader {
	e.t.Helper()
	return e.src.svcAdd(svcPlan(e.t, e.reg, svcSourceJSON, svcMappingJSON), svcInventory)
}

func (e *svcEnv) svcDefineSmall(id string) *svcReader {
	e.t.Helper()
	src, m := svcSmallSource(id)
	return e.src.svcAdd(svcPlan(e.t, e.reg, src, m), svcSmallRows(id))
}

// svcService is a service of the env held as owner, whose life ends with the cancel it gives; set changes its configuration first.
func (e *svcEnv) svcService(owner string, set func(*ingestsvc.Config)) (*ingestsvc.Service, context.CancelFunc) {
	e.t.Helper()
	life, cancel := context.WithCancel(e.ctx)
	cfg := ingestsvc.Config{Store: e.store, KGs: e.kgs, Sources: e.src, Registry: e.reg, Keys: graph.NewTestKeyProvider("svc"),
		Clock: kernel.NewManualClock(svcT0), IDs: kernel.NewSequentialIDs(), Owner: owner, Poll: 20 * time.Millisecond,
		Done:  func(no int64, res ingest.FlowResult, err error) { e.done <- svcDone{no: no, res: res, err: err} },
		Wait:  ingest.FlowWait{Interval: 10 * time.Millisecond, Tries: 1000},
		Sizes: ingest.FlowSizes{ChunkRows: 2, VolatileLimit: 2}, Pages: ingest.PageOptions{MaxRows: 2}}
	if set != nil {
		set(&cfg)
	}
	s, err := ingestsvc.New(life, cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		cancel()
		_ = s.Close(10 * time.Second)
	})
	return s, cancel
}

// svcAwait waits for the run to come out of a service, and gives how.
func (e *svcEnv) svcAwait(no int64) svcDone {
	e.t.Helper()
	deadline := time.NewTimer(svcHang)
	defer deadline.Stop()
	for {
		select {
		case d := <-e.done:
			if d.no == no {
				return d
			}
			e.done <- d // another run's: put it back for its own wait
			time.Sleep(time.Millisecond)
		case <-deadline.C:
			e.t.Fatalf("the run %d did not come out", no)
			return svcDone{}
		}
	}
}

// svcHang is how long a test waits for something that must come before it calls the wait a hang. It is not a measure of how fast the thing is: a machine that
// runs other tests takes as long as it takes.
const svcHang = 30 * time.Second

// svcPaused waits until the service is done with the run because it came to its review.
func (e *svcEnv) svcPaused(no int64) {
	e.t.Helper()
	if d := e.svcAwait(no); d.err != nil || d.res.Left != ingest.LeftAwaiting {
		e.t.Fatalf("the run %d was to wait for its review and came out as %+v: %v", no, d.res, d.err)
	}
}

// svcEventually waits until cond holds, looking every 10 milliseconds, and fails the test with what when it has not by svcHang. It is for a state the service
// says nothing of; the end of a run is told by the service (svcAwait).
func svcEventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	hang := time.NewTimer(svcHang)
	defer hang.Stop()
	for !cond() {
		select {
		case <-hang.C:
			t.Fatal(what)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// svcHead is the state hash of the KG, checked against its rows.
func (e *svcEnv) svcHead(kg graph.KGID) graph.HashState {
	e.t.Helper()
	h, err := e.kgs.Head(e.ctx, kg)
	if err != nil {
		e.t.Fatal(err)
	}
	return h.Hash
}

func (e *svcEnv) svcInt(query string, args ...any) int64 {
	e.t.Helper()
	var n int64
	if err := e.admin.QueryRowContext(e.ctx, query, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (e *svcEnv) svcExec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.admin.ExecContext(e.ctx, query, args...); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
}

// svcSources is what the runs read by: the plans, the model and a reader for each source. beginErr fails every Begin.
type svcSources struct {
	mu       sync.Mutex
	plans    []*ingest.Plan
	reg      *model.Registry
	readers  map[string]ingest.PageReader
	beginErr error
	begun    int
}

func (s *svcSources) svcAdd(p *ingest.Plan, rows map[string]string) *svcReader {
	s.mu.Lock()
	defer s.mu.Unlock()
	// the reader gets a copy: svcInventory is shared by every test of the package, which run in parallel, and a test that changes the rows of
	// its reader (rd.texts[...] = ...) must not change the rows of the others
	r := &svcReader{texts: maps.Clone(rows), entered: make(chan struct{})}
	s.plans = append(s.plans, p)
	s.readers[p.Source.ID] = r
	return r
}

func (s *svcSources) Begin(context.Context) (ingestsvc.Setup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.beginErr != nil {
		return nil, s.beginErr
	}
	s.begun++
	readers := map[string]ingest.PageReader{}
	for id, r := range s.readers {
		readers[id] = r
	}
	return &svcSetup{plans: append([]*ingest.Plan(nil), s.plans...), reg: s.reg, readers: readers}, nil
}

// svcSetup is one run's.
type svcSetup struct {
	plans   []*ingest.Plan
	reg     *model.Registry
	readers map[string]ingest.PageReader
}

func (u *svcSetup) Plans() []*ingest.Plan     { return u.plans }
func (u *svcSetup) Registry() *model.Registry { return u.reg }
func (u *svcSetup) Close() error              { return nil }

func (u *svcSetup) Reader(id string) (ingest.PageReader, error) {
	r, ok := u.readers[id]
	if !ok {
		return nil, kernel.Errorf(kernel.CodeNotFound, "no reader of %s", id)
	}
	return r, nil
}

// svcReader reads the rows of a source from texts. When gate is set a read waits for it to close (or for its context) before its
// first page; entered is closed when a read begins.
type svcReader struct {
	texts   map[string]string
	gate    chan struct{}
	entered chan struct{}
	once    sync.Once
	reads   int
	mu      sync.Mutex
}

func (r *svcReader) ReadPages(ctx context.Context, _ string, ds ingest.Dataset, opts ingest.PageOptions) iter.Seq2[ingest.Page, error] {
	return func(yield func(ingest.Page, error) bool) {
		r.mu.Lock()
		r.reads++
		gate := r.gate
		r.mu.Unlock()
		r.once.Do(func() { close(r.entered) })
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				yield(ingest.Page{}, ctx.Err())
				return
			}
		}
		for p, err := range ingest.StreamPages(ctx, strings.NewReader(r.texts[ds.ID]), ds, opts) {
			if !yield(p, err) {
				return
			}
		}
	}
}

func (r *svcReader) Check(ctx context.Context, source string, ds ingest.Dataset) ingest.CheckResult {
	return ingest.CheckFirstPage(ctx, r, source, ds)
}

// svcHold makes the reads wait until the gate it gives is closed.
func (r *svcReader) svcHold() chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gate = make(chan struct{})
	return r.gate
}

func (r *svcReader) svcReads() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reads
}

// svcClassed is an error of the assembly of a run that says its class.
type svcClassed struct{ class ingest.EndClass }

func (e svcClassed) Error() string               { return "the assembly failed" }
func (e svcClassed) EndClass() ingest.EndClass   { return e.class }
func svcCodeIs(err error, code kernel.Code) bool { return err != nil && kernel.CodeOf(err) == code }
