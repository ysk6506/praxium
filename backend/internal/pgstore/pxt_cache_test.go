package pgstore

import (
	"context"
	"database/sql"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"strconv"
	"sync"
	"testing"
	"time"
)

// pxtHeld is a model provider whose model can be changed, as a server that holds another definition set from a moment on.
type pxtHeld struct {
	mu sync.Mutex
	m  SchemaModel
}

func (h *pxtHeld) pxtHold(m SchemaModel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.m = m
}

func (h *pxtHeld) pxtGive(kernel.Hash) (SchemaModel, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.m, nil
}

// pxtLight is a model without its query schema (the tests of the cache are not about it, and it costs seconds for each KG).
func pxtLight(m SchemaModel) SchemaModel {
	m.NoQuery = true
	return m
}

// pxtWriter is a server on the database of a test: its store holding the provider's model and an applier of a model.
type pxtWriter struct {
	st  *Store
	app *graph.Applier
}

func pxtWriterOf(t *testing.T, dsn string, models ModelProvider, reg *model.Registry, seed uint64) pxtWriter {
	t.Helper()
	st, err := Open(context.Background(), Config{DSN: dsn, Models: models, LeaseClock: LeaseClockCaller})
	noErr(t, "open", err)
	t.Cleanup(func() { _ = st.Close() })
	app, err := graph.NewApplier(st, reg, graph.NewTestKeyProvider("pxt"), kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)),
		kernel.NewRandomIDs(kernel.NewSeededRng(seed)), graph.Options{Semantic: 1})
	noErr(t, "applier", err)
	return pxtWriter{st: st, app: app}
}

// pxtWrite takes the lease, applies the batch and gives the lease back, and returns the error of the apply.
func (w pxtWriter) pxtWrite(t *testing.T, kg graph.KGID, b graph.Batch) error {
	t.Helper()
	ctx := context.Background()
	lease, err := w.app.Acquire(ctx, kg)
	noErr(t, "lease", err)
	defer func() { noErr(t, "release", w.app.Release(ctx, lease)) }()
	_, err = w.app.Apply(ctx, kg, lease, b)
	return err
}

// The access a server keeps of a KG follows the record of its shape: the server that extends the KG drops it, so the values of
// the new attributes are written as soon as the KG writes with the extended model (ADR-0149: the definitions move after the
// physical addition); a server that kept the record from before the extension made by another refuses its
// write on the record that is there (D19) instead of writing on the old one; a server that was refused the KG before (it holds
// the new model) opens it once another server has extended it, without a restart.
//
// [REQ-790]
func TestPxtTheAccessAServerKeepsOfAKGFollowsTheRecordOfItsShape(t *testing.T) {
	pxtParallel(t)
	ctx := context.Background()
	dsn := NewTestDatabase(t)
	std := pxtLight(sxStandard(t, true))
	org := pxtLight(pxtOrgModelOn(t, std))
	held := &pxtHeld{m: std}
	fixed := func(m SchemaModel) ModelProvider { return func(kernel.Hash) (SchemaModel, error) { return m, nil } }
	fx, err := graph.NewFixture()
	noErr(t, "fixture", err)
	extender := pxtWriterOf(t, dsn, held.pxtGive, std.Registry, 1)
	behind := pxtWriterOf(t, dsn, fixed(std), std.Registry, 2)
	ahead := pxtWriterOf(t, dsn, fixed(org), org.Registry, 3)
	kg, err := extender.st.CreateKG(ctx, graph.KG{ID: sxKG(t, 1), Name: "pxtcache", Role: graph.RoleTest, DefinitionSetHash: std.Registry.Hash(), CreatedAt: time.Unix(1000, 0)})
	noErr(t, "make the KG", err)
	noErr(t, "the first load", extender.pxtWrite(t, kg.ID, fx.World(1, 1, 3)))
	noErr(t, "a write of the server that holds the standard model", behind.pxtWrite(t, kg.ID, graph.Batch{Objects: []graph.ObjectUpsert{fx.Server("SN-000000", "M5")}}))
	withOrg := func(serial string) graph.Batch {
		s := fx.Server(serial, "M6")
		s.Attrs[pxtOrgDoc] = pxtAttr("team-" + serial)
		return graph.Batch{Objects: []graph.ObjectUpsert{s}}
	}
	wantCode(t, "a write of the server ahead before the extension", ahead.pxtWrite(t, kg.ID, withOrg("SN-000001")), CodeSchemaMismatch)
	held.pxtHold(org)
	if _, err := extender.st.ExtendStorageSchema(ctx, kg.ID, org); err != nil {
		t.Fatal(err)
	}
	extender.app = pxtApplierOf(t, extender.st, org.Registry)
	wantCode(t, "a write of a new attribute before the definitions moved", extender.pxtWrite(t, kg.ID, withOrg("SN-000000")), CodeSchemaMismatch)
	noErr(t, "the move of the definitions to the extended model (ADR-0149)", oiaAdopt(t, extender, kg.ID, org))
	noErr(t, "a write of a new attribute by the server that extended", extender.pxtWrite(t, kg.ID, withOrg("SN-000000")))
	wantCode(t, "a write of the server that kept the old record", behind.pxtWrite(t, kg.ID, graph.Batch{Objects: []graph.ObjectUpsert{fx.Server("SN-000002", "M7")}}), CodeSchemaMismatch)
	wantCode(t, "the next write of that server", behind.pxtWrite(t, kg.ID, graph.Batch{Objects: []graph.ObjectUpsert{fx.Server("SN-000002", "M7")}}), CodeSchemaMismatch)
	noErr(t, "a write of the server ahead after the extension", ahead.pxtWrite(t, kg.ID, withOrg("SN-000001")))
	admin, err := sql.Open("postgres", dsn)
	noErr(t, "admin", err)
	defer func() { _ = admin.Close() }()
	server, _ := std.Registry.ObjectTypeByName("PhysicalServer")
	table := pgschema.Qualified(pgschema.SchemaName(1), pgschema.TypeTable(server.TypeNo))
	if n := sxInt(t, admin, `SELECT count(*) FROM `+table+` WHERE doc ? $1`, strconv.Itoa(pxtOrgDoc)); n != 2 {
		t.Fatalf("%d servers have the value of the new attribute, want 2", n)
	}
	if n := sxInt(t, admin, `SELECT count(*) FROM `+table+` WHERE doc->'`+strconv.Itoa(graph.AttrServerModel)+`'->>'v' = 'M7'`); n != 0 {
		t.Fatal("the server that kept the old record wrote")
	}
}

// pxtParallel lets the test run beside the other tests of this unit.
func pxtParallel(t *testing.T) { sxParallel(t) }

// pxtOrgModelOn is the model m with the organisation property of pxtOrgModel.
func pxtOrgModelOn(t *testing.T, m SchemaModel) SchemaModel {
	t.Helper()
	m.Registry = pxtOrgModel(t, m.Registry)
	return m
}

// pxtApplierOf is an applier of the store with a model.
func pxtApplierOf(t *testing.T, st *Store, reg *model.Registry) *graph.Applier {
	t.Helper()
	app, err := graph.NewApplier(st, reg, graph.NewTestKeyProvider("pxt"), kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)),
		kernel.NewRandomIDs(kernel.NewSeededRng(4)), graph.Options{Semantic: 1})
	noErr(t, "applier", err)
	return app
}
