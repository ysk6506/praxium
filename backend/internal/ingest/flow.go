package ingest

import (
	"context"
	"errors"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The runner of the new ingestion flow (ADR-0129): it drives one run from the receiving to its end, through the steps of
// ingestion-at-scale.md 4, from wherever the record of the run says it stands. Every step keeps its own place in the record, so the runner
// decides only which step comes next (by the stage, the job of the computing and whether the tables of the computation are the run's) and
// holds the two leases: the run's, which the caller took (OpenRun or AcquireRun), and the KG's, which the apply, the volatile values and the
// confirmation of the cleaning write under.
//
// A server that goes down cancels the context it gave: the run is left where it is, not ended, for the next server to take over. A person
// who cancels the run closes the channel given to Run: the run ends as canceled where that is allowed, and goes on to its end where it is
// not (once the apply is complete, from the volatile values on).

// Receiver receives the datasets of the run's source into the receiving partition and moves the run on to computing; a KG whose gate
// another run holds is CodeKGGateTaken, and the run stays receiving with what it received (pgingest's Store.Receive).
type Receiver interface {
	Receive(ctx context.Context, lease RunLease, in Intake) (IntakeReport, error)
}

// RunKeeper is what the runner writes of the run itself. Every write names the attempt of the lease.
//
// FixRunTime writes the time of the run once (counts.run.at) and gives the time the run has, which is the one given only when it had none:
// every step that counts time, and every server that takes the run over, counts at that time. TallyProblems counts the problems the
// computation wrote, by kind, once the difference is done, and keeps them in the record (the cleaning empties the table they are in).
// EndRunEmptied ends a run that does not go on (canceled or failed): it empties the receiving partition of its source and the tables of the
// computation when they are the run's, and ends the run, in one transaction.
type RunKeeper interface {
	FixRunTime(ctx context.Context, lease RunLease, at time.Time) (time.Time, error)
	TallyProblems(ctx context.Context, lease RunLease) (map[string]int, error)
	EndRunEmptied(ctx context.Context, lease RunLease, end RunEnd) error
}

// FlowStore is what the runner needs of the store of the ingestion: the record of runs and the ports of every step.
type FlowStore interface {
	RunLedger
	RunStateReader
	RunTotalsReader
	RunKeeper
	Receiver
	RawDiffer
	Identifier
	Expander
	Recomputer
	LinkRecomputer
	Isolator
	Differ
	Settler
}

// FlowGraph is what the runner needs of the store of the KG: the KG (its generation), the renewal of its lease and the staged apply.
type FlowGraph interface {
	GetKG(ctx context.Context, ref string) (graph.KG, error)
	RenewLease(ctx context.Context, lease graph.Lease, ttl time.Duration, now time.Time) (graph.Lease, error)
	graph.StagedApplier
}

// KGApplier is the writer of the KG (a *graph.Applier): its lease, the abandon of an apply that is half done and the seal of a version.
type KGApplier interface {
	Acquire(ctx context.Context, kg graph.KGID) (graph.Lease, error)
	Release(ctx context.Context, lease graph.Lease) error
	Abandon(ctx context.Context, kg graph.KGID, lease graph.Lease) error
	Sealer
}

// GuardVerdict is what the guard says of a run whose difference is done, before its apply: go on, or stop with a reason code. Reasons are
// the reasons the safeguards found (ADR-0130), which the record of a run they stop keeps.
type GuardVerdict struct {
	Stop    bool
	Code    string
	Reasons []GuardReason
}

// Guard is the place before the apply where the safeguards judge a run (ADR-0129 leaves the place, ADR-0130 fills it: Safeguard, which
// is a RunGuard). It is given the report of the run as its difference left it. A run it stops ends as canceled with its code.
type Guard interface {
	Judge(ctx context.Context, report RunReport) (GuardVerdict, error)
}

// FlowWait is how the runner waits for the gate of the KG and for the lease of the KG: Tries waits of Interval at most, the lease of the run
// renewed after each. Sleep waits (it returns early with the error of the context); nil is a timer.
type FlowWait struct {
	Interval time.Duration
	Tries    int
	Sleep    func(ctx context.Context, d time.Duration) error
}

// The defaults of the wait: every 5 seconds, for an hour.
const (
	DefaultFlowWaitInterval = 5 * time.Second
	DefaultFlowWaitTries    = 720
)

// Flow is the runner. Plans is the bundle of the plans of every source of the KG; Reader and Pages read the run's source; Keys is the key
// provider the contents of the KG are hashed with; KGTerm is how long the lease of the KG lasts when it is renewed (0 is
// graph.DefaultLeaseTTL). Guard may be nil: no run is stopped before its apply.
type Flow struct {
	Store  FlowStore
	Graph  FlowGraph
	KG     KGApplier
	Keys   graph.KeyProvider
	Plans  *PlanBundle
	Reader PageReader
	Pages  PageOptions
	Sizes  FlowSizes
	Clock  kernel.Clock
	Guard  Guard
	Wait   FlowWait
	KGTerm time.Duration
	// ReviewOnStop makes a run that the safeguards stop wait for its review instead of ending as canceled (ADR-0183). It is for the runs
	// no person is watching.
	ReviewOnStop bool
	// Pin tells what the definition of the source is now, so that a run that collected by a source that was changed meanwhile fails (REQ-481). Nil holds no run to it.
	Pin SourcePin
	// Spool is where the spools of the derived datasets keep their sorted pieces (nil: the memory). The server gives it files.
	Spool SpoolFiles
	// Note is told where the run stands while it works: each stage the runner finds the run in, and how many rows the receiving has taken so far (ADR-0224). It
	// runs on the goroutine of the run, so it must be quick; nil is told nothing.
	Note func(FlowNote)
	// Scope is what the run does for the ranges of merges and splits that are not computed again yet (nil: nothing).
	Scope DecisionScope
	// Set is the number of the definition set the run works by, which Scope is given (0: not told).
	Set int64
}

// DecisionScope is what a run does for the merges and splits of people's decisions whose ranges are not computed again from the records yet (ADR-0265): it is called
// when the run begins to compute, holding the gate of the KG, with the number of the definition set the run works by, and marks their records; what it gives is called
// when the run has applied them (nil: nothing waits).
type DecisionScope func(ctx context.Context, kg graph.KGID, set int64) (settle func(context.Context) error, err error)

// FlowNote is what the runner tells of a run while it works: the stage it was found in (From is the stage it was found in before, empty for the first one this
// call of the runner sees), or, while the receiving goes on, the rows it has taken in so far over all the datasets (Rows, with Progress true).
type FlowNote struct {
	Run      int64
	From     RunStage
	Stage    RunStage
	Progress bool
	Rows     int64
}

// FlowResult is how a run came out of Run. A run that ended has its End (succeeded, failed or canceled); a run that was left where it is
// has no End and Left says why. Report is the report of the run as its record counts it (empty for a run that was left), and Guard the
// reasons of the safeguards its record keeps, whether they stopped it or not (ADR-0154).
type FlowResult struct {
	End RunEnd
	// Cause is the cause a run that failed ended with (RunEnd.Cause, which the record keeps and End does not repeat, ADR-0238).
	Cause  string
	Left   string
	Report RunReport
	Guard  []GuardReason
	// Times is how long each step of the run took (ADR-0180), as its record keeps them.
	Times []ReportTime
	// Applied is where the change numbers of the KG went while this call of the runner applied the run (REQ-144).
	Applied AppliedRange
}

// AppliedRange is the change numbers of the KG a call of the runner moved it through. FromSeq is the head the first chunk it applied was planned
// against and ToSeq the head after the last one; both are 0 when the call applied nothing (the run was taken over after its apply). A run that
// is taken over in the middle of its apply says the head it found, which is later than where the apply began. VolatileWritten is how many
// volatile values the call wrote. A run that changed only volatile values moved no chunk, so FromSeq and ToSeq are 0 and it made no version; the light
// change lines of its values carry the change numbers VolatileFromSeq to VolatileToSeq (0 when it wrote none), which the readers of the changes follow
// (ADR-0099, ADR-0227).
type AppliedRange struct {
	FromSeq, ToSeq  int64
	VolatileWritten int
	// VolatileFromSeq and VolatileToSeq are the first and the last change number a write of volatile values of the call took.
	VolatileFromSeq, VolatileToSeq int64
}

// Why a run was left where it is.
const (
	// LeftShutdown: the server goes down (the context of Run was canceled). The next server takes the run over.
	LeftShutdown = "shutdown"
	// LeftLeaseLost: another server holds the run now; this one wrote nothing more.
	LeftLeaseLost = "lease_lost"
	// LeftOver: the run is over already (another server ended it).
	LeftOver = "over"
	// LeftGate: the gate of the KG stayed taken for every wait.
	LeftGate = "kg_gate_taken"
	// LeftKGLease: the lease of the KG stayed another writer's for every wait.
	LeftKGLease = "kg_lease_held"
	// LeftAwaiting: the run waits for a confirmation, which this runner does not give.
	LeftAwaiting = "awaiting_confirmation"
	// LeftStuck: the volatile values or the cleaning failed, which is not undone and does not end the run (the error is given with it).
	LeftStuck = "stuck"
)

// The codes the runner ends a run with. A code is never renamed or reused.
const (
	// CodeDefinitionsChanged: the definitions of the sources of the KG are not the ones the run was opened with (a run taken over after
	// they changed ends as failed, config).
	CodeDefinitionsChanged kernel.Code = "ingest_definitions_changed"
	// CodeRunCanceled: the person canceled the run.
	CodeRunCanceled kernel.Code = "ingest_run_canceled"
	// CodeRunDiscarded: the person discarded the run (ADR-0130).
	CodeRunDiscarded kernel.Code = "ingest_run_discarded"
	// CodeKGDefinitionsAhead: the KG writes with a definition set ahead of the one the run reads by (the server is behind, ADR-0156).
	// A start is refused with it, and a run whose lease is refused for it ends as failed (config).
	CodeKGDefinitionsAhead kernel.Code = "ingest_kg_definitions_ahead"
	// CodeKGDefinitionsNotMoved: the KG cannot be brought to the definition set the run reads by (its shape and the model do not hold
	// one another, or it cannot be opened for a write, ADR-0156). A start is refused with it, and so ends a run whose lease is refused.
	CodeKGDefinitionsNotMoved kernel.Code = "ingest_kg_definitions_not_moved"
)

// errCanceledByRequest is the cause of the context of the work when the person cancels.
var errCanceledByRequest = errors.New("the run was canceled")

// flowLeft is the error that leaves the run where it is, and why.
type flowLeft struct {
	why string
	err error
}

func (l flowLeft) Error() string {
	if l.err != nil {
		return "the run is left where it is (" + l.why + "): " + l.err.Error()
	}
	return "the run is left where it is (" + l.why + ")"
}

func (l flowLeft) Unwrap() error { return l.err }

// check says whether the runner has what it needs.
func (f *Flow) check() error {
	if f.Store == nil || f.Graph == nil || f.KG == nil || f.Keys == nil || f.Plans == nil || f.Reader == nil || f.Clock == nil {
		return kernel.Errorf(kernel.CodeInvalidValue, "the runner needs the stores, the writer of the KG, the key provider, the plans, the reader and a clock")
	}
	return nil
}

// Run drives the run held by lease from where its record says it stands to its end, or until it is left. cancel is the person's cancel:
// closing it cancels the run (nil is never closed). The error is the one the run was left with, when there is one, or the one that kept the
// runner from ending it.
func (f *Flow) Run(ctx context.Context, lease RunLease, cancel <-chan struct{}) (FlowResult, error) {
	if err := f.check(); err != nil {
		return FlowResult{}, err
	}
	work, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if cancel != nil {
		go func() {
			select {
			case <-cancel:
				stop(errCanceledByRequest)
			case <-work.Done():
			}
		}()
	}
	r := &flowRun{f: f, lease: lease, base: ctx, work: flowWork{Context: work, cancel: cancel}, cancel: cancel}
	defer gateRung.ring() // after the KG is let go: the runs that wait for its gate or its lease look again
	defer r.letKGGo()
	err := r.drive()
	return r.result(err)
}

// flowWork is the context of the work: the server's, and the person's cancel, which Err sees at once (Done sees it a moment later), so that
// a step that looks at the context between its units stops at the next one.
type flowWork struct {
	context.Context
	cancel <-chan struct{}
}

func (w flowWork) Err() error {
	select {
	case <-w.cancel:
		return context.Canceled
	default:
	}
	return w.Context.Err()
}

// requested says that the person canceled the run.
func (r *flowRun) requested() bool {
	select {
	case <-r.cancel:
		return true
	default:
		return false
	}
}

// flowRun is one call of Run.
type flowRun struct {
	f     *Flow
	lease RunLease
	// base is the server's context, work the one the person's cancel cancels too. Once the cancel is not taken (the run goes on to its end),
	// work is base.
	base, work context.Context
	cancel     <-chan struct{}
	goingOn    bool
	src        int64
	plan       *Plan
	kg         graph.KGID
	at         time.Time
	// kgLease is the lease of the KG while held is true, of the generation gen.
	kgLease graph.Lease
	held    bool
	gen     int
	ended   RunEnd
	cause   string
	applied AppliedRange
	// noted is the stage the runner last told of (Flow.Note).
	noted RunStage
	// decided is what Flow.Scope gave, to call once the run has applied what it computed.
	decided func(context.Context) error
}

// noteStage tells Flow.Note that the run is at a stage, when it is not the one it last told of.
func (r *flowRun) noteStage(st RunStage) {
	if r.f.Note == nil || st == r.noted || st.Over() || st == RunAwaitingConfirmation { // a run that waits for a person is told by its own event
		return
	}
	r.f.Note(FlowNote{Run: r.lease.No, From: r.noted, Stage: st})
	r.noted = st
}

// noteRows tells Flow.Note how many rows the receiving has taken in.
func (r *flowRun) noteRows(rows int64) {
	if r.f.Note != nil {
		r.f.Note(FlowNote{Run: r.lease.No, Stage: RunReceiving, Progress: true, Rows: rows})
	}
}

// drive goes from stage to stage until the run ends or is left.
func (r *flowRun) drive() error {
	first := true
	for {
		st, err := r.f.Store.RunState(r.base, r.lease.No)
		if err == nil && first {
			err = r.adopt(st)
			first = false
		}
		var done bool
		if err == nil {
			r.noteStage(st.Stage)
			done, err = r.step(st)
		}
		if err == nil && (done || r.ended.Stage != "") {
			return nil // the cleaning ended the run, or the guard stopped it
		}
		if err != nil {
			if err = r.trouble(err); !errors.Is(err, errGoOn) {
				return err
			}
		}
	}
}

// adopt learns what the run is of from its record, and holds it to the plans: a run whose definitions changed does not go on.
func (r *flowRun) adopt(st RunState) error {
	r.src, r.kg = st.SrcNo, st.KG
	plan, ok := r.f.Plans.Plan(st.SrcNo)
	switch {
	case st.Stage.Over():
		return flowLeft{why: LeftOver}
	case !ok:
		return kernel.Errorf(CodeDefinitionsChanged, "the plans of the run have no plan of its source %d", st.SrcNo)
	case st.DefinitionSet != r.f.Plans.DefinitionSet() && st.Stage != RunVolatile && st.Stage != RunSettling:
		// the volatile values and the cleaning read no definition (the cleaning keeps the feeds it began with), so a run that is that far
		// ends as it began
		return kernel.Errorf(CodeDefinitionsChanged, "the run %d was opened with other definitions than the ones of its KG now", r.lease.No)
	}
	r.plan = plan
	at, err := r.f.Store.FixRunTime(r.base, r.lease, r.f.Clock.Now())
	r.at = at
	return err
}

// step does the work of the stage the run is in and moves it on; done says the run ended.
func (r *flowRun) step(st RunState) (bool, error) {
	switch st.Stage {
	case RunReceiving:
		return false, r.receive(st)
	case RunComputing:
		return false, r.compute(st)
	case RunApplying:
		return false, r.timed(StepApply, r.apply)
	case RunVolatile:
		return false, r.timed(StepVolatile, r.volatile)
	case RunSettling:
		return true, r.timed(StepSettle, r.settle)
	case RunAwaitingConfirmation:
		return false, flowLeft{why: LeftAwaiting}
	}
	return false, flowLeft{why: LeftOver}
}

// result is the result of Run.
func (r *flowRun) result(err error) (FlowResult, error) {
	var left flowLeft
	if errors.As(err, &left) {
		return FlowResult{Left: left.why}, left.err
	}
	if err != nil {
		return FlowResult{}, err
	}
	out := FlowResult{End: r.ended, Cause: r.cause, Applied: r.applied}
	totals, err := r.f.Store.RunTotals(r.base, r.lease.No)
	if err != nil {
		return out, err
	}
	out.Report, out.Guard, out.Times = r.f.Plans.Report(totals), totals.Guard, ReportTimes(totals.Times)
	return out, nil
}

// Report is the report of a run of the bundle's KG, the types named by the model of the bundle.
func (b *PlanBundle) Report(t RunTotals) RunReport {
	r := RunReportOf(t, b.first().reg)
	r.Notices = noticeCounts(b.Notices())
	// what waits is what the computation set aside and what the identification did not read again because the run cannot resolve it (ADR-0218)
	leftKinds, by := b.WaitingCounts(t.WaitingRefs, t.Dormant)
	if len(leftKinds) > 0 {
		kinds := map[string]int{}
		for k, n := range t.Waiting {
			kinds[k] += n
		}
		for k, n := range leftKinds {
			kinds[k] += n
		}
		r.Waiting = reportCounts(kinds)
	}
	if len(r.Waiting) > 0 {
		r.WaitingSources = b.WaitingSources()
		if len(by) > 0 {
			r.WaitingFor, r.WaitingSources = by, nil
			for _, w := range by {
				if len(r.WaitingSources) == 0 || r.WaitingSources[len(r.WaitingSources)-1] != w.Source {
					r.WaitingSources = append(r.WaitingSources, w.Source)
				}
			}
		}
	}
	return r
}

// Notices lists the notices of every plan of the bundle, in the order of the sources.
func (b *PlanBundle) Notices() []Notice {
	var out []Notice
	for _, src := range b.srcs {
		out = append(out, b.plans[src].Notices()...)
	}
	return out
}

// noticeCounts counts the notices by code, the way a report counts problems.
func noticeCounts(ns []Notice) []ReportCount {
	by := map[string]int{}
	for _, n := range ns {
		by[n.Code]++
	}
	return reportCounts(by)
}
