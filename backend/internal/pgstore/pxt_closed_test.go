package pgstore

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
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
	kg := pgsrcKG(t, st, admin, 1, 0)
	head := pgschema.Qualified(pgschema.SchemaName(1), pgschema.TableHead)
	org := pxtOrgOf(t, 1, 2)
	for _, c := range []struct {
		name      string
		set, undo string
		code      kernel.Code
	}{
		{"being made", `INSERT INTO kg_making (kg_id, expires_at) VALUES ($1, now() + interval '1 hour')`, `DELETE FROM kg_making WHERE kg_id = $1`, graph.CodeKGNotFound},
		{"being deleted", `INSERT INTO kg_deleting (kg_id, started_at) VALUES ($1, now())`, `DELETE FROM kg_deleting WHERE kg_id = $1`, graph.CodeKGNotFound},
		{"being restored", `UPDATE ` + head + ` SET work = 'restoring' WHERE $1 <> ''`, `UPDATE ` + head + ` SET work = '' WHERE $1 <> ''`, CodeKGRestoring},
		{"statistics to make", `UPDATE kg_schema_state SET state = 'stats_pending' WHERE kg_id = $1`, `UPDATE kg_schema_state SET state = 'ok' WHERE kg_id = $1`, kernel.CodeConflict},
		{"indexes being built", `UPDATE kg_schema_state SET state = 'building', online_since = now() WHERE kg_id = $1`,
			`UPDATE kg_schema_state SET state = 'ok', online_since = NULL WHERE kg_id = $1`, kernel.CodeConflict},
	} {
		sxRun(t, admin, c.set, kg.String())
		before := sxSnapshot(t, admin, pgschema.SchemaName(1))
		_, err := st.ExtendStorageSchema(ctx, kg, org)
		wantCode(t, c.name, err, c.code)
		if after := sxSnapshot(t, admin, pgschema.SchemaName(1)); after != before {
			t.Fatalf("%s: the refused extension changed the schema or the record", c.name)
		}
		sxRun(t, admin, c.undo, kg.String())
	}
	_, err := st.ExtendStorageSchema(ctx, kg, org)
	noErr(t, "the extension once the cases are over", err)
	before := sxSnapshot(t, admin, pgschema.SchemaName(1))
	marks := pxtShape(t, admin, kg, org)
	for name, m := range map[string]SchemaModel{"a standard attribute of another value kind": oiaRetypedModel(t, sxStandard(t, true)), "another value kind": pxtOtherKind(t)} {
		_, err := st.ExtendStorageSchema(ctx, kg, m)
		wantCode(t, name, err, pgschema.CodeNotAdditive)
		if sxSnapshot(t, admin, pgschema.SchemaName(1)) != before || pxtShape(t, admin, kg, org) != marks {
			t.Fatalf("%s: the extension that is not an addition changed something", name)
		}
	}
	// back to the standard model (a set that left the organisation properties) is an addition since ADR-0149: the shape keeps them
	back, err := st.ExtendStorageSchema(ctx, kg, sxStandard(t, true))
	noErr(t, "back to the standard model", err)
	tables := func(s string) string { return strings.SplitN(s, "|", 2)[0] }
	if tables(sxSnapshot(t, admin, pgschema.SchemaName(1))) != tables(before) || pgschema.Covers(back.Manifest, oiaManifestOf(t, org)) != nil ||
		back.RegistryHash != sxStandard(t, true).Registry.Hash().String() {
		t.Fatalf("back to the standard model changed a table or lost a place: %+v", back)
	}
	_, err = st.ExtendStorageSchema(ctx, graph.KGID{}, org)
	wantCode(t, "no KG", err, kernel.CodeInvalidValue)
	_, err = st.ExtendStorageSchema(ctx, sxKG(t, 77), org)
	wantCode(t, "a KG without a storage schema", err, kernel.CodeNotFound)
	// a storage schema alone (no row of the list, no head row) is not closed by anything and is extended
	alone := sxKG(t, 78)
	_, err = st.CreateStorageSchema(ctx, alone, pxtLight(sxStandard(t, true)))
	noErr(t, "a storage schema alone", err)
	rec, err := st.ExtendStorageSchema(ctx, alone, pxtLight(org))
	noErr(t, "the extension of a storage schema alone", err)
	if rec.RegistryHash != org.Registry.Hash().String() {
		t.Fatalf("the storage schema alone after the extension: %+v", rec)
	}
}

