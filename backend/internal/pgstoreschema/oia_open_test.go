package pgstoreschema

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/pgstorerig"
	"strings"
	"testing"
	"time"
)

// oiaRig is a database with a KG made from the standard model (without its query schema) and written once, and the models of the
// tests: the standard one (the set D-0) and the one with an organisation property (D-1).
type oiaRig struct {
	dsn      string
	std, org pgstore.SchemaModel
	kg       graph.KGID
	fx       *graph.Fixture
	admin    *sql.DB
}

func oiaRigOf(t *testing.T) *oiaRig {
	t.Helper()
	pxtParallel(t)
	r := &oiaRig{dsn: pgstore.NewTestDatabase(t)}
	r.std = pxtLight(pgstorerig.SxStandard(t, true))
	r.org = pxtLight(pxtOrgModelOn(t, r.std))
	r.org.DefinitionSetNo = 1
	var err error
	r.fx, err = graph.NewFixture()
	pgstorerig.NoErr(t, "fixture", err)
	maker := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 1)
	kg, err := maker.st.CreateKG(context.Background(), graph.KG{ID: pgstorerig.SxKG(t, 1), Name: "oia", Role: graph.RoleTest,
		DefinitionSetHash: r.std.Registry.Hash(), CreatedAt: time.Unix(1000, 0)})
	pgstorerig.NoErr(t, "make the KG", err)
	r.kg = kg.ID
	pgstorerig.NoErr(t, "the first load", maker.pxtWrite(t, r.kg, r.fx.World(1, 1, 3)))
	r.admin, err = sql.Open("postgres", r.dsn)
	pgstorerig.NoErr(t, "admin", err)
	t.Cleanup(func() { _ = r.admin.Close() })
	return r
}

// oiaFixed is a provider that gives one model for every set.
func oiaFixed(m pgstore.SchemaModel) pgstore.ModelProvider {
	return func(kernel.Hash) (pgstore.SchemaModel, error) { return m, nil }
}

// oiaReason checks that err is a refusal of the schema for the reason, and that its message says what comes next.
func oiaReason(t *testing.T, what string, err error, reason string) {
	t.Helper()
	if kernel.CodeOf(err) != pgstore.CodeSchemaMismatch || pgstore.MismatchReason(err) != reason {
		t.Fatalf("%s: %v (reason %q), wanted the reason %s", what, err, pgstore.MismatchReason(err), reason)
	}
	text := err.Error()
	if !strings.Contains(text, "; ") || len(text[strings.LastIndex(text, "; "):]) < 20 {
		t.Fatalf("%s: the message does not say what comes next: %s", what, text)
	}
}

// oiaWithOrg is the server of the serial with a value of the organisation property.
func (r *oiaRig) oiaWithOrg(serial string) graph.Batch {
	s := r.fx.Server(serial, "M6")
	s.Attrs[pxtOrgDoc] = pxtAttr("team-" + serial)
	return graph.Batch{Objects: []graph.ObjectUpsert{s}}
}

func (r *oiaRig) oiaRecord(t *testing.T, st *pgstore.Store) pgstore.SchemaRecord {
	t.Helper()
	rec, err := st.StorageSchema(context.Background(), r.kg)
	pgstorerig.NoErr(t, "record", err)
	return rec
}

func (r *oiaRig) oiaSearchIndexes(t *testing.T) int {
	t.Helper()
	return pgstorerig.SxInt(t, r.admin, `SELECT count(*) FROM pg_indexes WHERE schemaname = $1 AND indexname ~ '_a[0-9]+$'`, pgschema.SchemaName(1))
}

func (r *oiaRig) oiaServerTable(t *testing.T) string {
	t.Helper()
	server, ok := r.std.Registry.ObjectTypeByName("PhysicalServer")
	if !ok {
		t.Fatal("no PhysicalServer")
	}
	return pgschema.Qualified(pgschema.SchemaName(1), pgschema.TypeTable(server.TypeNo))
}

