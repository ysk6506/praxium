package pgstoreschema

import (
	"context"
	"database/sql"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"strings"
	"sync"
	"testing"
	"time"
)

// pxtHeld is a model provider whose model can be changed, as a server that holds another definition set from a moment on.
type pxtHeld struct {
	mu sync.Mutex
	m  pgstore.SchemaModel
}

func (h *pxtHeld) pxtHold(m pgstore.SchemaModel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.m = m
}

func (h *pxtHeld) pxtGive(kernel.Hash) (pgstore.SchemaModel, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.m, nil
}

// pxtLight is a model without its query schema (the tests of the cache are not about it, and it costs seconds for each KG).
func pxtLight(m pgstore.SchemaModel) pgstore.SchemaModel {
	m.NoQuery = true
	return m
}

// pxtWriter is a server on the database of a test: its store holding the provider's model and an applier of a model.
type pxtWriter struct {
	st  *pgstore.Store
	app *graph.Applier
}

func pxtWriterOf(t *testing.T, dsn string, models pgstore.ModelProvider, reg *model.Registry, seed uint64) pxtWriter {
	t.Helper()
	st, err := pgstore.Open(context.Background(), pgstore.Config{DSN: dsn, Models: models, LeaseClock: pgstore.LeaseClockCaller})
	pgstorerig.NoErr(t, "open", err)
	t.Cleanup(func() { _ = st.Close() })
	app, err := graph.NewApplier(st, reg, graph.NewTestKeyProvider("pxt"), kernel.NewManualClock(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)),
		kernel.NewRandomIDs(kernel.NewSeededRng(seed)), graph.Options{Semantic: 1})
	pgstorerig.NoErr(t, "applier", err)
	return pxtWriter{st: st, app: app}
}

// pxtWrite takes the lease, applies the batch and gives the lease back, and returns the error of the apply.
func (w pxtWriter) pxtWrite(t *testing.T, kg graph.KGID, b graph.Batch) error {
	t.Helper()
	ctx := context.Background()
	lease, err := w.app.Acquire(ctx, kg)
	pgstorerig.NoErr(t, "lease", err)
	defer func() { pgstorerig.NoErr(t, "release", w.app.Release(ctx, lease)) }()
	_, err = w.app.Apply(ctx, kg, lease, b)
	return err
}

// pxtParallel lets the test run beside the other tests of this unit.
func pxtParallel(t *testing.T) { pgstorerig.SxParallel(t) }

// pxtOrgModelOn is the model m with the organisation property of pxtOrgModel.
func pxtOrgModelOn(t *testing.T, m pgstore.SchemaModel) pgstore.SchemaModel {
	t.Helper()
	m.Registry = pxtOrgModel(t, m.Registry)
	return m
}

// A KG is made from the model the provider gives for its definition set, when the model is of that set and stands: a set with
// organisation properties (whose hash is not the hash of the registry) makes a KG whose shape has them, and the values of them are
// written. A set that is not the one the model is of is refused as before (the standard model alone gives the same answers as
// before: the hash of its registry is made, another is not); so is a model that has no registry; and a model whose plan cannot be
// made leaves nothing behind.
//
// [REQ-790]
func TestPxtAKGIsMadeFromTheModelOfItsDefinitionSetWhenItStands(t *testing.T) {
	pxtParallel(t)
	ctx := context.Background()
	dsn := pgstore.NewTestDatabase(t)
	set := kernel.HashBytes([]byte("pxt effective hash of D-4"))
	org := pxtLight(pxtOrgModelOn(t, pgstorerig.SxStandard(t, true)))
	org.DefinitionSet = set
	held := &pxtHeld{m: org}
	w := pxtWriterOf(t, dsn, held.pxtGive, org.Registry, 5)
	made, err := w.st.CreateKG(ctx, graph.KG{ID: pgstorerig.SxKG(t, 1), Name: "pxtorg", Role: graph.RoleTest, DefinitionSetHash: set, CreatedAt: time.Unix(1000, 0)})
	pgstorerig.NoErr(t, "a KG of a set with organisation properties", err)
	rec, err := w.st.StorageSchema(ctx, made.ID)
	pgstorerig.NoErr(t, "record", err)
	server, _ := org.Registry.ObjectTypeByName("PhysicalServer")
	if rec.RegistryHash != org.Registry.Hash().String() || !pgstore.DocAttrs(rec.Manifest)[server.TypeNo][pxtOrgDoc] || made.DefinitionSetHash != set {
		t.Fatalf("the KG of the set: %+v", rec)
	}
	fx, err := graph.NewFixture()
	pgstorerig.NoErr(t, "fixture", err)
	s := fx.Server("SN-000000", "M1")
	s.Attrs[pxtOrgDoc] = pxtAttr("team-a")
	pgstorerig.NoErr(t, "a value of an organisation property", w.pxtWrite(t, made.ID, graph.Batch{Objects: []graph.ObjectUpsert{s}}))
	for name, c := range map[string]struct {
		model pgstore.SchemaModel
		hash  kernel.Hash
	}{
		"the hash of the registry of a set that has another": {org, org.Registry.Hash()},
		"a set the model is not of":                          {org, kernel.HashBytes([]byte("pxt D-5"))},
		"the standard model and another hash":                {pxtLight(pgstorerig.SxStandard(t, true)), set},
		"a model without a registry":                         {pgstore.SchemaModel{DefinitionSet: set}, set},
	} {
		held.pxtHold(c.model)
		_, err := w.st.CreateKG(ctx, graph.KG{ID: pgstorerig.SxKG(t, 2), Name: "pxtno", Role: graph.RoleTest, DefinitionSetHash: c.hash, CreatedAt: time.Unix(1000, 0)})
		wantCode(t, name, err, kernel.CodeInvalidValue)
		if !strings.Contains(err.Error(), "is not the model the server holds") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	broken := org
	broken.Search = pgschema.NewSearchSet(pgschema.SearchEntry{TypeNo: server.TypeNo, AttrNo: pxtOrgDoc + 1})
	held.pxtHold(broken)
	if _, err := w.st.CreateKG(ctx, graph.KG{ID: pgstorerig.SxKG(t, 3), Name: "pxtbroken", Role: graph.RoleTest, DefinitionSetHash: set, CreatedAt: time.Unix(1000, 0)}); err == nil {
		t.Fatal("a KG of a model whose plan cannot be made")
	}
	admin, err := sql.Open("postgres", dsn)
	pgstorerig.NoErr(t, "admin", err)
	defer func() { _ = admin.Close() }()
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM kg_catalog`); n != 1 {
		t.Fatalf("%d KGs are in the list, want the one that was made", n)
	}
	if n := pgstorerig.SxInt(t, admin, `SELECT count(*) FROM kg_schema_state`); n != 1 {
		t.Fatalf("%d storage schemas are there, want the one that was made", n)
	}
}
