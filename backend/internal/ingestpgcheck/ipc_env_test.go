package ingestpgcheck

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/devload"
	"github.com/ysk6506/praxium/backend/internal/filesource"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of this unit run on a real server, each on a database of its own (beside one another, ADR-0120). Every helper, type and
// constant they add starts with ipc.

// ipcStart is the time of the first run of a test, the one the old pipeline's runs of the same files were at.
var ipcStart = time.Date(2031, 3, 1, 0, 0, 0, 0, time.UTC)

// ipcEnv is a test database with the store of the KGs, the record of the runs of the sources, and the KG the files are read into.
type ipcEnv struct {
	t     *testing.T
	ctx   context.Context
	reg   *model.Registry
	pst   *pgstore.Store
	ing   *pgingest.Store
	clock *kernel.ManualClock
	ids   kernel.IDGenerator
	keys  graph.KeyProvider
	app   *graph.Applier
	kg    graph.KG
}

// ipcOpen opens the stores on a new database the migrations ran on and makes the KG the runs read into, as the development loader's
// NewKG makes one (production, building until its first version).
func ipcOpen(t *testing.T) *ipcEnv {
	t.Helper()
	pgconn.TestInParallel(t)
	ctx := context.Background()
	dsn := pgconn.NewMigratedTestDatabase(t)
	models, err := pgstore.StandardModels(false)
	if err != nil {
		t.Fatal(err)
	}
	pst, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, Models: models, LeaseClock: pgstore.LeaseClockCaller})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pst.Close() })
	pool, err := pgconn.Open(ctx, pgconn.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	e := &ipcEnv{t: t, ctx: ctx, reg: reg, pst: pst, ing: pgingest.New(pool), clock: kernel.NewManualClock(ipcStart), ids: kernel.NewSequentialIDs(),
		keys: graph.NewTestKeyProvider("praxium-ingest")}
	if e.app, err = graph.NewApplier(pst, reg, e.keys, e.clock, e.ids, graph.Options{Semantic: 1, LeaseTTL: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if e.kg, err = devload.NewKG(ctx, pst, reg, e.ids, e.clock, "ingested"); err != nil {
		t.Fatal(err)
	}
	return e
}

// ipcSource is a source put to the KG of the environment: its plan, compiled for the new flow, and the bundle of the plans of the KG.
type ipcSource struct {
	plan   *ingest.Plan
	bundle *ingest.PlanBundle
	ref    pgingest.SourceRef
}

// ipcAttach compiles the definitions for the new flow (CompileScale) and puts the source to the KG.
func ipcAttach(e *ipcEnv, source, mapping string) *ipcSource {
	e.t.Helper()
	src, err := ingest.ParseSource(strings.NewReader(source))
	if err != nil {
		e.t.Fatal(err)
	}
	mp, err := ingest.ParseMapping(strings.NewReader(mapping))
	if err != nil {
		e.t.Fatal(err)
	}
	plan, err := ingest.CompileScale(e.reg, src, mp)
	if err != nil {
		e.t.Fatal(err)
	}
	var datasets []string
	for _, d := range plan.Source.Datasets {
		datasets = append(datasets, d.ID)
	}
	ref, err := e.ing.AttachSource(e.ctx, e.kg.ID, plan.Source.ID, datasets)
	if err != nil {
		e.t.Fatal(err)
	}
	bundle, err := ingest.NewPlanBundle(map[int64]*ingest.Plan{ref.SrcNo: plan})
	if err != nil {
		e.t.Fatal(err)
	}
	return &ipcSource{plan: plan, bundle: bundle, ref: ref}
}

// ipcReader is the file adapter of the new flow over files kept in memory: a dataset is read from the file named by its id, and a
// dataset with no file is not given.
func ipcReader(files map[string]string) filesource.PageSource {
	names := map[string]string{}
	for ds := range files {
		names[ds] = ds
	}
	open := func(name string) (io.ReadCloser, error) {
		text, ok := files[name]
		if !ok {
			return nil, fmt.Errorf("no file %s", name)
		}
		return io.NopCloser(strings.NewReader(text)), nil
	}
	return filesource.PageSource{Open: open, Files: names}
}

// ipcRun opens a run of the source at the time of the clock and runs it to its end with the safeguards of the command line, the
// reasons accept names let by. The run must end.
func ipcRun(e *ipcEnv, s *ipcSource, files map[string]string, accept ...string) ingest.FlowResult {
	e.t.Helper()
	policy, err := ingest.CommandLinePolicy(accept)
	if err != nil {
		e.t.Fatal(err)
	}
	f := &ingest.Flow{Store: e.ing, Graph: e.pst, KG: e.app, Keys: e.keys, Plans: s.bundle, Reader: ipcReader(files), Clock: e.clock,
		Guard: &ingest.Safeguard{Policy: policy, Live: e.ing}, Wait: ingest.FlowWait{Sleep: func(context.Context, time.Duration) error { return nil }}}
	l, err := e.ing.OpenRun(e.ctx, ingest.RunOpen{KG: e.kg.ID, Source: s.plan.Source.ID, Owner: "ipc", Term: time.Minute, DefinitionSet: s.bundle.DefinitionSet()})
	if err != nil {
		e.t.Fatal(err)
	}
	res, err := f.Run(e.ctx, l, nil)
	if err != nil || res.End.Stage == "" {
		e.t.Fatalf("the run was left (%q) or did not end: %+v, %v", res.Left, res.End, err)
	}
	return res
}

// ipcSucceeded runs and holds the run to a success.
func ipcSucceeded(e *ipcEnv, s *ipcSource, files map[string]string, accept ...string) ingest.RunReport {
	e.t.Helper()
	res := ipcRun(e, s, files, accept...)
	if res.End.Stage != ingest.RunSucceeded {
		e.t.Fatalf("the run ended as %s (%s): %s", res.End.Stage, res.End.Code, res.End.Verdict)
	}
	return res.Report
}

// ipcHead is the state hash of the KG, held to the rows it has (Verify), as the first 16 hex digits of the sum and the rows.
func ipcHead(e *ipcEnv) string {
	e.t.Helper()
	h, err := e.pst.Head(e.ctx, e.kg.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.app.Verify(e.ctx, e.kg.ID); err != nil {
		e.t.Fatalf("the KG is not what its head says: %v", err)
	}
	return fmt.Sprintf("%x/%d", h.Hash.Sum[:8], h.Hash.Rows)
}

// ipcProblems is the problems of a report by code, sorted.
func ipcProblems(r ingest.RunReport) string {
	var out []string
	for _, p := range r.Problems {
		out = append(out, fmt.Sprintf("%s=%d", p.Code, p.Count))
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}
