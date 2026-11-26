package pgingest

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the runner of the new flow on a real server (ADR-0129). Every helper, type and constant they add starts with flw, so that
// none meets a name of another test file of this folder; the methods they declare (flwGraph.RenewLease, flwGuard.Judge) have names no
// other test file of the folder declares or calls.

// flwServer is one server that runs the new flow on a setup: its writer of the KG, its clock and the owner it holds runs as.
type flwServer struct {
	s     *rdfSetup
	plans *ingest.PlanBundle
	app   *graph.Applier
	clock *kernel.ManualClock
	owner string
	graph ingest.FlowGraph
	guard ingest.Guard
	sizes ingest.FlowSizes
	waits int
}

// flwServerOf is a server named owner of the setup, with the plans of the sources given (the setup's own when none is).
func flwServerOf(s *rdfSetup, t *testing.T, owner string, plans map[int64]*ingest.Plan) *flwServer {
	t.Helper()
	if plans == nil {
		plans = rclPlans(s)
	}
	b, err := ingest.NewPlanBundle(plans)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(rdfT0)
	app, err := graph.NewApplier(s.e.pst, reg, graph.NewTestKeyProvider("rcp"), clock, kernel.NewSequentialIDs(), graph.Options{Semantic: 1, LeaseTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	return &flwServer{s: s, plans: b, app: app, clock: clock, owner: owner, graph: s.e.pst, sizes: ingest.FlowSizes{ChunkRows: 2, VolatileLimit: 2}}
}

// flwFlowOf is the runner of the server for the texts of the source.
func flwFlowOf(v *flwServer, texts pgiTexts) *ingest.Flow {
	return &ingest.Flow{Store: v.s.e.st, Graph: v.graph, KG: v.app, Keys: graph.NewTestKeyProvider("rcp"), Plans: v.plans, Reader: texts,
		Pages: ingest.PageOptions{MaxRows: 2}, Sizes: v.sizes, Clock: v.clock, Guard: v.guard,
		Wait: ingest.FlowWait{Sleep: func(context.Context, time.Duration) error { v.waits++; return nil }}}
}

// flwOpen opens a run of the setup's source by the server, with the definitions of its plans.
func flwOpen(v *flwServer, t *testing.T) ingest.RunLease {
	t.Helper()
	l, err := v.s.e.st.OpenRun(v.s.e.ctx, ingest.RunOpen{KG: v.s.kg.ID, Source: v.s.plan.Source.ID, Owner: v.owner, Term: time.Minute, DefinitionSet: v.plans.DefinitionSet()})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// flwWhole opens a run of the texts at a time and runs it to its end, which must be a success.
func flwWhole(v *flwServer, t *testing.T, texts pgiTexts, at time.Time) ingest.FlowResult {
	t.Helper()
	v.clock.Set(at)
	l := flwOpen(v, t)
	res, err := flwFlowOf(v, texts).Run(v.s.e.ctx, l, nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run of %s ended at %+v: %v", at, res, err)
	}
	return res
}

// flwHead is the state hash of the KG, which is checked against the rows it has (Verify).
func flwHead(v *flwServer, t *testing.T) graph.HashState {
	t.Helper()
	h, err := v.s.e.pst.Head(v.s.e.ctx, v.s.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.app.Verify(v.s.e.ctx, v.s.kg.ID); err != nil {
		t.Fatalf("the KG is not what its head says: %v", err)
	}
	return h.Hash
}

// flwHashText is the first 16 hex digits of a state hash and its rows.
func flwHashText(h graph.HashState) string { return fmt.Sprintf("%x/%d", h.Sum[:8], h.Rows) }

// flwTakeOver makes the leases of the run and of the KG run out, as the passing of time does when the server that held them is gone, and
// takes the run over by the server.
func flwTakeOver(v *flwServer, t *testing.T, no int64) ingest.RunLease {
	t.Helper()
	v.s.e.expire(t, no)
	v.s.e.exec(t, fmt.Sprintf(`UPDATE "s_%d".%s SET lease_until = now() - interval '1 second' WHERE lease_until IS NOT NULL`, v.s.ref.KGNo, pgschema.TableLease))
	l, err := v.s.e.st.AcquireRun(v.s.e.ctx, no, v.owner, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// flwStage is the stage the record of a run says.
func flwStage(s *rdfSetup, t *testing.T, no int64) ingest.RunStage {
	t.Helper()
	return ingest.RunStage(s.e.text(t, `SELECT stage FROM sync_run WHERE run_no = $1`, no))
}

// flwGraph is the store of the KG with a hook on the renewal of the lease of the KG, which the runner does between two chunks of the apply
// and two intervals of the volatile values.
type flwGraph struct {
	*pgstore.Store
	renewed func()
}

func (g *flwGraph) RenewLease(ctx context.Context, l graph.Lease, ttl time.Duration, now time.Time) (graph.Lease, error) {
	g.renewed()
	return g.Store.RenewLease(ctx, l, ttl, now)
}

// flwGuard is a guard whose verdict is given, and which calls a hook first.
type flwGuard struct {
	verdict ingest.GuardVerdict
	called  func(ingest.RunReport)
}

func (g *flwGuard) Judge(_ context.Context, r ingest.RunReport) (ingest.GuardVerdict, error) {
	if g.called != nil {
		g.called(r)
	}
	return g.verdict, nil
}

// flwWatchAll sets the hook of the tests on the statements of every step that has one.
func flwWatchAll(st *Store, seen identObserver) {
	st.identSeen, st.rcpSeen, st.rclSeen, st.isoSeen, st.diffSeen, st.stlSeen = seen, seen, seen, seen, seen, seen
}

// flwCutAt is a hook that cancels the context at the n-th statement it is told (from 1), as a server that goes down.
func flwCutAt(n int, cancel context.CancelFunc) identObserver {
	seen := 0
	return func(*sql.Tx, string, string, []any) {
		if seen++; seen == n {
			cancel()
		}
	}
}
