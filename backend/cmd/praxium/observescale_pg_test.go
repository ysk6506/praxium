package main

import (
	"bytes"
	"context"
	"flag"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/devload"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/worldgen"
)

// The measure of the quality of a KG at scale (ADR-0219): the time it takes and the most memory it holds, by reading every object and link (the way it was
// measured before) and by the counts of the database. It is a benchmark with a size given by a flag, because a world of a million objects needs minutes to load:
//
//	go test ./cmd/praxium -run '^$' -bench QualityMeasureScale -benchtime 1x -args -quality-scale 100000
var qualityScale = flag.Int64("quality-scale", 3000, "the scale of the generated world the benchmark of the measure of the quality loads")

// hidingCounter is a snapshot that does not show the capability of counting, so that the measure reads it page by page as it did before ADR-0219.
type hidingCounter struct{ graph.Snapshot }

// peakHeap samples the heap of the process while a measure runs and gives the most it saw, in bytes, above what it held at the start.
type peakHeap struct {
	stop chan struct{}
	done chan struct{}
	peak atomic.Uint64
}

func startPeak() *peakHeap {
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	p := &peakHeap{stop: make(chan struct{}), done: make(chan struct{})}
	p.peak.Store(base.HeapAlloc)
	go func() {
		defer close(p.done)
		for {
			select {
			case <-p.stop:
				return
			case <-time.After(20 * time.Millisecond):
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				if m.HeapAlloc > p.peak.Load() {
					p.peak.Store(m.HeapAlloc)
				}
			}
		}
	}()
	return p
}

func (p *peakHeap) end(base uint64) float64 {
	close(p.stop)
	<-p.done
	return float64(p.peak.Load()-min(base, p.peak.Load())) / (1 << 20)
}

func BenchmarkQualityMeasureScale(b *testing.B) {
	ctx := context.Background()
	reg, err := model.LoadStandard()
	if err != nil {
		b.Fatal(err)
	}
	w, err := worldgen.Build(reg, worldgen.DefaultParams(7, *qualityScale))
	if err != nil {
		b.Fatal(err)
	}
	files := worldgen.NewMemStore()
	man, err := w.Run(files, worldgen.RunOptions{Truth: true})
	if err != nil {
		b.Fatal(err)
	}
	truth := files.Files[worldgen.TruthFile].Bytes()
	files = nil
	store := pgstore.NewTestStore(b)
	if store == nil {
		b.Skip("ADR-0159: this environment has no PostgreSQL")
	}
	clock := kernel.NewManualClock(time.Date(2031, 3, 1, 0, 0, 0, 0, time.UTC))
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	kg, err := devload.NewKG(ctx, store, reg, ids, clock, "dev")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	if _, err := (devload.Loader{Store: store, Reg: reg, Clock: clock, IDs: ids}).Load(ctx, kg.ID, bytes.NewReader(truth)); err != nil {
		b.Fatal(err)
	}
	truth = nil
	b.Logf("loaded %d objects and %d links in %v", man.Counts.Objects, man.Counts.Links, b.Elapsed().Round(time.Second))
	snap, err := store.Snapshot(ctx, graph.ReadPoint{KG: kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		b.Fatal(err)
	}
	in := observe.MeasureInput{KG: kg.ID.String(), At: clock.Now(), Seq: snap.Info().Seq, Registry: reg}
	for _, c := range []struct {
		name string
		run  func() (int, error)
	}{
		{"before-read-all", func() (int, error) { return legacyMeasure(ctx, snap) }},
		{"scan-by-page", func() (int, error) { out, err := observe.Measure(ctx, hidingCounter{snap}, in); return len(out), err }},
		{"counts", func() (int, error) { out, err := observe.Measure(ctx, snap, in); return len(out), err }},
	} {
		b.Run(c.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				runtime.GC()
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				pk := startPeak()
				b.ResetTimer()
				n, err := c.run()
				if err != nil {
					b.Fatal(err)
				}
				b.ReportMetric(b.Elapsed().Seconds(), "s")
				b.ReportMetric(pk.end(m.HeapAlloc), "MB-peak")
				b.ReportMetric(float64(n), "signals")
			}
		})
	}
}

// legacyMeasure is the reading the measure did before ADR-0219: a map of the type of every object, a map of the names of each type and a map of every object a
// link is at. It gives how many types it counted, and it is here to measure what the memory and the time of it were.
func legacyMeasure(ctx context.Context, snap graph.Snapshot) (int, error) {
	owner := map[graph.ObjectID]int{}
	names := map[int]map[string]int64{}
	var after graph.ObjectID
	for {
		rows, err := snap.ScanObjects(ctx, after, 2000)
		if err != nil {
			return 0, err
		}
		for _, r := range rows {
			after = r.ID
			if names[r.TypeNo] == nil {
				names[r.TypeNo] = map[string]int64{}
			}
			names[r.TypeNo][strings.ToLower(r.Name)]++
			owner[r.ID] = r.TypeNo
		}
		if len(rows) < 2000 {
			break
		}
	}
	linked := map[graph.ObjectID]bool{}
	var lafter graph.LinkID
	for {
		rows, err := snap.ScanLinks(ctx, lafter, 2000)
		if err != nil {
			return 0, err
		}
		for _, l := range rows {
			lafter = l.ID
			linked[l.Src], linked[l.Dst] = true, true
		}
		if len(rows) < 2000 {
			break
		}
	}
	orphans := 0
	for id := range owner {
		if !linked[id] {
			orphans++
		}
	}
	_ = orphans
	return len(names), nil
}
