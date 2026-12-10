package observe_test

import (
	"bytes"
	"context"
	"math"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/devload"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/memstore"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/worldgen"
)

// loadedWorld loads a generated world (synthetic, from a seed) into a memory store.
func loadedWorld(t *testing.T) (*memstore.Store, graph.KG, *model.Registry, *kernel.ManualClock) {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	w, err := worldgen.Build(reg, worldgen.DefaultParams(9, 500))
	if err != nil {
		t.Fatal(err)
	}
	files := worldgen.NewMemStore()
	if _, err := w.Run(files, worldgen.RunOptions{Truth: true}); err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(epoch)
	ctx := context.Background()
	store := memstore.New()
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	kg, err := devload.NewKG(ctx, store, reg, ids, clock, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (devload.Loader{Store: store, Reg: reg, Clock: clock, IDs: ids, BatchItems: 200}).Load(ctx, kg.ID, bytes.NewReader(files.Files[worldgen.TruthFile].Bytes())); err != nil {
		t.Fatal(err)
	}
	return store, kg, reg, clock
}

// [REQ-150] the quality of a KG is measured from a snapshot of it: the fill of every attribute, the shares of facts, assumptions and unknowns that make the
// whole of the objects of the type, the objects no link reaches and the objects that share a name, for the change number the head is at.
func TestQualityOfAGeneratedWorld(t *testing.T) {
	ctx := context.Background()
	store, kg, reg, clock := loadedWorld(t)
	st := observe.NewMem()
	svc := observe.New(observe.Config{Store: st, Reader: store, KGs: store, Registry: func() *model.Registry { return reg }, Clock: clock})
	got, err := svc.MeasureQuality(ctx, kg.ID.String(), false)
	if err != nil || len(got) == 0 {
		t.Fatalf("%v %d", err, len(got))
	}
	head, _ := store.Head(ctx, kg.ID)
	fills, grades := 0, map[string][3]float64{}
	for _, s := range got {
		if err := s.Validate(); err != nil {
			t.Fatalf("%+v: %v", s, err)
		}
		if s.Seq != head.ReadableThrough || s.Window != observe.WindowVersion {
			t.Errorf("a point is not at the head: %+v", s)
		}
		switch s.Metric {
		case observe.MAttributeFill:
			fills++
			if s.Value < 0 || s.Value > 1 || s.Den == 0 {
				t.Errorf("a fill: %+v", s)
			}
		case observe.MGradeFact, observe.MGradeAssumed, observe.MGradeUnknown:
			g := grades[s.ID]
			g[map[string]int{observe.MGradeFact: 0, observe.MGradeAssumed: 1, observe.MGradeUnknown: 2}[s.Metric]] = s.Value
			grades[s.ID] = g
		}
	}
	if fills == 0 || len(grades) != fills {
		t.Fatalf("%d fills, %d grade sets", fills, len(grades))
	}
	for id, g := range grades {
		if sum := g[0] + g[1] + g[2]; math.Abs(sum-1) > 1e-9 {
			t.Errorf("%s: fact, assumed and unknown add up to %v, not 1", id, sum)
		}
	}
	total := int64(0)
	for _, s := range got {
		if s.Metric == observe.MObjectsTotal {
			total += s.Num
		}
	}
	if total < 500 {
		t.Errorf("the objects of the types add up to %d", total)
	}
	// the same head is not measured twice; force makes a new point
	if again, err := svc.MeasureQuality(ctx, kg.ID.String(), false); err != nil || again != nil {
		t.Errorf("a head that was measured: %v %d", err, len(again))
	}
	clock.Advance(time.Minute)
	if again, err := svc.MeasureQuality(ctx, kg.ID.String(), true); err != nil || len(again) != len(got) {
		t.Errorf("forced: %v %d", err, len(again))
	}
}

// [REQ-150] two points of the quality are read together and compared: the series of a metric has its points in order and the newest with the one before it.
func TestQualityPointsAreCompared(t *testing.T) {
	ctx := context.Background()
	clock := kernel.NewManualClock(epoch)
	svc, st := newService(t, runDefs(), clock)
	put := func(seq int64, version string, at time.Time, num int64) {
		s := observe.Signal{KG: "kg-test-1", Kind: observe.ResAttribute, ID: "Rack.name", Metric: observe.MAttributeFill, Window: observe.WindowVersion, At: at, Seq: seq, Version: version, Num: num, Den: 100, Value: float64(num) / 100}
		if err := st.AppendSignals(ctx, []observe.Signal{s}); err != nil {
			t.Fatal(err)
		}
	}
	put(10, "", epoch, 80)
	put(20, "ver-1", epoch.Add(time.Hour), 90)
	ans, err := svc.Quality(ctx, "main", observe.QualityQuery{Metrics: []string{observe.MAttributeFill}, Compare: true}, observe.WholeScope())
	if err != nil || len(ans.Series) != 1 {
		t.Fatalf("%v %+v", err, ans)
	}
	s := ans.Series[0]
	if len(s.Points) != 2 || s.Points[0].Seq != 10 || s.Points[1].Version != "ver-1" || s.Compare == nil || math.Abs(s.Compare.Delta-0.1) > 1e-9 || s.Compare.Previous.Seq != 10 {
		t.Errorf("the series: %+v", s)
	}
	if len(ans.Measured) != 2 || ans.Measured[0].Seq != 20 {
		t.Errorf("the points measured: %+v", ans.Measured)
	}
	if _, err := svc.Quality(ctx, "main", observe.QualityQuery{Metrics: []string{observe.MRunResult}}, observe.WholeScope()); err == nil {
		t.Error("a metric of a run is not a metric of the quality")
	}
	if ans, _ := svc.Quality(ctx, "main", observe.QualityQuery{Metrics: []string{observe.MAttributeFill}, Since: epoch.Add(30 * time.Minute)}, observe.WholeScope()); len(ans.Series) != 1 || len(ans.Series[0].Points) != 1 {
		t.Errorf("a window: %+v", ans)
	}
}
