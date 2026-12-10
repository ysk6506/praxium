package pgingestrig

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"strings"
)

// rclOldPipeline is the old pipeline with the plans of the two sources of one KG.
type RclOldPipeline struct {
	Runner ingest.Runner
	Kg     graph.KG
	Plans  []*ingest.Plan
	Fetch  *IdnDsFetcher
	Clock  *kernel.ManualClock
}

func RclOldNew(t TB) *RclOldPipeline {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	o := &RclOldPipeline{Clock: kernel.NewManualClock(RdfT0), Fetch: &IdnDsFetcher{Text: map[string]string{}}}
	for _, p := range [][2]string{{RclSourceA, RclMappingA}, {RclSourceB, RclMappingBOwn}} {
		src, err := ingest.ParseSource(strings.NewReader(p[0]))
		if err != nil {
			t.Fatal(err)
		}
		mp, err := ingest.ParseMapping(strings.NewReader(p[1]))
		if err != nil {
			t.Fatal(err)
		}
		plan, err := ingest.Compile(reg, src, mp)
		if err != nil {
			t.Fatal(err)
		}
		o.Plans = append(o.Plans, plan)
	}
	ids := kernel.NewSequentialIDs()
	store := graph.NewScratchStore()
	kgid, _ := kernel.NewID[graph.KGKind](ids, "kg")
	o.Kg, err = store.CreateKG(context.Background(), graph.KG{ID: kgid, Name: "rcl", Role: graph.RoleProduction, State: graph.StateBuilding, DefinitionSetHash: reg.Hash(), CreatedAt: o.Clock.Now()})
	if err != nil {
		t.Fatal(err)
	}
	o.Runner = ingest.Runner{Store: store, Reg: reg, Clock: o.Clock, IDs: ids, Fetcher: o.Fetch, States: ingest.NewMemStateStore()}
	return o
}

// rclOldRows is the links the old KG has now, by id.
func (o *RclOldPipeline) RclLinks(t TB) map[string]graph.LinkRow {
	t.Helper()
	snap, err := o.Runner.Store.Snapshot(context.Background(), graph.ReadPoint{KG: o.Kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	all, err := snap.ScanLinks(context.Background(), graph.LinkID{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]graph.LinkRow{}
	for _, l := range all {
		if l.SeqTo == 0 {
			out[l.ID.String()] = l
		}
	}
	return out
}
