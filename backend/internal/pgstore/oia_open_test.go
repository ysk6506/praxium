package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/query"
	"strconv"
	"strings"
	"testing"
	"time"
)

// oiaRig is a database with a KG made from the standard model (without its query schema) and written once, and the models of the
// tests: the standard one (the set D-0) and the one with an organisation property (D-1).
type oiaRig struct {
	dsn      string
	std, org SchemaModel
	kg       graph.KGID
	fx       *graph.Fixture
	admin    *sql.DB
}

func oiaRigOf(t *testing.T) *oiaRig {
	t.Helper()
	pxtParallel(t)
	r := &oiaRig{dsn: NewTestDatabase(t)}
	r.std = pxtLight(sxStandard(t, true))
	r.org = pxtLight(pxtOrgModelOn(t, r.std))
	r.org.DefinitionSetNo = 1
	var err error
	r.fx, err = graph.NewFixture()
	noErr(t, "fixture", err)
	maker := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 1)
	kg, err := maker.st.CreateKG(context.Background(), graph.KG{ID: sxKG(t, 1), Name: "oia", Role: graph.RoleTest,
		DefinitionSetHash: r.std.Registry.Hash(), CreatedAt: time.Unix(1000, 0)})
	noErr(t, "make the KG", err)
	r.kg = kg.ID
	noErr(t, "the first load", maker.pxtWrite(t, r.kg, r.fx.World(1, 1, 3)))
	r.admin, err = sql.Open("postgres", r.dsn)
	noErr(t, "admin", err)
	t.Cleanup(func() { _ = r.admin.Close() })
	return r
}

// oiaFixed is a provider that gives one model for every set.
func oiaFixed(m SchemaModel) ModelProvider {
	return func(kernel.Hash) (SchemaModel, error) { return m, nil }
}

// oiaAt is the time of the clocks of the writers of the tests (pxtWriterOf).
var oiaAt = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

// oiaAdopt moves the KG to the definitions of m under a lease of the writer (the step of following that moves what the KG writes
// with, ADR-0142 decision 10 (b)).
func oiaAdopt(t *testing.T, w pxtWriter, kg graph.KGID, m SchemaModel) error {
	t.Helper()
	ctx := context.Background()
	lease, err := w.app.Acquire(ctx, kg)
	noErr(t, "lease", err)
	defer func() { noErr(t, "release", w.app.Release(ctx, lease)) }()
	_, err = w.st.AdoptDefinitions(ctx, graph.AdoptRequest{KG: kg, Lease: lease, SetNo: m.DefinitionSetNo, SetHash: m.definitionSet(),
		ModelHash: m.Registry.Hash(), Cause: graph.DefinitionsFollow, Now: oiaAt})
	return err
}