// A model whose attribute has another value kind than the shape has for the same number conflicts with the shape: the server reads
// nothing and writes nothing (not_additive), and its physical addition changes nothing.
//
// [REQ-791]
func TestOiaAModelThatConflictsWithTheShapeIsRefusedItsReadsAndItsWrites(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	ahead := pxtWriterOf(t, r.dsn, oiaFixed(r.org), r.org.Registry, 3)
	_, err := ahead.st.ExtendStorageSchema(ctx, r.kg, r.org)
	pgstorerig.NoErr(t, "the physical addition", err)
	clash := r.std
	clash.Registry = oiaClashingModel(t, r.std.Registry)
	other := pxtWriterOf(t, r.dsn, oiaFixed(clash), clash.Registry, 5)
	_, err = other.st.Snapshot(ctx, graph.ReadPoint{KG: r.kg, Kind: graph.ReadLatest})
	oiaReason(t, "a read", err, pgstore.ReasonNotAdditive)
	_, err = other.st.AppliedChanges(ctx, r.kg, 0, 5)
	oiaReason(t, "a read of the feed", err, pgstore.ReasonNotAdditive)
	oiaReason(t, "a write", other.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000001", "M9")}}), pgstore.ReasonNotAdditive)
	before := r.oiaRecord(t, other.st)
	if _, err := other.st.ExtendStorageSchema(ctx, r.kg, clash); kernel.CodeOf(err) != pgschema.CodeNotAdditive {
		t.Fatalf("the physical addition of a model in conflict: %v", err)
	}
	if after := r.oiaRecord(t, other.st); after.RegistryHash != before.RegistryHash || !strings.Contains(string(oiaJSON(t, after.Manifest)), `"string"`) {
		t.Fatalf("the refused addition changed the record: %+v", after)
	}
}

// oiaClashingModel is the model base with the organisation property of pxtOrgModel under the same number with another value kind.
func oiaClashingModel(t *testing.T, base *model.Registry) *model.Registry {
	t.Helper()
	doc := pgstorerig.SxProp(t, "pr.org.physical_server.oia_owner", "org.oia_owner", pxtOrgDoc, "vt.integer", model.ChangeSlow)
	reg, errs := model.ComposeRegistry(base.Definitions(), []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{doc})})
	if len(errs) > 0 {
		t.Fatalf("the model in conflict: %v", errs)
	}
	return reg
}

// oiaRetypedModel is the model m with the attribute "model" of the trait Serialized (a standard attribute that a physical server has)
// as an integer instead of a string: a model that conflicts with every shape of the standard model (not_additive), where an old test took a model whose search
// set alone was another (which no longer closes a KG, ADR-0149).
func oiaRetypedModel(t *testing.T, m pgstore.SchemaModel) pgstore.SchemaModel {
	t.Helper()
	defs := m.Registry.Definitions()
	found := false
	for i := range defs.Traits {
		for j := range defs.Traits[i].Properties {
			if p := &defs.Traits[i].Properties[j]; p.AttrNo == graph.AttrServerModel {
				p.ValueType, found = pgstorerig.SxID[model.ValueTypeKind](t, "vt.integer"), true
			}
		}
	}
	if !found {
		t.Fatal("the standard model has no model number of a server")
	}
	reg, err := model.NewRegistry(defs)
	pgstorerig.NoErr(t, "the retyped model", err)
	m.Registry = reg
	return m
}

func oiaJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	pgstorerig.NoErr(t, "json", err)
	return raw
}

// A shape of a newer generator is read and written by no server of this build (generator_ahead); one of an older generator is not
// either until a server of this build brings it up when it starts (generator_behind): the readers read the tables of their own
// generator only.
//
// [REQ-791]
func TestOiaAShapeOfAnotherGeneratorIsRefusedWithTheReasonOfItsSide(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	for _, c := range []struct {
		version int
		reason  string
	}{{pgschema.GeneratorVersion + 1, pgstore.ReasonGeneratorAhead}, {pgschema.GeneratorVersion - 1, pgstore.ReasonGeneratorBehind}} {
		pgstorerig.SxRun(t, r.admin, `UPDATE kg_schema_state SET generator_version = $2 WHERE kg_id = $1`, r.kg.String(), c.version)
		w := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 6)
		_, err := w.st.Snapshot(ctx, graph.ReadPoint{KG: r.kg, Kind: graph.ReadLatest})
		oiaReason(t, "a read", err, c.reason)
		oiaReason(t, "a write", w.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000001", "M9")}}), c.reason)
	}
}

