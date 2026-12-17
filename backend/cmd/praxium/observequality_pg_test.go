package main

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/devload"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/worldgen"
)

// [REQ-150] [REQ-1280] [ADR-0219] the quality of a KG that the database counts is the quality that reading every object and link gives: the same points, each
// with the same value, over a generated world in PostgreSQL (a world of every kind of type, with links, names that repeat and attributes of every grade).
func TestTheQualityThePostgresCountsIsTheQualityOfReadingEverything(t *testing.T) {
	pgconn.TestInParallel(t)
	ctx := context.Background()
	store := pgstore.NewTestStore(t)
	if store == nil {
		t.Skip("ADR-0159: this environment has no PostgreSQL")
	}
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	w, err := worldgen.Build(reg, worldgen.DefaultParams(7, 1500))
	if err != nil {
		t.Fatal(err)
	}
	files := worldgen.NewMemStore()
	if _, err := w.Run(files, worldgen.RunOptions{Truth: true}); err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2031, 3, 1, 0, 0, 0, 0, time.UTC))
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	kg, err := devload.NewKG(ctx, store, reg, ids, clock, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (devload.Loader{Store: store, Reg: reg, Clock: clock, IDs: ids}).Load(ctx, kg.ID, bytes.NewReader(files.Files[worldgen.TruthFile].Bytes())); err != nil {
		t.Fatal(err)
	}
	snap, err := store.Snapshot(ctx, graph.ReadPoint{KG: kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	counter, ok := snap.(graph.QualityCounter)
	if !ok {
		t.Fatalf("%T does not count the quality", snap)
	}
	if _, newest, err := counter.QualityCounts(ctx); err != nil || !newest {
		t.Fatalf("the newest state of a KG that nothing writes: %v %v", newest, err)
	}
	in := observe.MeasureInput{KG: kg.ID.String(), At: clock.Now(), Seq: snap.Info().Seq, Registry: reg}
	counted, err := observe.Measure(ctx, snap, in)
	if err != nil {
		t.Fatal(err)
	}
	read, err := observe.Measure(ctx, hidingCounter{snap}, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(counted) < 50 || len(counted) != len(read) {
		t.Fatalf("%d points counted and %d read", len(counted), len(read))
	}
	key := func(s observe.Signal) string {
		return fmt.Sprintf("%s/%s/%s/%s|%d/%d|%.9f", s.Kind, s.ID, s.Detail, s.Metric, s.Num, s.Den, s.Value)
	}
	var a, b []string
	for i := range counted {
		a, b = append(a, key(counted[i])), append(b, key(read[i]))
	}
	sort.Strings(a)
	sort.Strings(b)
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("the point %d differs: counted %s, read %s", i, a[i], b[i])
		}
	}
}
