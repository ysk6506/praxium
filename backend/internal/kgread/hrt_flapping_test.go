package kgread_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// hrtFloored is a light change line whose records the retention has deleted up to a number (ADR-0240).
type hrtFloored struct {
	flapStore
	floor int64
}

func (s hrtFloored) HistoryBounds(context.Context, graph.KGID) (graph.HistoryBounds, error) {
	return graph.HistoryBounds{FeedFloor: s.floor, FloorAt: time.Date(2029, 12, 1, 8, 0, 0, 0, time.UTC)}, nil
}

// [REQ-1465]
// The window of the flapping question starts at the oldest change whose light changes are kept, and the answer says where it starts: the states are counted over the
// part of the window that is there, and no record that was deleted is taken for a state that did not change.
func TestHrtTheWindowOfTheFlappingStartsWhereTheLightChangesAreKept(t *testing.T) {
	w := newWorld(t)
	w.readsTheSnapshots(t)
	ctx := context.Background()
	found, p := w.svc.AskFind(ctx, w.req("main"), body(`{"object_type":"PhysicalServer","shape":"items","limit":1}`))
	if p != nil || len(found.Data.Items) < 1 {
		t.Fatalf("servers: %+v", p)
	}
	obj, err := kernel.ParseID[graph.ObjectKind](found.Data.Items[0].ObjectID)
	if err != nil {
		t.Fatal(err)
	}
	var lines []graph.LightChange
	for n, m := range []string{"on", "off", "on", "off", "on"} { // three flips from the beginning, one in what is kept after the change 2
		lines = append(lines, graph.LightChange{Seq: int64(n + 1), Object: obj, AttrNo: graph.AttrServerPower, ValueMark: m})
	}
	base := flapStore{w.svc.KGs.(*graph.ScratchStore), lines}
	for _, c := range []struct {
		floor, from int64
		flapping    int
	}{{0, 0, 1}, {2, 2, 0}} {
		w.svc.KGs = hrtFloored{base, c.floor}
		res, p := w.svc.Flapping(ctx, w.req("main"), query.FlappingInput{Changes: 100000, MinFlips: 2})
		if p != nil || res.Data.FromSeq != c.from || res.Data.Flapping != c.flapping {
			t.Errorf("the light changes are kept from %d: %+v %+v, wanted the window from %d with %d flapping", c.floor, res.Data, p, c.from, c.flapping)
		}
	}
}
