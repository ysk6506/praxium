package duplicates_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The value a merge keeps of two objects whose records are of one source and one rank (ADR-0264). The rule is the order of the values a run chooses by (graph.OrderValues): which
// object a person lets stay, and when each object was last computed, decide nothing, so a run that reads the source again after the merge finds the value it would have
// chosen. Two objects of one source reach a merge when a person decides a candidate their evidence makes; the scan does not leave a pair of one source out. The helpers use the
// world of scan_test.go.

// mpkWorld is two servers made of records of one source (records 1 and 2 of one dataset) that give different host names; the second was computed later than the first.
func mpkWorld(t *testing.T, sameTime bool) (w *world, a, b graph.ObjectID) {
	t.Helper()
	w = newWorld(t)
	sa, sb := w.bySerial("SN-1", "192.0.2.10"), w.byName("srv-2.example.test", "192.0.2.11")
	sa.Attrs[attrHostname] = graph.Attr{Value: "srv-1.example.test", Grade: sa.Attrs[attrAddress].Grade, Basis: sa.Attrs[attrAddress].Basis, SourceRef: "src-a/inv/1", SourceTime: "2026-12-01T00:00:00Z"}
	sb.Attrs[attrHostname] = graph.Attr{Value: "srv-2.example.test", Grade: sb.Attrs[attrAddress].Grade, Basis: sb.Attrs[attrAddress].Basis, SourceRef: "src-a/inv/2", SourceTime: "2026-12-02T00:00:00Z"}
	if sameTime {
		at := sb.Attrs[attrHostname]
		at.SourceTime = "2026-12-01T00:00:00Z"
		sb.Attrs[attrHostname] = at
	}
	sa.SourceRefs, sb.SourceRefs = []string{"src-a/inv/1"}, []string{"src-a/inv/2"}
	w.apply(sa, sb)
	return w, w.fx.ServerID("SN-1"), mustObject(t, w, sb)
}

func (w *world) hostOf(id graph.ObjectID) string {
	w.t.Helper()
	row, found, err := w.planner().Snap.Object(w.ctx, id)
	if err != nil || !found {
		w.t.Fatalf("the object %s: %v %v", id, found, err)
	}
	v, _ := row.Attrs[attrHostname].Value.(string)
	return v
}

// [REQ-1995]
func TestTheValueOfTwoRecordsOfOneSourceAndOneRankIsTheSameWhicheverObjectStays(t *testing.T) {
	var kept []string
	for _, c := range [][2]bool{{true, false}, {false, false}, {true, true}, {false, true}} { // the survivor is the first object, the two were computed at one time
		survivorIsFirst, sameTime := c[0], c[1]
		w, a, b := mpkWorld(t, sameTime)
		survivor, absorbed := a, b
		if !survivorIsFirst {
			survivor, absorbed = b, a
		}
		plan, err := w.planner().Plan(w.ctx, survivor, absorbed)
		if err != nil || plan.Done || plan.TooLarge {
			t.Fatalf("plan: %+v %v", plan, err)
		}
		if _, err := w.a.Apply(w.ctx, w.kg.ID, w.lease, plan.Batch); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, w.hostOf(survivor))
	}
	for i, got := range kept {
		if got != "srv-1.example.test" {
			t.Errorf("case %d: the host name kept is %q, want the one of the record that comes first, whichever object stays and whenever each was computed", i, got)
		}
	}
}

// When the records can be read, the value is the one they give by the rule of a run, which the merge asks for (ValueComputer): not what the two objects say of themselves.
//
// [REQ-1995]
func TestAMergeKeepsTheValueTheRecordsGiveWhenTheyCanBeRead(t *testing.T) {
	w, a, b := mpkWorld(t, false)
	var asked []string
	j := w.planner()
	j.KG, j.Under = w.kg.ID, []string{b.String(), a.String()}
	j.Values = func(_ context.Context, _ graph.KGID, under []string, groups []duplicates.ValueGroup) ([]duplicates.GroupValues, error) {
		asked = under
		if len(groups) != 1 || groups[0].Object != a || !groups[0].Take("src-a/inv/1") || !groups[0].Take("src-a/inv/2") {
			t.Errorf("the computation is asked for the survivor with every record: %+v", groups)
		}
		// the records give the host name of the record that the objects do not say wins (a run would find the second record opened last)
		return []duplicates.GroupValues{{Object: a, Made: true, Attrs: map[int]graph.Attr{attrHostname: {Value: "srv-2.example.test", Grade: "fact", Basis: "configured", SourceRef: "src-a/inv/2"}}}}, nil
	}
	plan, err := j.Plan(w.ctx, a, b)
	if err != nil || plan.Done {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if len(asked) != 2 {
		t.Fatalf("the records asked for: %v", asked)
	}
	if got := plan.Batch.Objects[0].Attrs[attrHostname].Value; got != "srv-2.example.test" {
		t.Errorf("the host name kept is %v, want the one the records give", got)
	}
	var differs bool
	for _, d := range plan.Differing {
		differs = differs || (d.AttrNo == attrHostname && !d.Survivor)
	}
	if !differs {
		t.Errorf("the value that lost is told as the survivor's: %+v", plan.Differing)
	}
}
