package ingest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The ports of the runner of the new flow as fakes that note what they were asked (ADR-0129). Every helper, type and constant here starts
// with flw. The fakes declare no method whose name a test of this folder calls (DiffRawBucket, Acquire and Check are reached through the
// fakes of other tests that have them: rdfDiffer, a *graph.Applier and sxScript).

const flwSource = `{"id":"src_flw","name":"flw","adapter":"file","datasets":[
 {"id":"ds_racks","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"rack_name"}]},
 {"id":"ds_servers","parser":"csv","natural_key":["asset_id"],"deletion":"none","columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"}]}
]}`

const flwMapping = `{"feeds":[
 {"id":"f_rack","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_name"},{"attribute":"asset_tag","column":"asset_id"}],
  "identity":[{"components":[{"property":"asset_tag","column":"asset_id"}],"priority":1}]},
 {"id":"f_server","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"serial_number","column":"serial"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}
]}`

// flwSrc is the number of the source of the fake run.
const flwSrc = 7

// flwPlanOf is the plan of the source of the fakes, with the mapping given, compiled for the new flow.
func flwPlanOf(t *testing.T, mapping string) *Plan {
	t.Helper()
	p, err := sxCompile(t, flwSource, mapping, true)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// flwBundle is the bundle of the plan of the source of the fakes.
func flwBundle(t *testing.T) *PlanBundle {
	t.Helper()
	b, err := NewPlanBundle(map[int64]*Plan{flwSrc: flwPlanOf(t, flwMapping)})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// flwFake is the store of the ingestion and the store of the KG of a run, in memory. A step is done once it is begun, unless units says how
// many units it still has. fail gives the errors a call (by its name) returns, one each time it is called; hook is called first, by name.
type flwFake struct {
	*rdfDiffer
	t      *testing.T
	kg     graph.KGID
	log    []string
	fail   map[string][]error
	hook   map[string]func()
	stage  RunStage
	job    int
	owns   bool
	recv   bool
	defSet kernel.Hash
	src    int64
	at     time.Time
	end    RunEnd
	lost   bool
	gate   int
	units  map[string]int
	begun  map[string]bool
	seen   string
	scheme string
	defs   string
	settle SettleJob
	// chunks is how many chunks the difference has, applied how many are applied; intervals how many intervals of volatile values there are.
	chunks, applied, intervals int
	tally                      map[string]int
}

// flwFakeOf is a fake of a run that was just opened, with the definitions of the bundle.
func flwFakeOf(t *testing.T, b *PlanBundle) *flwFake {
	return &flwFake{rdfDiffer: &rdfDiffer{stage: RunComputing, buckets: 1, failAt: -1}, t: t, fail: map[string][]error{}, hook: map[string]func(){},
		stage: RunReceiving, defSet: b.DefinitionSet(), src: flwSrc, units: map[string]int{}, begun: map[string]bool{}, chunks: 3, intervals: 2}
}

// flwNote notes a call and gives what the test armed for it.
func (f *flwFake) flwNote(name string) error {
	f.log = append(f.log, name)
	if h := f.hook[name]; h != nil {
		h()
	}
	if errs := f.fail[name]; len(errs) > 0 {
		f.fail[name] = errs[1:]
		return errs[0]
	}
	if f.lost {
		return kernel.Errorf(CodeRunLeaseLost, "another server holds the run")
	}
	return nil
}

// flwCalls is the calls noted, of the names that begin with one of the prefixes.
func (f *flwFake) flwCalls(prefixes ...string) string {
	var out []string
	for _, c := range f.log {
		for _, p := range prefixes {
			if strings.HasPrefix(c, p) {
				out = append(out, c)
				break
			}
		}
	}
	return strings.Join(out, " ")
}

// the record of runs

func (f *flwFake) OpenRun(context.Context, RunOpen) (RunLease, error) {
	return RunLease{}, f.flwNote("OpenRun")
}
func (f *flwFake) AcquireRun(context.Context, int64, string, time.Duration) (RunLease, error) {
	return RunLease{}, f.flwNote("AcquireRun")
}
func (f *flwFake) RenewRun(context.Context, RunLease) error { return f.flwNote("RenewRun") }
func (f *flwFake) ReceivePlace(context.Context, int64) (RunPlace, error) {
	return RunPlace{}, f.flwNote("ReceivePlace")
}
func (f *flwFake) EndRun(context.Context, RunLease, RunEnd) error { return f.flwNote("EndRun") }

func (f *flwFake) AdvanceRun(_ context.Context, _ RunLease, from, to RunStage) error {
	if err := f.flwNote("Advance:" + string(to)); err != nil {
		return err
	}
	switch {
	case f.stage != from:
		return kernel.Errorf(CodeRunStage, "the run is %s", f.stage)
	case to == RunComputing && f.gate > 0:
		f.gate--
		return kernel.Errorf(CodeKGGateTaken, "the gate is taken")
	}
	f.stage = to
	return nil
}

func (f *flwFake) RunState(context.Context, int64) (RunState, error) {
	job := f.job
	if job == 0 && f.rdfDiffer.begun {
		job = RunJobRawDiff
	}
	st := RunState{KG: f.kg, SrcNo: f.src, DefinitionSet: f.defSet, At: f.at, Stage: f.stage, CalcJob: job, OwnsCalc: f.owns || f.rdfDiffer.begun,
		SettleJob: f.settle}
	st.Done.Receive = f.recv
	return st, f.flwNote("RunState")
}

func (f *flwFake) RunTotals(context.Context, int64) (RunTotals, error) {
	return RunTotals{At: f.at, Problems: f.tally, Diff: DiffCounts{Rows: f.chunks, Chunks: f.chunks}}, f.flwNote("RunTotals")
}

func (f *flwFake) FixRunTime(_ context.Context, _ RunLease, at time.Time) (time.Time, error) {
	if err := f.flwNote("FixRunTime"); err != nil {
		return time.Time{}, err
	}
	if f.at.IsZero() {
		f.at = at
	}
	return f.at, nil
}

func (f *flwFake) TallyProblems(context.Context, RunLease) (map[string]int, error) {
	f.tally = map[string]int{"invalid_value": 1}
	return f.tally, f.flwNote("TallyProblems")
}

func (f *flwFake) EndRunEmptied(_ context.Context, _ RunLease, end RunEnd) error {
	if err := f.flwNote("EndRunEmptied"); err != nil {
		return err
	}
	f.end, f.stage = end, end.Stage
	return nil
}

func (f *flwFake) Receive(context.Context, RunLease, Intake) (IntakeReport, error) {
	if err := f.flwNote("Receive"); err != nil {
		return IntakeReport{}, err
	}
	f.recv = true
	if f.gate > 0 {
		f.gate--
		return IntakeReport{}, kernel.Errorf(CodeKGGateTaken, "the gate is taken")
	}
	f.stage = RunComputing
	return IntakeReport{}, nil
}

// flwStep is the place of a step of the computing that has the job given: begun while the run is at that job.
func (f *flwFake) flwStep(name string, job int) (begun, finished bool) {
	begun = f.job == job && f.begun[name]
	return begun, begun && f.units[name] == 0
}

func (f *flwFake) flwBegin(name string, job int) error {
	if err := f.flwNote("Begin:" + name); err != nil {
		return err
	}
	f.job, f.begun[name] = job, true
	return nil
}

func (f *flwFake) flwUnit(name string) error {
	if err := f.flwNote("Unit:" + name); err != nil {
		return err
	}
	f.units[name]--
	return nil
}

// the identification

func (f *flwFake) BeginIdentify(context.Context, RunLease, IdentifyStart) error {
	return f.flwBegin("identify", RunJobIdentify)
}
func (f *flwFake) IdentifyPlace(context.Context, int64) (IdentifyPlace, error) {
	b, d := f.flwStep("identify", RunJobIdentify)
	return IdentifyPlace{Stage: f.stage, Begun: b, Finished: d}, nil
}
func (f *flwFake) IdentifyStep(context.Context, RunLease) error { return f.flwUnit("identify") }
func (f *flwFake) RebuildPage(context.Context, RunLease) (RebuildPage, error) {
	return RebuildPage{}, f.flwNote("RebuildPage")
}
func (f *flwFake) PutRebuilt(context.Context, RunLease, int, []RebuiltRow) error {
	return f.flwNote("PutRebuilt")
}
func (f *flwFake) SettleRead(context.Context, RunLease, int64) (SettlePage, error) {
	return SettlePage{}, f.flwNote("SettleRead")
}
func (f *flwFake) PutSettled(context.Context, RunLease, []SettledPair, SettleEnd) error {
	return f.flwNote("PutSettled")
}
func (f *flwFake) AskPage(context.Context, RunLease) ([]AskRow, error) {
	return nil, f.flwNote("AskPage")
}
func (f *flwFake) PutAnswers(context.Context, RunLease, []Answer) error {
	return f.flwNote("PutAnswers")
}
func (f *flwFake) IdentifyReport(context.Context, int64) (IdentifyCounts, error) {
	return IdentifyCounts{}, nil
}

// the expansion

func (f *flwFake) BeginExpand(context.Context, RunLease, ExpandStart) error {
	return f.flwBegin("expand", RunJobExpand)
}
func (f *flwFake) ExpandPlace(context.Context, RunLease) (ExpandPlace, error) {
	b, d := f.flwStep("expand", RunJobExpand)
	return ExpandPlace{Stage: f.stage, Begun: b, Finished: d}, nil
}
func (f *flwFake) ExpandStep(context.Context, RunLease) error { return f.flwUnit("expand") }
func (f *flwFake) ExpandReport(context.Context, RunLease) (ExpandCounts, error) {
	return ExpandCounts{}, nil
}

// the objects and the links

func (f *flwFake) BeginRecompute(_ context.Context, _ RunLease, start RecomputeStart) error {
	f.seen, f.scheme = start.Seen, start.SchemesText()
	return f.flwBegin("objects", RunJobRecompute)
}
func (f *flwFake) RecomputePlace(context.Context, RunLease) (RecomputePlace, error) {
	b, d := f.flwStep("objects", RunJobRecompute)
	return RecomputePlace{Stage: f.stage, Begun: b, Finished: d, Seen: f.seen, Schemes: f.scheme}, nil
}
func (f *flwFake) RecomputePage(context.Context, RunLease) (RecomputePage, error) {
	return RecomputePage{}, f.flwNote("RecomputePage")
}
func (f *flwFake) PutRecomputed(context.Context, RunLease, RecomputedPage) error {
	return f.flwNote("PutRecomputed")
}
func (f *flwFake) RecomputeReport(context.Context, RunLease) (RecomputeCounts, error) {
	return RecomputeCounts{}, nil
}
func (f *flwFake) BeginRecomputeLinks(_ context.Context, _ RunLease, start RecomputeLinksStart) error {
	f.defs = start.DefsText()
	return f.flwBegin("links", RunJobRecompute)
}
func (f *flwFake) RecomputeLinksPlace(context.Context, RunLease) (RecomputeLinksPlace, error) {
	b, d := f.flwStep("links", RunJobRecompute)
	return RecomputeLinksPlace{Stage: f.stage, Begun: b, Finished: d, Defs: f.defs}, nil
}
func (f *flwFake) RecomputeLinksPage(context.Context, RunLease) (RecomputeLinksPage, error) {
	return RecomputeLinksPage{}, f.flwNote("RecomputeLinksPage")
}
func (f *flwFake) PutRecomputedLinks(context.Context, RunLease, RecomputedLinksPage) error {
	return f.flwNote("PutRecomputedLinks")
}
func (f *flwFake) RecomputeLinksReport(context.Context, RunLease) (RecomputeLinksCounts, error) {
	return RecomputeLinksCounts{}, nil
}

// the fifth step

func (f *flwFake) BeginIsolate(context.Context, RunLease, IsolateStart) error {
	return f.flwBegin("isolate", RunJobIsolate)
}
func (f *flwFake) IsolatePlace(context.Context, RunLease) (IsolatePlace, error) {
	b, d := f.flwStep("isolate", RunJobIsolate)
	return IsolatePlace{Stage: f.stage, Begun: b, Finished: d}, nil
}
func (f *flwFake) IsolatePage(context.Context, RunLease) (IsolatePage, error) {
	return IsolatePage{}, f.flwNote("IsolatePage")
}
func (f *flwFake) PutIsolated(context.Context, RunLease, IsolatedPage) error {
	return f.flwNote("PutIsolated")
}
func (f *flwFake) IsolateReport(context.Context, RunLease) (IsolateCounts, error) {
	return IsolateCounts{}, nil
}
func (f *flwFake) BeginDiff(context.Context, RunLease, DiffStart) error {
	return f.flwBegin("diff", RunJobDiff)
}
func (f *flwFake) DiffPlace(context.Context, RunLease) (DiffPlace, error) {
	b, d := f.flwStep("diff", RunJobDiff)
	return DiffPlace{Stage: f.stage, Begun: b, Finished: d}, nil
}
func (f *flwFake) DiffStep(context.Context, RunLease) error { return f.flwUnit("diff") }
func (f *flwFake) DiffReport(context.Context, RunLease) (DiffCounts, error) {
	return DiffCounts{Rows: f.chunks, Chunks: f.chunks}, nil
}

// the cleaning

func (f *flwFake) BeginSettle(context.Context, RunLease, SettleStart) error {
	if err := f.flwNote("Begin:settle"); err != nil {
		return err
	}
	f.settle = SettleJobConfirm
	return nil
}
func (f *flwFake) SettlePlace(context.Context, RunLease) (SettlePlace, error) {
	return SettlePlace{Stage: f.stage, Begun: f.settle > 0, Job: f.settle}, nil
}
func (f *flwFake) SettleBucket(_ context.Context, _ RunLease, job SettleJob, _ int) (SettleStep, error) {
	if err := f.flwNote("Settle:" + string(rune('0'+job))); err != nil {
		return SettleStep{}, err
	}
	f.settle = job + 1
	if job == SettleJobEnd {
		f.stage = RunSucceeded
	}
	return SettleStep{Next: SettlePlace{Stage: f.stage, Begun: true, Job: f.settle}, Over: job == SettleJobEnd}, nil
}

// the KG

func (f *flwFake) GetKG(context.Context, string) (graph.KG, error) {
	return graph.KG{ID: f.kg, Generation: 3}, f.flwNote("GetKG")
}
func (f *flwFake) RenewLease(_ context.Context, l graph.Lease, _ time.Duration, _ time.Time) (graph.Lease, error) {
	return l, f.flwNote("RenewLease")
}

// flwProgress is where the staged apply stands.
func (f *flwFake) flwProgress() graph.StagedProgress {
	p := graph.StagedProgress{NextChunk: f.applied, ChunkCount: f.chunks}
	switch {
	case f.chunks == 0:
		p.State = graph.StagedEmpty
	case f.applied == 0:
		p.State = graph.StagedPending
	case f.applied < f.chunks:
		p.State = graph.StagedOpen
	default:
		p.State = graph.StagedDone
	}
	return p
}

func (f *flwFake) StagedProgress(_ context.Context, a graph.StagedApply) (graph.StagedProgress, error) {
	if a.ApplyID != ApplyIDOf(0) || a.Generation != 3 || a.KG != f.kg || a.Kind != graph.BatchSync || a.SourceID != "src_flw" && a.SourceID != "" {
		f.t.Errorf("the apply is named %+v", a)
	}
	return f.flwProgress(), f.flwNote("StagedProgress")
}

func (f *flwFake) ApplyStagedChunk(_ context.Context, _ graph.StagedApply, from graph.StagedProgress) (graph.StagedProgress, error) {
	if err := f.flwNote("Chunk"); err != nil {
		return graph.StagedProgress{}, err
	}
	if from.NextChunk != f.applied {
		return graph.StagedProgress{}, kernel.Errorf(graph.CodeHeadMoved, "the head moved")
	}
	f.applied++
	return f.flwProgress(), nil
}

func (f *flwFake) ApplyStagedVolatile(_ context.Context, v graph.StagedVolatile) (graph.StagedVolatileStep, error) {
	if err := f.flwNote("Volatile"); err != nil {
		return graph.StagedVolatileStep{}, err
	}
	n := int(v.After.ObjNo) + 1
	return graph.StagedVolatileStep{Next: graph.StagedVolatileCursor{ObjNo: int64(n)}, Done: n >= f.intervals}, nil
}

// flwWriter is the writer of the KG: an applier of a scratch store, whose abandon and seal are noted.
type flwWriter struct {
	*graph.Applier
	f *flwFake
}

func (w *flwWriter) Abandon(context.Context, graph.KGID, graph.Lease) error {
	return w.f.flwNote("Abandon")
}
func (w *flwWriter) Seal(context.Context, graph.KGID, graph.Lease, graph.SealKind) (graph.SealResult, error) {
	return graph.SealResult{}, w.f.flwNote("Seal")
}

// flwScratch is the scratch store the applier of the runner writes to, whose lease another writer holds the next held times it is asked for,
// and which counts the leases taken and let go.
type flwScratch struct {
	*graph.ScratchStore
	held, taken, freed int
}

func (s *flwScratch) AcquireLease(ctx context.Context, r graph.LeaseRequest) (graph.Lease, error) {
	if s.held > 0 {
		s.held--
		return graph.Lease{}, kernel.Errorf(graph.CodeLeaseHeld, "another writer holds the KG")
	}
	s.taken++
	return s.ScratchStore.AcquireLease(ctx, r)
}

func (s *flwScratch) ReleaseLease(ctx context.Context, l graph.Lease) error {
	s.freed++
	return s.ScratchStore.ReleaseLease(ctx, l)
}

// flwKit is a fake run with its runner, and the store of the KG its applier writes to.
type flwKit struct {
	f       *flwFake
	flow    *Flow
	scratch *flwScratch
	sleeps  int
}

// flwKitOf makes the kit of a run that was just opened.
func flwKitOf(t *testing.T) *flwKit {
	t.Helper()
	b := flwBundle(t)
	f := flwFakeOf(t, b)
	kg, err := kernel.ParseID[graph.KGKind]("kg-00000000000000f1")
	if err != nil {
		t.Fatal(err)
	}
	f.kg = kg
	reg := sxRegistry(t)
	clock := kernel.NewManualClock(time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC))
	store := &flwScratch{ScratchStore: graph.NewScratchStore()}
	if _, err := store.CreateKG(context.Background(), graph.KG{ID: kg, Name: "flw", Role: graph.RoleTest, State: graph.StateBuilding, DefinitionSetHash: reg.Hash(), CreatedAt: clock.Now()}); err != nil {
		t.Fatal(err)
	}
	app, err := graph.NewApplier(store, reg, graph.NewTestKeyProvider("flw"), clock, kernel.NewSequentialIDs(), graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	k := &flwKit{f: f, scratch: store}
	k.flow = &Flow{Store: f, Graph: f, KG: &flwWriter{Applier: app, f: f}, Keys: graph.NewTestKeyProvider("flw"), Plans: b, Reader: sxScript{}, Clock: clock,
		Wait: FlowWait{Interval: time.Second, Tries: 3, Sleep: func(ctx context.Context, _ time.Duration) error { k.sleeps++; return ctx.Err() }}}
	return k
}

// flwGo runs the kit's run with the cancel given.
func flwGo(k *flwKit, ctx context.Context, cancel <-chan struct{}) (FlowResult, error) {
	return k.flow.Run(ctx, RunLease{No: 0, Attempt: 1, Owner: "server-a", Term: time.Minute}, cancel)
}
