package pgstore

import (
	"context"
	"strconv"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The tests of the value gate of the writes (ADR-0145): the storage does not take a value of an attribute that the physical shape
// of the KG (the manifest of its record) has no place for. Their names start with pxt, as the other tests of the physical
// addition do.

// pxtOrgDoc is the number of the organisation property the writer's model has and the KG's shape has not; pxtNoState is a number
// that no table of values of the KG has.
const (
	pxtOrgDoc  = model.OrgNumberBase + 41
	pxtNoState = model.OrgNumberBase + 42
)

// pxtOrgModel is the standard model with an organisation property on PhysicalServer. An organisation property is never volatile
// (a property that changes all the time comes with flow ingestion), so it lives in the document of the rows.
func pxtOrgModel(t *testing.T, base *model.Registry) *model.Registry {
	t.Helper()
	doc := sxProp(t, "pr.org.physical_server.pxt_owner", "org.pxt_owner", pxtOrgDoc, "vt.string", model.ChangeSlow)
	reg, errs := model.ComposeRegistry(base.Definitions(), []model.Overlay{model.NewOverlay(model.TargetObjectType, "ot.physical_server", []model.Property{doc})})
	if len(errs) > 0 {
		t.Fatalf("the model with the organisation properties: %v", errs)
	}
	return reg
}

// pxtAttr is an attribute of a row that a source gave.
func pxtAttr(v any) graph.Attr {
	return graph.Attr{Value: v, Grade: model.GradeFact, Basis: model.BasisConfigured, SourceTime: "2030-01-01T00:00:00Z", SourceRef: "pxt"}
}

// A writer whose model has a property that the shape of the KG has not is refused when it writes a value of it, in the document of
// a row, and nothing of its batch is written; the same batch without that value is written. The rows of the first batch go in
// through the same writer, so the refusal is the value's and not the writer's. A chunk with a volatile value of an attribute that
// no table of values of the KG has is refused the same way.
//
// [REQ-790]
func TestPxtAWriteOfAValueThatTheShapeOfTheKGHasNoPlaceForIsRefused(t *testing.T) {
	r := v2wRigOf(t, graph.Options{})
	org := pxtOrgModel(t, r.fx.Reg)
	app, err := graph.NewApplier(r.st, org, graph.NewTestKeyProvider("v2w"), r.clock, kernel.NewRandomIDs(kernel.NewSeededRng(12)), graph.Options{Semantic: 1})
	noErr(t, "applier", err)
	noErr(t, "release", r.app.Release(r.ctx, r.lease))
	lease, err := app.Acquire(r.ctx, r.kg.ID)
	noErr(t, "lease", err)
	world := r.fx.World(1, 1, 2)
	if _, err := app.Apply(r.ctx, r.kg.ID, lease, world); err != nil {
		t.Fatalf("the standard part of the writer's model is written: %v", err)
	}
	head, err := r.st.Head(r.ctx, r.kg.ID)
	noErr(t, "head", err)
	server := r.fx.Server("SN-000000", "M9")
	server.Attrs[pxtOrgDoc] = pxtAttr("team-a")
	_, err = app.Apply(r.ctx, r.kg.ID, lease, graph.Batch{Objects: []graph.ObjectUpsert{server}})
	wantCode(t, "a value in the document that the shape has no place for", err, kernel.CodeInvalidValue)
	next := head.Clone()
	next.AppliedSeq, next.ReadableThrough = head.AppliedSeq+1, head.ReadableThrough+1
	err = r.st.ApplyChunk(r.ctx, graph.ChunkWrite{KG: r.kg.ID, Generation: 1, ExpectedSeq: head.AppliedSeq, Lease: lease, Now: r.clock.Now(),
		Batch:    &graph.ChangeBatch{Seq: next.AppliedSeq, Kind: graph.BatchSync, ApplyID: "pxt", ChunkNo: 0, ChunkCount: 1, AppliedAt: r.clock.Now()},
		Volatile: []graph.VolatileRow{{Object: r.fx.ServerID("SN-000000"), AttrNo: pxtNoState, Value: 0.5, Grade: model.GradeFact, Basis: model.BasisObserved}},
		Head:     next})
	wantCode(t, "a value in the table of values that the shape has no place for", err, kernel.CodeInvalidValue)
	after, err := r.st.Head(r.ctx, r.kg.ID)
	noErr(t, "head after", err)
	if after.AppliedSeq != head.AppliedSeq || after.Hash.Sum != head.Hash.Sum {
		t.Fatalf("a refused batch moved the head from %d to %d", head.AppliedSeq, after.AppliedSeq)
	}
	if n := r.v2wCount(t, `SELECT count(*) FROM `+r.a.typeTable(r.serverNo)+` WHERE doc ? $1`, strconv.Itoa(pxtOrgDoc)); n != 0 {
		t.Fatalf("%d rows keep a value the shape has no place for", n)
	}
	delete(server.Attrs, pxtOrgDoc)
	if _, err := app.Apply(r.ctx, r.kg.ID, lease, graph.Batch{Objects: []graph.ObjectUpsert{server}}); err != nil {
		t.Fatalf("the same batch without the value: %v", err)
	}
}

// The staged apply has the same gate: a staged object whose document has a value of an attribute that the shape of the KG has no
// place for is refused with the chunk it is in, which writes nothing, and is not taken for a head that moved.
//
// [REQ-790]
func TestPxtAStagedObjectWithAValueThatTheShapeHasNoPlaceForIsRefusedWithItsChunk(t *testing.T) {
	p := sapStaged(t)
	ctx := context.Background()
	k := p.staged
	sapExec(t, k, `UPDATE {stage_object} SET {doc} = {doc} || '{"`+strconv.Itoa(pxtOrgDoc)+`": {"v": "team-a", "g": "fact", "b": "configured"}}'::jsonb
		WHERE {obj_no} = (SELECT max(so.{obj_no}) FROM {stage_object} so JOIN {ingest_diff} d ON d.{entity_no} = so.{obj_no} AND d.{kind} = {KO}
			AND d.{chunk_no} = (SELECT min({chunk_no}) FROM {ingest_diff}))`)
	start, err := k.st.StagedProgress(ctx, k.sapApply("sap-run"))
	noErr(t, "progress", err)
	before, err := k.st.Head(ctx, k.kg.ID)
	noErr(t, "head", err)
	_, err = k.st.ApplyStagedChunk(ctx, k.sapApply("sap-run"), start)
	wantCode(t, "the chunk with the value", err, kernel.CodeInvalidValue)
	after, err := k.st.Head(ctx, k.kg.ID)
	noErr(t, "head after", err)
	if after.AppliedSeq != before.AppliedSeq || after.NextChunkNo != before.NextChunkNo {
		t.Fatalf("the refused chunk moved the head: %+v", after)
	}
	sapExec(t, k, `UPDATE {stage_object} SET {doc} = {doc} - '`+strconv.Itoa(pxtOrgDoc)+`'`)
	if end := sapRun(t, k, "sap-run"); end.State != graph.StagedDone {
		t.Fatalf("the difference without the value: %+v", end)
	}
}
