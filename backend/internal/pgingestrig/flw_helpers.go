package pgingestrig

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"time"
)

// flwServer is one server that runs the new flow on a setup: its writer of the KG, its clock and the owner it holds runs as.
type FlwServer struct {
	S     *RdfSetup
	Plans *ingest.PlanBundle
	App   *graph.Applier
	Clock *kernel.ManualClock
	Owner string
	Graph ingest.FlowGraph
	Guard ingest.Guard
	Sizes ingest.FlowSizes
	Waits int
}

// flwServerOf is a server named owner of the setup, with the plans of the sources given (the setup's own when none is).
func FlwServerOf(s *RdfSetup, t TB, owner string, plans map[int64]*ingest.Plan) *FlwServer {
	t.Helper()
	if plans == nil {
		plans = RclPlans(s)
	}
	b, err := ingest.NewPlanBundle(plans)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(RdfT0)
	app, err := graph.NewApplier(s.E.Pst, reg, graph.NewTestKeyProvider("rcp"), clock, kernel.NewSequentialIDs(), graph.Options{Semantic: 1, LeaseTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	return &FlwServer{S: s, Plans: b, App: app, Clock: clock, Owner: owner, Graph: s.E.Pst, Sizes: ingest.FlowSizes{ChunkRows: 2, VolatileLimit: 2}}
}

// flwFlowOf is the runner of the server for the texts of the source.
func FlwFlowOf(v *FlwServer, texts PgiTexts) *ingest.Flow {
	return &ingest.Flow{Store: v.S.E.St, Graph: v.Graph, KG: v.App, Keys: graph.NewTestKeyProvider("rcp"), Plans: v.Plans, Reader: texts,
		Pages: ingest.PageOptions{MaxRows: 2}, Sizes: v.Sizes, Clock: v.Clock, Guard: v.Guard,
		Wait: ingest.FlowWait{Sleep: func(context.Context, time.Duration) error { v.Waits++; return nil }}}
}

// flwOpen opens a run of the setup's source by the server, with the definitions of its plans.
func FlwOpen(v *FlwServer, t TB) ingest.RunLease {
	t.Helper()
	l, err := v.S.E.St.OpenRun(v.S.E.Ctx, ingest.RunOpen{KG: v.S.Kg.ID, Source: v.S.Plan.Source.ID, Owner: v.Owner, Term: time.Minute, DefinitionSet: v.Plans.DefinitionSet()})
	if err != nil {
		t.Fatal(err)
	}
	return l
}
