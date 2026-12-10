package pgingestrig

import (
	"context"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"strings"
)

// rcpApply does to the registry what the later steps will do with what the computation staged, so that the next run finds it: the
// objects the run made, with the names and the first keys they were staged with, and the grades.
func RcpApply(s *RdfSetup, t TB) {
	t.Helper()
	ExpApply(s, t)
	s.E.Exec(t, fmt.Sprintf(`UPDATE "s_%[1]d".object o SET name = x.name, min_grade = x.min_grade, first_key = COALESCE(o.first_key, x.first_key)
		FROM "s_%[1]d".stage_object x WHERE x.obj_no = o.obj_no`, s.Ref.KGNo))
}

// rcpOldPipeline is the old pipeline of a plan with its KG, and what it needs to be given a capture of each dataset.
type RcpOldPipeline struct {
	Runner ingest.Runner
	Kg     graph.KG
	Plan   *ingest.Plan
	Fetch  *IdnDsFetcher
	Clock  *kernel.ManualClock
	Made   map[string]bool
}

func RcpOldNew(t TB, source, mapping string) *RcpOldPipeline {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	src, err := ingest.ParseSource(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	mp, err := ingest.ParseMapping(strings.NewReader(mapping))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := ingest.Compile(reg, src, mp)
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(RdfT0)
	ids := kernel.NewSequentialIDs()
	store := graph.NewScratchStore()
	kgid, _ := kernel.NewID[graph.KGKind](ids, "kg")
	kg, err := store.CreateKG(context.Background(), graph.KG{ID: kgid, Name: "rcp", Role: graph.RoleProduction, State: graph.StateBuilding, DefinitionSetHash: reg.Hash(), CreatedAt: clock.Now()})
	if err != nil {
		t.Fatal(err)
	}
	fetch := &IdnDsFetcher{Text: map[string]string{}}
	return &RcpOldPipeline{Runner: ingest.Runner{Store: store, Reg: reg, Clock: clock, IDs: ids, Fetcher: fetch, States: ingest.NewMemStateStore()}, Kg: kg, Plan: plan, Fetch: fetch, Clock: clock, Made: map[string]bool{}}
}
