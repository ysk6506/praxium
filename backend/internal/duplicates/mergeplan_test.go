package duplicates_test

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// mergeWorld is a world of two servers that are one thing: a made from its serial and b from its host name. Both are in the first rack (a link both have) when both is true;
// else only b is, so its link has to move.
func mergeWorld(t *testing.T, both bool) (w *world, a, b graph.ObjectID, rack1, rack2 graph.ObjectID) {
	t.Helper()
	w = newWorld(t)
	site := w.fx.SiteID("S00")
	rack1, rack2 = w.fx.RackID(site, "R01"), w.fx.RackID(site, "R02")
	sa := w.bySerial("SN-1", "192.0.2.10")
	sb := w.byName("srv-1.example.test", "192.0.2.11")
	sa.SourceRefs, sb.SourceRefs = []string{"src-a/inv/1"}, []string{"src-b/cmdb/9"}
	sa.Attrs[attrAddress] = graph.Attr{Value: "192.0.2.10", Grade: model.GradeFact, Basis: model.BasisConfigured, SourceRef: "src-a/inv/1"}
	sb.Attrs[attrAddress] = graph.Attr{Value: "192.0.2.11", Grade: model.GradeAssumed, Basis: model.BasisConfigured, SourceRef: "src-b/cmdb/9"}
	for _, side := range []struct {
		u   *graph.ObjectUpsert
		ref string
	}{{&sa, "src-a/inv/1"}, {&sb, "src-b/cmdb/9"}} {
		for no, at := range side.u.Attrs { // every value says the record it came from, as the values of an ingest do
			if at.SourceRef == "" {
				at.SourceRef = side.ref
				side.u.Attrs[no] = at
			}
		}
	}
	w.apply(w.fx.Site("S00", "Example Road"), w.fx.Rack(site, "R01"), w.fx.Rack(site, "R02"), sa, sb)
	a, b = w.fx.ServerID("SN-1"), mustObject(t, w, sb)
	link := func(s, r graph.ObjectID, ref string) graph.LinkUpsert {
		l := w.fx.MountedIn(s, r, 3)
		l.SourceRefs = []string{ref}
		return l
	}
	links := []graph.LinkUpsert{link(b, rack1, "src-b/cmdb/9")}
	if both {
		links = append(links, link(a, rack1, "src-a/inv/1"))
	}
	if _, err := w.a.Apply(w.ctx, w.kg.ID, w.lease, graph.Batch{Links: links}); err != nil {
		t.Fatal(err)
	}
	return w, a, b, rack1, rack2
}

func mustObject(t *testing.T, w *world, u graph.ObjectUpsert) graph.ObjectID {
	t.Helper()
	id, err := graph.NewObjectID(u.Type, u.Key)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (w *world) planner() duplicates.MergeJob {
	snap, err := w.store.Snapshot(w.ctx, graph.ReadPoint{KG: w.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		w.t.Fatal(err)
	}
	return duplicates.MergeJob{Reg: w.fx.Reg, Snap: snap}
}

// [REQ-1704]
// The merge of two objects is one batch: the absorbed object is retired and the identity history says it went into the survivor, its links move to the survivor (a link the
// survivor has takes the references of the one that moved) and the identity event maps the old link ids to the new ones; a value only the absorbed object has stays, and of two
// values that are not the same the one of the source that comes first stays and the other is told by its place and its grade, never its value.
func TestMergingTwoObjectsMovesLinksAndValuesAndRetiresTheAbsorbedOne(t *testing.T) {
	w, a, b, rack1, _ := mergeWorld(t, true)
	plan, err := w.planner().Plan(w.ctx, a, b)
	if err != nil || plan.Done || plan.TooLarge {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if plan.Links != 1 || len(plan.Batch.Links) != 1 || len(plan.Batch.RetireLinks) != 1 || len(plan.Batch.Events[0].LinkMap) != 1 {
		t.Fatalf("the links of the plan: %+v", plan)
	}
	if _, err := w.a.Apply(w.ctx, w.kg.ID, w.lease, plan.Batch); err != nil {
		t.Fatal(err)
	}
	snap := w.planner().Snap
	if row, found, _ := snap.Object(w.ctx, b); found && row.SeqTo == 0 {
		t.Fatal("the absorbed object is live")
	}
	row, found, _ := snap.Object(w.ctx, a)
	if !found || row.SeqTo != 0 || row.Attrs[attrHostname].Value != "srv-1.example.test" {
		t.Fatalf("the survivor does not hold the value only the absorbed object had: %+v", row)
	}
	if got := row.Attrs[attrAddress]; got.Value != "192.0.2.10" || got.Grade != model.GradeFact {
		t.Fatalf("the address that stays is the one of the first source: %+v", got)
	}
	if len(plan.Differing) != 1 || plan.Differing[0].Property == "" || plan.Differing[0].LostGrade != model.GradeAssumed || !plan.Differing[0].Survivor {
		t.Fatalf("what differs: %+v", plan.Differing)
	}
	out, _ := snap.LinksOf(w.ctx, a, graph.Out)
	if len(out) != 1 || out[0].Dst != rack1 || len(out[0].SourceRefs) != 2 {
		t.Fatalf("the link both had is one link that keeps the references of both: %+v", out)
	}
	events, _ := snap.IdentityEvents(w.ctx)
	if len(events) != 1 || events[0].Kind != graph.EventMerge || events[0].Retired != b || events[0].Into != a {
		t.Fatalf("the identity history: %+v", events)
	}
	again, err := w.planner().Plan(w.ctx, a, b)
	if err != nil || !again.Done {
		t.Fatalf("a merge that was done is nothing to do: %+v %v", again, err)
	}
}

// [REQ-1704]
// A pair whose absorbed object has more links than the limit is refused as too large and nothing is planned.
func TestAPairWithMoreLinksThanTheLimitIsTooLarge(t *testing.T) {
	w, a, b, _, _ := mergeWorld(t, false)
	job := w.planner()
	job.MaxLinks = 0
	if plan, err := job.Plan(w.ctx, a, b); err != nil || plan.TooLarge || plan.Links != 1 || plan.Batch.Links[0].Src != a {
		t.Fatalf("a link only the absorbed object has moves to the survivor: %+v %v", plan, err)
	}
	job.MaxLinks = -1
	plan, err := job.Plan(w.ctx, a, b)
	if err != nil || !plan.TooLarge || len(plan.Batch.Events) != 0 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
}
