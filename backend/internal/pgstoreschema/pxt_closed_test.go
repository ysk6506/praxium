package pgstoreschema

import (
	"context"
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

// An extension is refused, and changes nothing, for a KG that is being made, deleted or restored, one whose statistics are still to
// be made, one whose indexes another run is building, and a model whose difference from the shape is not an addition. Each case
// leaves the relations of the storage schema and the record as they were; the same extension goes through once the case is over.
// A model that left the organisation properties (back to the standard model) is an addition (ADR-0149): no table changes, the
// shape keeps their places, and the record has the hashes of the model.
//
// [REQ-790]
func TestPxtAnExtensionOfAClosedKGOrOfAModelThatIsNotAnAdditionChangesNothing(t *testing.T) {
	st, admin, _ := pxtOpen(t)
	ctx := context.Background()
	kg := pgstorerig.PgsrcKG(t, st, admin, 1, 0)
	head := pgschema.Qualified(pgschema.SchemaName(1), pgschema.TableHead)
	org := pgstorerig.PxtOrgOf(t, 1, 2)
	for _, c := range []struct {
		name      string
		set, undo string
		code      kernel.Code
	}{
		{"being made", `INSERT INTO kg_making (kg_id, expires_at) VALUES ($1, now() + interval '1 hour')`, `DELETE FROM kg_making WHERE kg_id = $1`, graph.CodeKGNotFound},
		{"being deleted", `INSERT INTO kg_deleting (kg_id, started_at) VALUES ($1, now())`, `DELETE FROM kg_deleting WHERE kg_id = $1`, graph.CodeKGNotFound},
		{"being restored", `UPDATE ` + head + ` SET work = 'restoring' WHERE $1 <> ''`, `UPDATE ` + head + ` SET work = '' WHERE $1 <> ''`, pgstore.CodeKGRestoring},
		{"statistics to make", `UPDATE kg_schema_state SET state = 'stats_pending' WHERE kg_id = $1`, `UPDATE kg_schema_state SET state = 'ok' WHERE kg_id = $1`, kernel.CodeConflict},
		{"indexes being built", `UPDATE kg_schema_state SET state = 'building', online_since = now() WHERE kg_id = $1`,
			`UPDATE kg_schema_state SET state = 'ok', online_since = NULL WHERE kg_id = $1`, kernel.CodeConflict},
	} {
		pgstorerig.SxRun(t, admin, c.set, kg.String())
		before := pgstorerig.SxSnapshot(t, admin, pgschema.SchemaName(1))
		_, err := st.ExtendStorageSchema(ctx, kg, org)
		pgstorerig.WantCode(t, c.name, err, c.code)
		if after := pgstorerig.SxSnapshot(t, admin, pgschema.SchemaName(1)); after != before {
			t.Fatalf("%s: the refused extension changed the schema or the record", c.name)
		}
		pgstorerig.SxRun(t, admin, c.undo, kg.String())
	}
	_, err := st.ExtendStorageSchema(ctx, kg, org)
	pgstorerig.NoErr(t, "the extension once the cases are over", err)
	before := pgstorerig.SxSnapshot(t, admin, pgschema.SchemaName(1))
	marks := pxtShape(t, admin, kg, org)
	for name, m := range map[string]pgstore.SchemaModel{"a standard attribute of another value kind": oiaRetypedModel(t, pgstorerig.SxStandard(t, true)), "another value kind": pxtOtherKind(t)} {
		_, err := st.ExtendStorageSchema(ctx, kg, m)
		pgstorerig.WantCode(t, name, err, pgschema.CodeNotAdditive)
		if pgstorerig.SxSnapshot(t, admin, pgschema.SchemaName(1)) != before || pxtShape(t, admin, kg, org) != marks {
			t.Fatalf("%s: the extension that is not an addition changed something", name)
		}
	}
	// back to the standard model (a set that left the organisation properties) is an addition since ADR-0149: the shape keeps them
	back, err := st.ExtendStorageSchema(ctx, kg, pgstorerig.SxStandard(t, true))
	pgstorerig.NoErr(t, "back to the standard model", err)
	tables := func(s string) string { return strings.SplitN(s, "|", 2)[0] }
	if tables(pgstorerig.SxSnapshot(t, admin, pgschema.SchemaName(1))) != tables(before) || pgschema.Covers(back.Manifest, oiaManifestOf(t, org)) != nil ||
		back.RegistryHash != pgstorerig.SxStandard(t, true).Registry.Hash().String() {
		t.Fatalf("back to the standard model changed a table or lost a place: %+v", back)
	}
	_, err = st.ExtendStorageSchema(ctx, graph.KGID{}, org)
	pgstorerig.WantCode(t, "no KG", err, kernel.CodeInvalidValue)
	_, err = st.ExtendStorageSchema(ctx, pgstorerig.SxKG(t, 77), org)
	pgstorerig.WantCode(t, "a KG without a storage schema", err, kernel.CodeNotFound)
	// a storage schema alone (no row of the list, no head row) is not closed by anything and is extended
	alone := pgstorerig.SxKG(t, 78)
	_, err = st.CreateStorageSchema(ctx, alone, pxtLight(pgstorerig.SxStandard(t, true)))
	pgstorerig.NoErr(t, "a storage schema alone", err)
	rec, err := st.ExtendStorageSchema(ctx, alone, pxtLight(org))
	pgstorerig.NoErr(t, "the extension of a storage schema alone", err)
	if rec.RegistryHash != org.Registry.Hash().String() {
		t.Fatalf("the storage schema alone after the extension: %+v", rec)
	}
}

// pxtOtherKind is the model of pxtOrgOf(t, 1, 2) with the value kind of its first organisation property changed.
func pxtOtherKind(t *testing.T) pgstore.SchemaModel {
	t.Helper()
	m := pgstorerig.PxtOrgOf(t, 1, 2)
	defs := m.Registry.Definitions()
	for i, o := range defs.ObjectTypes {
		for j, p := range o.Properties {
			if p.AttrNo == model.OrgNumberBase {
				defs.ObjectTypes[i].Properties[j].ValueType = pgstorerig.SxID[model.ValueTypeKind](t, "vt.integer")
			}
		}
	}
	reg, err := model.NewRegistry(defs)
	pgstorerig.NoErr(t, "the model with another value kind", err)
	m.Registry = reg
	return m
}

// The physical addition takes no lease: it goes through while another owner holds the lease of the KG. The definitions the KG
// writes with move under the lease only: a request without the lease is refused and writes no row. A set whose model is the one
// of the shape (its mappings alone changed) needs no physical work: the extension writes nothing, and the move is one row.
//
// [REQ-790]
func TestPxtTheAdditionTakesNoLeaseAndASetOfTheSameModelIsARowOfTheRecordOnly(t *testing.T) {
	st, admin, _ := pxtOpen(t)
	ctx := context.Background()
	kg := pgstorerig.PgsrcKG(t, st, admin, 1, 0)
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	lease, err := st.AcquireLease(ctx, graph.LeaseRequest{KG: kg, Owner: "runner-a", Semantic: 1, TTL: time.Hour, Now: now})
	pgstorerig.NoErr(t, "the lease of another owner", err)
	org := pgstorerig.PxtOrgOf(t, 1, 2)
	if _, err := st.ExtendStorageSchema(ctx, kg, org); err != nil {
		t.Fatalf("the addition while another owner holds the lease: %v", err)
	}
	other := lease
	other.Owner = "runner-b"
	adopt := graph.AdoptRequest{KG: kg, Lease: other, SetNo: 2, SetHash: kernel.HashBytes([]byte("pxt D-2")), ModelHash: org.Registry.Hash(),
		Cause: graph.DefinitionsFollow, Now: now}
	_, err = st.AdoptDefinitions(ctx, adopt)
	pgstorerig.WantCode(t, "a move without the lease", err, graph.CodeLeaseLost)
	events, err := st.DefinitionEvents(ctx, kg)
	pgstorerig.NoErr(t, "the record", err)
	if len(events) != 0 {
		t.Fatalf("a refused move wrote %d rows", len(events))
	}
	at := pgstorerig.SxText(t, admin, `SELECT applied_at::text FROM kg_schema_state WHERE kg_id = $1`, kg.String())
	for i, set := range []string{"pxt D-2", "pxt D-3"} {
		steps := &pxtSteps{}
		pxtWatch(st, steps)
		if _, err := st.ExtendStorageSchema(ctx, kg, org); err != nil || steps.counts[pgstore.SchemaStepQuery] != 0 {
			t.Fatalf("the addition for %s, whose model is the shape's: %v %v", set, err, steps.counts)
		}
		st.SchemaSeen = nil
		adopt.Lease, adopt.SetNo, adopt.SetHash = lease, int64(2+i), kernel.HashBytes([]byte(set))
		moved, err := st.AdoptDefinitions(ctx, adopt)
		pgstorerig.NoErr(t, "the move under the lease", err)
		if moved.DefinitionSetHash != adopt.SetHash {
			t.Fatalf("the KG writes with %s after the move to %s", moved.DefinitionSetHash, set)
		}
	}
	events, err = st.DefinitionEvents(ctx, kg)
	pgstorerig.NoErr(t, "the record", err)
	if len(events) != 2 || events[1].ModelHash != org.Registry.Hash() || events[1].SetNo != 3 {
		t.Fatalf("the record after two sets of the same model: %+v", events)
	}
	if got := pgstorerig.SxText(t, admin, `SELECT applied_at::text FROM kg_schema_state WHERE kg_id = $1`, kg.String()); got != at {
		t.Fatal("a set of the same model wrote the record of the shape")
	}
}
