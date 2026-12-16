package falkorsink_test

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
)

// hrtBounded is a store that has deleted the records of change up to a number, as the store of PostgreSQL does under its retention (ADR-0240). Its names start with
// hrt.
type hrtBounded struct {
	falkorsink.Source
	feedFloor int64
}

func (b *hrtBounded) HistoryBounds(context.Context, graph.KGID) (graph.HistoryBounds, error) {
	return graph.HistoryBounds{FeedFloor: b.feedFloor}, nil
}

// [REQ-1465]
// A graph that is at a number under the numbers the retention has deleted the records of change up to is not caught up from records that are not there: the KG goes
// into it whole, as it does when the KG went back. A graph at or above the floor is caught up as before.
func TestHrtAGraphBehindTheDeletedRecordsOfChangeIsLoadedWholeAgain(t *testing.T) {
	r := newRig(t)
	r.apply(r.fx.World(1, 2, 2))
	r.must(false)
	st, _, _ := r.cur.ExportState(r.ctx, r.kg.ID, "falkordb:test/praxium_main")
	bounded := &hrtBounded{Source: r.store}
	r.ex.Source = bounded
	r.apply(graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", Objects: []graph.ObjectUpsert{r.fx.Server("SN-000000", "M2")}})
	bounded.feedFloor = st.Seq // the graph is at the floor: the records after it are kept
	if out := r.must(false); out.Full || out.Nodes != 1 {
		t.Fatalf("a graph at the floor is caught up from the records: %+v", out)
	}
	st, _, _ = r.cur.ExportState(r.ctx, r.kg.ID, "falkordb:test/praxium_main")
	r.apply(graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", Objects: []graph.ObjectUpsert{r.fx.Server("SN-000000", "M3")}})
	bounded.feedFloor = st.Seq + 1 // the records after the graph's number were deleted
	out := r.must(false)
	if !out.OK || !out.Full || out.Nodes != 7 || r.fake.Nodes("praxium_main")[r.fx.ServerID("SN-000000").String()].Props["model"] != "M3" {
		t.Fatalf("a graph behind the deleted records is made again from the KG: %+v", out)
	}
}