// oiaReason checks that err is a refusal of the schema for the reason, and that its message says what comes next.
func oiaReason(t *testing.T, what string, err error, reason string) {
	t.Helper()
	if kernel.CodeOf(err) != CodeSchemaMismatch || MismatchReason(err) != reason {
		t.Fatalf("%s: %v (reason %q), wanted the reason %s", what, err, MismatchReason(err), reason)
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

func (r *oiaRig) oiaRecord(t *testing.T, st *Store) SchemaRecord {
	t.Helper()
	rec, err := st.StorageSchema(context.Background(), r.kg)
	noErr(t, "record", err)
	return rec
}

func (r *oiaRig) oiaSearchIndexes(t *testing.T) int {
	t.Helper()
	return sxInt(t, r.admin, `SELECT count(*) FROM pg_indexes WHERE schemaname = $1 AND indexname ~ '_a[0-9]+$'`, pgschema.SchemaName(1))
}

// A server whose model has what the shape of the KG has no place for yet reads the KG; its writes wait (follow_pending) until the
// shape holds its model and the KG writes with its definitions, and the definitions do not move to a model the shape has no place
// for.
//
// [REQ-791] [REQ-792]
func TestOiaAServerAheadOfTheShapeReadsItAndWritesOnceTheShapeAndTheDefinitionsFollow(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	ahead := pxtWriterOf(t, r.dsn, oiaFixed(r.org), r.org.Registry, 3)
	_, err := ahead.st.Snapshot(ctx, graph.ReadPoint{KG: r.kg, Kind: graph.ReadLatest})
	noErr(t, "a read of the server ahead", err)
	_, err = ahead.st.AppliedChanges(ctx, r.kg, 0, 5)
	noErr(t, "a read of the feed of the server ahead", err)
	oiaReason(t, "a write before the physical addition", ahead.pxtWrite(t, r.kg, r.oiaWithOrg("SN-000000")), ReasonFollowPending)
	oiaReason(t, "a move to a model the shape has no place for", oiaAdopt(t, ahead, r.kg, r.org), ReasonFollowPending)
	if evs, err := ahead.st.DefinitionEvents(ctx, r.kg); err != nil || len(evs) != 0 {
		t.Fatalf("the refused move wrote: %+v, %v", evs, err)
	}
	_, err = ahead.st.ExtendStorageSchema(ctx, r.kg, r.org)
	noErr(t, "the physical addition", err)
	oiaReason(t, "a write before the definitions moved", ahead.pxtWrite(t, r.kg, r.oiaWithOrg("SN-000000")), ReasonFollowPending)
	noErr(t, "the move of the definitions", oiaAdopt(t, ahead, r.kg, r.org))
	noErr(t, "a write after both steps", ahead.pxtWrite(t, r.kg, r.oiaWithOrg("SN-000000")))
}

// A server behind the definitions the KG writes with (an older program, or definitions the KG has moved past) reads the KG and skips
// the values of the attributes it does not know; its writes are refused (server_behind), and it does not add its model to the shape.
//
// [REQ-791] [REQ-792]
func TestOiaAServerBehindReadsTheKGSkippingWhatItDoesNotKnowAndIsRefusedItsWrites(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	ahead := pxtWriterOf(t, r.dsn, oiaFixed(r.org), r.org.Registry, 3)
	_, err := ahead.st.ExtendStorageSchema(ctx, r.kg, r.org)
	noErr(t, "the physical addition", err)
	noErr(t, "the move", oiaAdopt(t, ahead, r.kg, r.org))
	noErr(t, "a write of the new attribute", ahead.pxtWrite(t, r.kg, r.oiaWithOrg("SN-000000")))
	behind := pxtWriterOf(t, r.dsn, oiaFixed(r.std), r.std.Registry, 4)
	engine, err := query.New(behind.st, r.std.Registry, kernel.NewManualClock(oiaAt))
	noErr(t, "engine", err)
	got, err := engine.Get(ctx, query.GetInput{Common: query.Common{KG: r.kg.String()}, ObjectID: r.fx.ServerID("SN-000000").String(),
		Include: []string{query.IncludeAttributes}}, query.AllowAll())
	noErr(t, "a read of the server behind", err)
	raw, err := json.Marshal(got.Data)
	noErr(t, "answer", err)
	if !strings.Contains(string(raw), "M6") || strings.Contains(string(raw), "team-SN-000000") {
		t.Fatalf("the read of the server behind: %s", raw)
	}
	oiaReason(t, "a write of the server behind", behind.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000001", "M9")}}),
		ReasonServerBehind)
	_, err = behind.st.ExtendStorageSchema(ctx, r.kg, r.std)
	oiaReason(t, "the physical addition of the server behind", err, ReasonServerBehind)
	if rec := r.oiaRecord(t, behind.st); rec.RegistryHash != r.org.Registry.Hash().String() {
		t.Fatalf("the server behind wrote its model into the record: %s", rec.RegistryHash)
	}
	if n := sxInt(t, r.admin, `SELECT count(*) FROM `+pgschema.Qualified(pgschema.SchemaName(1), pgschema.TableObjectHist)+` WHERE doc->'`+
		strconv.Itoa(graph.AttrServerModel)+`'->>'v' = 'M9'`) + sxInt(t, r.admin, `SELECT count(*) FROM `+r.oiaServerTable(t)+` WHERE doc->'`+
		strconv.Itoa(graph.AttrServerModel)+`'->>'v' = 'M9'`); n != 0 {
		t.Fatal("the server behind wrote")
	}
}

func (r *oiaRig) oiaServerTable(t *testing.T) string {
	t.Helper()
	server, ok := r.std.Registry.ObjectTypeByName("PhysicalServer")
	if !ok {
		t.Fatal("no PhysicalServer")
	}
	return pgschema.Qualified(pgschema.SchemaName(1), pgschema.TypeTable(server.TypeNo))
}

// oiaRetypedModel is the model m with the attribute "model" of the trait Serialized (a standard attribute that a physical server has)
// as an integer instead of a string: a model that conflicts with every shape of the standard model (not_additive), where an old test took a model whose search
// set alone was another (which no longer closes a KG, ADR-0149).
func oiaRetypedModel(t *testing.T, m SchemaModel) SchemaModel {
	t.Helper()
	defs := m.Registry.Definitions()
	found := false
	for i := range defs.Traits {
		for j := range defs.Traits[i].Properties {
			if p := &defs.Traits[i].Properties[j]; p.AttrNo == graph.AttrServerModel {
				p.ValueType, found = sxID[model.ValueTypeKind](t, "vt.integer"), true
			}
		}
	}
	if !found {
		t.Fatal("the standard model has no model number of a server")
	}
	reg, err := model.NewRegistry(defs)
	noErr(t, "the retyped model", err)
	m.Registry = reg
	return m
}

// Following a set that left an organisation property (a revert) is an addition that keeps the place of the property, its values and
// its index: the server of the new set writes once the KG moved to it, and the server of the set before is now behind.
//
// [REQ-792]
func TestOiaFollowingASetThatLeftAPropertyKeepsItsPlaceAndItsValues(t *testing.T) {
	r := oiaRigOf(t)
	ctx := context.Background()
	ahead := pxtWriterOf(t, r.dsn, oiaFixed(r.org), r.org.Registry, 3)
	_, err := ahead.st.ExtendStorageSchema(ctx, r.kg, r.org)
	noErr(t, "the physical addition", err)
	noErr(t, "the move to D-1", oiaAdopt(t, ahead, r.kg, r.org))
	noErr(t, "a write of the property", ahead.pxtWrite(t, r.kg, r.oiaWithOrg("SN-000000")))
	indexes := r.oiaSearchIndexes(t)
	reverted := r.std
	reverted.DefinitionSetNo, reverted.DefinitionSet = 2, kernel.HashBytes([]byte("oia D-2"))
	rv := pxtWriterOf(t, r.dsn, oiaFixed(reverted), reverted.Registry, 9)
	rec, err := rv.st.ExtendStorageSchema(ctx, r.kg, reverted)
	noErr(t, "the physical addition of the set that left the property", err)
	if rec.RegistryHash != r.std.Registry.Hash().String() || pgschema.Covers(rec.Manifest, oiaManifestOf(t, r.org)) != nil {
		t.Fatalf("the shape lost the property or the record is not of the model: %+v", rec)
	}
	if got := r.oiaSearchIndexes(t); got != indexes {
		t.Fatalf("%d indexes after, %d before", got, indexes)
	}
	oiaReason(t, "a write of the new set before the move", rv.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000002", "M3")}}),
		ReasonFollowPending)
	noErr(t, "the move to D-2", oiaAdopt(t, rv, r.kg, reverted))
	noErr(t, "a write of the new set", rv.pxtWrite(t, r.kg, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000002", "M3")}}))
	oiaReason(t, "a write of the set before", ahead.pxtWrite(t, r.kg, r.oiaWithOrg("SN-000001")), ReasonServerBehind)
	_, err = ahead.st.Snapshot(ctx, graph.ReadPoint{KG: r.kg, Kind: graph.ReadLatest})
	noErr(t, "a read of the set before", err)
	if n := sxInt(t, r.admin, `SELECT count(*) FROM `+r.oiaServerTable(t)+` WHERE doc ? $1`, strconv.Itoa(pxtOrgDoc)); n != 1 {
		t.Fatalf("%d servers keep the value of the property, want 1", n)
	}
}

// oiaManifestOf is the manifest of the plan of the model for the KG 1.
func oiaManifestOf(t *testing.T, m SchemaModel) pgschema.Manifest {
	t.Helper()
	out, err := pgschema.ManifestOf(m.Registry, m.Search, 1)
	noErr(t, "manifest", err)
	return out
}

// A server behind the definitions of the KG that starts leaves the KG as it is, says why, and does not make the query schemas again
// with its model: their marks stay those of the model the shape was brought to.
//
// [REQ-792]
func TestOiaAServerBehindThatStartsLeavesTheKGAndItsQuerySchemas(t *testing.T) {
	pxtParallel(t)
	ctx := context.Background()
	dsn := NewTestDatabase(t)
	std := sxStandard(t, true)
	org := pxtOrgModelOn(t, std)
	org.DefinitionSetNo = 1
	fx, err := graph.NewFixture()
	noErr(t, "fixture", err)
	ahead := pxtWriterOf(t, dsn, oiaFixed(org), org.Registry, 3)
	maker := pxtWriterOf(t, dsn, oiaFixed(std), std.Registry, 1)
	kg, err := maker.st.CreateKG(ctx, graph.KG{ID: sxKG(t, 1), Name: "oiaq", Role: graph.RoleTest, DefinitionSetHash: std.Registry.Hash(),
		CreatedAt: time.Unix(1000, 0)})
	noErr(t, "make the KG", err)
	noErr(t, "a load", maker.pxtWrite(t, kg.ID, fx.World(1, 1, 1)))
	_, err = ahead.st.ExtendStorageSchema(ctx, kg.ID, org)
	noErr(t, "the physical addition", err)
	noErr(t, "the move", oiaAdopt(t, ahead, kg.ID, org))
	admin, err := sql.Open("postgres", dsn)
	noErr(t, "admin", err)
	defer func() { _ = admin.Close() }()
	marks := func() string {
		var out []string
		for _, name := range pgschema.QuerySchemaNames(1) {
			var mark string
			noErr(t, "mark", admin.QueryRow(`SELECT COALESCE(obj_description(oid, 'pg_namespace'), '') FROM pg_namespace WHERE nspname = $1`, name).Scan(&mark))
			out = append(out, name+"="+mark)
		}
		return strings.Join(out, ",")
	}
	before := marks()
	if strings.Contains(before, "=,") || strings.HasSuffix(before, "=") {
		t.Fatalf("a query schema has no mark: %s", before)
	}
	behind := pxtWriterOf(t, dsn, oiaFixed(std), std.Registry, 4)
	done, err := behind.st.AdjustOldSchemas(ctx)
	if err != nil || len(done) != 1 || done[0].Adjusted || !strings.HasPrefix(done[0].Reason, ReasonServerBehind) {
		t.Fatalf("the start of the server behind: %+v, %v", done, err)
	}
	if after := marks(); after != before {
		t.Fatalf("the query schemas were made again by the server behind:\n%s\n%s", before, after)
	}
	if rec, err := behind.st.StorageSchema(ctx, kg.ID); err != nil || rec.RegistryHash != org.Registry.Hash().String() {
		t.Fatalf("the record after the start of the server behind: %+v, %v", rec, err)
	}
}