// The search set is an index and does not change a value: a server whose model marks fewer attributes for search reads and writes the
// KG, its start brings the record to its model and drops no index, and the server with the whole search set still reads and writes.
//
// [REQ-791] [REQ-792]
func TestOiaASearchSetAloneNeverClosesAKGAndNoIndexIsDropped(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	before, searched := r.oiaSearchIndexes(t), oiaSearched(r.oiaRecord(t, pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 2).st).Manifest)
	if before == 0 || searched == 0 {
		t.Fatal("the KG has no index of its search set")
	}
	fewer := r.std
	fewer.Search = pgschema.NewSearchSet()
	fw := pxtWriterOf(t, r.dsn, oiaFixed(fewer), fewer.Registry, 7)
	_, err := fw.st.Snapshot(ctx, graph.ReadPoint{KG: r.kg, Kind: graph.ReadLatest})
	pgstorerig.NoErr(t, "a read with fewer indexes", err)
	pgstorerig.NoErr(t, "a write with fewer indexes", fw.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000001", "M2")}}))
	done, err := fw.st.AdjustOldSchemas(ctx)
	if err != nil || len(done) != 1 || !done[0].Adjusted {
		t.Fatalf("the start with fewer indexes: %+v, %v", done, err)
	}
	if got := r.oiaSearchIndexes(t); got != before {
		t.Fatalf("%d indexes of the search set after the start, %d before", got, before)
	}
	if rec := r.oiaRecord(t, fw.st); oiaSearched(rec.Manifest) != searched {
		t.Fatalf("the record lost the search set of the shape: %d searched attributes, %d before", oiaSearched(rec.Manifest), searched)
	}
	whole := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 8)
	pgstorerig.NoErr(t, "a write with the whole search set", whole.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000002", "M3")}}))
	if again, err := fw.st.AdjustOldSchemas(ctx); err != nil || len(again) != 0 {
		t.Fatalf("a second start: %+v, %v", again, err)
	}
}

func oiaSearched(m pgschema.Manifest) int {
	n := 0
	for _, ty := range m.Types {
		n += len(ty.Search)
	}
	return n
}

// oiaManifestOf is the manifest of the plan of the model for the KG 1.
func oiaManifestOf(t *testing.T, m pgstore.SchemaModel) pgschema.Manifest {
	t.Helper()
	out, err := pgschema.ManifestOf(m.Registry, m.Search, 1)
	pgstorerig.NoErr(t, "manifest", err)
	return out
}

// A server that starts on a KG whose shape lacks its model adds its model to the shape (and does it once); the KG still writes with
// the definitions before, so the writes wait until they move, and the reads go on.
//
// [REQ-685] [REQ-792]
func TestOiaTheStartOfAServerAheadAddsItsModelToTheShape(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	ahead := pxtWriterOf(t, r.dsn, oiaFixed(r.org), r.org.Registry, 3)
	done, err := ahead.st.AdjustOldSchemas(ctx)
	if err != nil || len(done) != 1 || !done[0].Adjusted || done[0].KG != r.kg {
		t.Fatalf("the start of the server ahead: %+v, %v", done, err)
	}
	if rec := r.oiaRecord(t, ahead.st); rec.RegistryHash != r.org.Registry.Hash().String() || rec.GeneratorVersion != pgschema.GeneratorVersion {
		t.Fatalf("the record after the start: %+v", rec)
	}
	_, err = ahead.st.Snapshot(ctx, graph.ReadPoint{KG: r.kg, Kind: graph.ReadLatest})
	pgstorerig.NoErr(t, "a read", err)
	oiaReason(t, "a write before the move", ahead.pxtWrite(t, r.kg, r.oiaWithOrg("SN-000000")), pgstore.ReasonFollowPending)
	if again, err := ahead.st.AdjustOldSchemas(ctx); err != nil || len(again) != 0 {
		t.Fatalf("a second start: %+v, %v", again, err)
	}
}
