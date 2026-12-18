package pgduplicates_test

import (
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgduplicates"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

func (r *rig) keysOf(ref string) int {
	r.t.Helper()
	var no int64
	if err := r.db.QueryRowContext(r.ctx, `SELECT kg_no FROM kg_catalog WHERE kg_id = $1`, r.kg.ID.String()).Scan(&no); err != nil {
		r.t.Fatal(err)
	}
	schema := pgschema.SchemaName(no)
	var n int
	q := `SELECT count(*) FROM ` + pgschema.Qualified(schema, pgschema.TableObjectKey) + ` k JOIN ` + pgschema.Qualified(schema, pgschema.TableObject) + ` o ON o.obj_no = k.obj_no WHERE o.ref = $1`
	if err := r.db.QueryRowContext(r.ctx, q, ref).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

func (r *rig) job(rows *duplicates.StaticDecisions, store *dupStore) *duplicates.Reconciler {
	r.t.Helper()
	clock, ids := kernel.NewManualClock(epoch()), kernel.NewRandomIDs(kernel.NewSeededRng(21))
	writer, err := graph.NewApplier(r.st, r.fx.Reg, graph.NewTestKeyProvider("dup-apply"), clock, ids, graph.Options{Semantic: 1})
	if err != nil {
		r.t.Fatal(err)
	}
	return &duplicates.Reconciler{Reg: func() *model.Registry { return r.fx.Reg }, Reader: r.st, Writer: writer, Decisions: rows, Ledger: store.Store, Cands: store.Store, Clock: clock}
}

// [REQ-1704]
// On the database a merge moves the lines of the identification index of the absorbed object to the survivor and keeps what it moved, so that a key that comes again
// finds the survivor; a split gives the lines back and the ledger says split. The pair is told as applied, and the old id is in the identity history.
func TestAMergeMovesTheLinesOfTheIndexAndASplitGivesThemBack(t *testing.T) {
	r := newRig(t)
	a, b := r.bySerial("SN-1", "192.0.2.10"), r.byName("srv-1.example.test", "192.0.2.11")
	r.apply(a, b)
	aid, _ := graph.NewObjectID(a.Type, a.Key)
	bid, _ := graph.NewObjectID(b.Type, b.Key)
	if r.keysOf(aid.String()) != 1 || r.keysOf(bid.String()) != 1 {
		t.Fatalf("the index before: %d and %d lines", r.keysOf(aid.String()), r.keysOf(bid.String()))
	}
	if err := r.app.Release(r.ctx, r.lease); err != nil {
		t.Fatal(err)
	}
	rows, store := &duplicates.StaticDecisions{}, newDupStore(r)
	job := r.job(rows, store)
	server, _ := r.fx.Reg.ObjectTypeByName("PhysicalServer")
	x, y := duplicates.Pair(aid, bid)
	row := func(verdict string) duplicates.Decision {
		return duplicates.Decision{TypeID: server.ID.String(), TypeName: "PhysicalServer", Row: duplicates.ExceptionRow{Pair: []string{x.String(), y.String()}, Verdict: verdict, Survivor: aid.String(), Reason: "one chassis"}}
	}
	rows.Set(row("same"))
	sum, err := job.Pass(r.ctx, r.kg.ID)
	if err != nil || sum.Merged != 1 {
		t.Fatalf("merge: %+v %v", sum, err)
	}
	if r.keysOf(aid.String()) != 2 || r.keysOf(bid.String()) != 0 {
		t.Fatalf("the index after the merge: %d and %d lines", r.keysOf(aid.String()), r.keysOf(bid.String()))
	}
	recs, _ := store.Records(r.ctx, r.kg.ID)
	if len(recs) != 1 || recs[0].State != duplicates.MergeMerged || recs[0].Survivor != aid.String() {
		t.Fatalf("the record: %+v", recs)
	}
	got, err := store.ApplyOf(r.ctx, r.kg.ID, duplicates.CandidateID(server.ID.String(), aid, bid))
	if err != nil || got[duplicates.CandidateID(server.ID.String(), aid, bid)].State != duplicates.ApplyApplied {
		t.Fatalf("how far the pair is: %+v %v", got, err)
	}
	if sum, err = job.Pass(r.ctx, r.kg.ID); err != nil || sum.Merged != 0 {
		t.Fatalf("a pass again: %+v %v", sum, err)
	}
	rows.Set(row("different"))
	if sum, err = job.Pass(r.ctx, r.kg.ID); err != nil || sum.Split != 1 {
		t.Fatalf("split: %+v %v", sum, err)
	}
	if r.keysOf(aid.String()) != 1 || r.keysOf(bid.String()) != 1 {
		t.Fatalf("the index after the split: %d and %d lines", r.keysOf(aid.String()), r.keysOf(bid.String()))
	}
	if recs, _ = store.Records(r.ctx, r.kg.ID); len(recs) != 1 || recs[0].State != duplicates.MergeSplit || recs[0].SplitSeq == 0 {
		t.Fatalf("the record after the split: %+v", recs)
	}
}

// limitOf is the upsert of a usage limit under a scheduler for a project: its key has two contexts (ADR-0262).
func (r *rig) limitOf(scheduler, project graph.ObjectID, name string) graph.ObjectUpsert {
	t, _ := r.fx.Reg.ObjectTypeByName("UsageLimit")
	return graph.ObjectUpsert{Type: t.ID, Name: name, Key: []graph.KeyPart{
		{Kind: graph.PartContext, Ref: "lt.managed_by", Objects: []graph.ObjectID{scheduler}},
		{Kind: graph.PartContext, Ref: "lt.applies_to", Objects: []graph.ObjectID{project}},
		{Kind: graph.PartProperty, Ref: "pr.usage_limit.limit_kind", Value: "quota"}}}
}

// [REQ-1987]
// The lines of the index of an object whose key has two contexts move to the survivor in a merge and come back in a split as the lines of any other object do: the
// ledger moves them by type, first parent and signature, and the signature already holds the second parent (ADR-0262, ADR-0255).
func TestAMergeMovesTheLinesOfAKeyWithTwoContextsAndASplitGivesThemBack(t *testing.T) {
	r := newRig(t)
	st, _ := r.fx.Reg.ObjectTypeByName("Scheduler")
	pt, _ := r.fx.Reg.ObjectTypeByName("Project")
	sched, _ := graph.NewObjectID(st.ID, []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.scheduler.cluster_name", Value: "c1"}})
	p1, _ := graph.NewObjectID(pt.ID, []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.project.project_code", Value: "P1"}})
	p2, _ := graph.NewObjectID(pt.ID, []graph.KeyPart{{Kind: graph.PartProperty, Ref: "pr.project.project_code", Value: "P2"}})
	a, b := r.limitOf(sched, p1, "limit a"), r.limitOf(sched, p2, "limit b")
	r.apply(a, b)
	aid, _ := graph.NewObjectID(a.Type, a.Key)
	bid, _ := graph.NewObjectID(b.Type, b.Key)
	if aid == bid || r.keysOf(aid.String()) != 1 || r.keysOf(bid.String()) != 1 {
		t.Fatalf("the two limits differ in the second parent only: %d and %d lines", r.keysOf(aid.String()), r.keysOf(bid.String()))
	}
	if err := r.app.Release(r.ctx, r.lease); err != nil {
		t.Fatal(err)
	}
	rows, store := &duplicates.StaticDecisions{}, newDupStore(r)
	job := r.job(rows, store)
	x, y := duplicates.Pair(aid, bid)
	row := func(verdict string) duplicates.Decision {
		return duplicates.Decision{TypeID: a.Type.String(), TypeName: "UsageLimit", Row: duplicates.ExceptionRow{Pair: []string{x.String(), y.String()}, Verdict: verdict, Survivor: aid.String(), Reason: "one limit"}}
	}
	rows.Set(row("same"))
	if sum, err := job.Pass(r.ctx, r.kg.ID); err != nil || sum.Merged != 1 {
		t.Fatalf("merge: %+v %v", sum, err)
	}
	if r.keysOf(aid.String()) != 2 || r.keysOf(bid.String()) != 0 {
		t.Fatalf("the index after the merge: %d and %d lines", r.keysOf(aid.String()), r.keysOf(bid.String()))
	}
	rows.Set(row("different"))
	if sum, err := job.Pass(r.ctx, r.kg.ID); err != nil || sum.Split != 1 {
		t.Fatalf("split: %+v %v", sum, err)
	}
	if r.keysOf(aid.String()) != 1 || r.keysOf(bid.String()) != 1 {
		t.Fatalf("the index after the split: %d and %d lines", r.keysOf(aid.String()), r.keysOf(bid.String()))
	}
}

// dupStore is the store of the database the job is given, as one value.
type dupStore struct{ *pgduplicates.Store }

func newDupStore(r *rig) *dupStore { return &dupStore{pgduplicates.NewStore(r.pool)} }

func epoch() time.Time { return time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC) }
