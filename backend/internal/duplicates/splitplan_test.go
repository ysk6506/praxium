package duplicates_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
)

// splitOf merges b into a, then plans and applies the split of that merge, and gives the objects as they are after it.
func splitOf(t *testing.T, w *world, a, b graph.ObjectID) duplicates.MergeRecord {
	t.Helper()
	rec := mergeOf(t, w, a, b)
	splitBack(t, w, rec, []graph.ObjectID{a})
	return rec
}

// mergeOf merges b into a and gives the record of the merge.
func mergeOf(t *testing.T, w *world, a, b graph.ObjectID) duplicates.MergeRecord {
	t.Helper()
	plan, err := w.planner().Plan(w.ctx, a, b)
	if err != nil || plan.Done || plan.TooLarge {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	res, err := w.a.Apply(w.ctx, w.kg.ID, w.lease, plan.Batch)
	if err != nil {
		t.Fatal(err)
	}
	return duplicates.MergeRecord{Survivor: a.String(), Absorbed: b.String(), MergeSeq: res.ToSeq, State: duplicates.MergeMerged}
}

// splitBack plans and applies the split of a merge.
func splitBack(t *testing.T, w *world, rec duplicates.MergeRecord, chain []graph.ObjectID) {
	t.Helper()
	before, err := w.store.Snapshot(w.ctx, graph.ReadPoint{KG: w.kg.ID, Kind: graph.ReadSeq, Seq: rec.MergeSeq - 1})
	if err != nil {
		t.Fatal(err)
	}
	job := duplicates.SplitJob{Reg: w.fx.Reg, Before: before, Now: w.planner().Snap}
	batch, err := job.Plan(w.ctx, rec, chain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.a.Apply(w.ctx, w.kg.ID, w.lease, batch); err != nil {
		t.Fatal(err)
	}
}

// [REQ-1932] [REQ-1933]
// The split of a merge gives the absorbed object its values and its links back and takes them off the survivor: a link only the absorbed object had goes back to it and
// leaves the survivor, the survivor has none of the values that came from the records of the absorbed object, and the value of its own that it lost to the merge comes back.
func TestASplitTakesTheMovedValuesAndLinksOffTheSurvivorAndGivesThemBack(t *testing.T) {
	w, a, b, rack1, _ := mergeWorld(t, false)
	splitOf(t, w, a, b)
	snap := w.planner().Snap
	sa, _, _ := snap.Object(w.ctx, a)
	sb, _, _ := snap.Object(w.ctx, b)
	if sb.SeqTo != 0 || sb.Attrs[attrHostname].Value != "srv-1.example.test" || sb.Attrs[attrAddress].Value != "192.0.2.11" {
		t.Fatalf("the absorbed object is not as it was: %+v", sb)
	}
	if _, has := sa.Attrs[attrHostname]; has {
		t.Fatalf("the survivor keeps a value that came from the absorbed object: %+v", sa.Attrs)
	}
	if got := sa.Attrs[attrAddress]; got.Value != "192.0.2.10" || got.SourceRef != "src-a/inv/1" {
		t.Fatalf("the survivor's own address: %+v", got)
	}
	if len(sa.SourceRefs) != 1 || sa.SourceRefs[0] != "src-a/inv/1" {
		t.Fatalf("the records of the survivor: %v", sa.SourceRefs)
	}
	if out, _ := snap.LinksOf(w.ctx, a, graph.Out); len(out) != 0 {
		t.Fatalf("the survivor keeps the link of the absorbed object: %+v", out)
	}
	out, _ := snap.LinksOf(w.ctx, b, graph.Out)
	if len(out) != 1 || out[0].Dst != rack1 || len(out[0].SourceRefs) != 1 || out[0].SourceRefs[0] != "src-b/cmdb/9" {
		t.Fatalf("the absorbed object does not have its link: %+v", out)
	}
}

// [REQ-1933]
// A link both objects had is one link of the survivor after the merge that keeps the references of both; the split gives the absorbed object its own link and leaves the
// survivor's link with the references of its own record alone.
func TestASplitOfALinkBothHadLeavesEachItsOwnReference(t *testing.T) {
	w, a, b, rack1, _ := mergeWorld(t, true)
	splitOf(t, w, a, b)
	snap := w.planner().Snap
	outA, _ := snap.LinksOf(w.ctx, a, graph.Out)
	if len(outA) != 1 || outA[0].Dst != rack1 || len(outA[0].SourceRefs) != 1 || outA[0].SourceRefs[0] != "src-a/inv/1" {
		t.Fatalf("the link of the survivor: %+v", outA)
	}
	outB, _ := snap.LinksOf(w.ctx, b, graph.Out)
	if len(outB) != 1 || outB[0].Dst != rack1 || len(outB[0].SourceRefs) != 1 || outB[0].SourceRefs[0] != "src-b/cmdb/9" {
		t.Fatalf("the link of the absorbed object: %+v", outB)
	}
	in, _ := snap.LinksOf(w.ctx, rack1, graph.In)
	if len(in) != 2 {
		t.Fatalf("the rack has %d links in, wanted one of each server: %+v", len(in), in)
	}
}

// [REQ-1933]
// A link whose other end was merged into another object while the two servers were one thing is given back to the object that stands for that end now, and the link the
// survivor holds to it is taken off.
func TestASplitGivesBackALinkToTheObjectThatStandsForAnEndMergedMeanwhile(t *testing.T) {
	w, a, b, rack1, rack2 := mergeWorld(t, false)
	rec := mergeOf(t, w, a, b)
	mergeOf(t, w, rack2, rack1) // the rack goes into the other one while the servers are one
	snap := w.planner().Snap
	if out, _ := snap.LinksOf(w.ctx, a, graph.Out); len(out) != 1 || out[0].Dst != rack2 {
		t.Fatalf("the survivor's link after both merges: %+v", out)
	}
	splitBack(t, w, rec, []graph.ObjectID{a})
	snap = w.planner().Snap
	if out, _ := snap.LinksOf(w.ctx, a, graph.Out); len(out) != 0 {
		t.Fatalf("the survivor keeps the link: %+v", out)
	}
	out, _ := snap.LinksOf(w.ctx, b, graph.Out)
	if len(out) != 1 || out[0].Dst != rack2 || len(out[0].SourceRefs) != 1 || out[0].SourceRefs[0] != "src-b/cmdb/9" {
		t.Fatalf("the absorbed object's link: %+v", out)
	}
}