// pxtOtherKind is the model of pxtOrgOf(t, 1, 2) with the value kind of its first organisation property changed.
func pxtOtherKind(t *testing.T) SchemaModel {
	t.Helper()
	m := pxtOrgOf(t, 1, 2)
	defs := m.Registry.Definitions()
	for i, o := range defs.ObjectTypes {
		for j, p := range o.Properties {
			if p.AttrNo == model.OrgNumberBase {
				defs.ObjectTypes[i].Properties[j].ValueType = sxID[model.ValueTypeKind](t, "vt.integer")
			}
		}
	}
	reg, err := model.NewRegistry(defs)
	noErr(t, "the model with another value kind", err)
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
	kg := pgsrcKG(t, st, admin, 1, 0)
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	lease, err := st.AcquireLease(ctx, graph.LeaseRequest{KG: kg, Owner: "runner-a", Semantic: 1, TTL: time.Hour, Now: now})
	noErr(t, "the lease of another owner", err)
	org := pxtOrgOf(t, 1, 2)
	if _, err := st.ExtendStorageSchema(ctx, kg, org); err != nil {
		t.Fatalf("the addition while another owner holds the lease: %v", err)
	}
	other := lease
	other.Owner = "runner-b"
	adopt := graph.AdoptRequest{KG: kg, Lease: other, SetNo: 2, SetHash: kernel.HashBytes([]byte("pxt D-2")), ModelHash: org.Registry.Hash(),
		Cause: graph.DefinitionsFollow, Now: now}
	_, err = st.AdoptDefinitions(ctx, adopt)
	wantCode(t, "a move without the lease", err, graph.CodeLeaseLost)
	events, err := st.DefinitionEvents(ctx, kg)
	noErr(t, "the record", err)
	if len(events) != 0 {
		t.Fatalf("a refused move wrote %d rows", len(events))
	}
	at := sxText(t, admin, `SELECT applied_at::text FROM kg_schema_state WHERE kg_id = $1`, kg.String())
	for i, set := range []string{"pxt D-2", "pxt D-3"} {
		steps := &pxtSteps{}
		pxtWatch(st, steps)
		if _, err := st.ExtendStorageSchema(ctx, kg, org); err != nil || steps.counts[schemaStepQuery] != 0 {
			t.Fatalf("the addition for %s, whose model is the shape's: %v %v", set, err, steps.counts)
		}
		st.schemaSeen = nil
		adopt.Lease, adopt.SetNo, adopt.SetHash = lease, int64(2+i), kernel.HashBytes([]byte(set))
		moved, err := st.AdoptDefinitions(ctx, adopt)
		noErr(t, "the move under the lease", err)
		if moved.DefinitionSetHash != adopt.SetHash {
			t.Fatalf("the KG writes with %s after the move to %s", moved.DefinitionSetHash, set)
		}
	}
	events, err = st.DefinitionEvents(ctx, kg)
	noErr(t, "the record", err)
	if len(events) != 2 || events[1].ModelHash != org.Registry.Hash() || events[1].SetNo != 3 {
		t.Fatalf("the record after two sets of the same model: %+v", events)
	}
	if got := sxText(t, admin, `SELECT applied_at::text FROM kg_schema_state WHERE kg_id = $1`, kg.String()); got != at {
		t.Fatal("a set of the same model wrote the record of the shape")
	}
}
