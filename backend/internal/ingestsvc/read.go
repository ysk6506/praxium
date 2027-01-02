package ingestsvc

import (
	"context"
	"slices"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What the service gives a reader of the runs (ADR-0134): a run as its record says it, without the server that holds it and its lease,
// and the report of ADR-0129 as it is. The types are this unit's, so that a reader (adapter.http) needs no other unit.

// Report is the report of a run (ADR-0129 decision 11), as the runner makes it.
type Report = ingest.RunReport

// GuardReason is a reason the safeguards found for a run, with its numbers and whether it stopped the run (ADR-0130, ADR-0154).
type GuardReason = ingest.GuardReason

// RunTime is how long a step of a run took in milliseconds (ADR-0180).
type RunTime = ingest.ReportTime

// Outcome is how a run ended with its cause, as every reader gives it (ADR-0250).
type Outcome = ingest.RunOutcome

// OutcomeWarning is one warning of an outcome (ADR-0250), as the readers that are not a run (the trial ingest) give it.
type OutcomeWarning = ingest.OutcomeWarning

// ReportDataset is the line of one dataset in the report of a run.
type ReportDataset = ingest.ReportDataset

// NotSent is how many values a dataset did not send in a request, and the fixed words of why (ADR-0251), in the line of the dataset in the report.
type NotSent = ingest.NotSent

// RateReduced is what the line of a dataset in the report tells of a source that asked the read to slow down (ADR-0261).
type RateReduced = ingest.RateReduced

// OutcomeInput is what an outcome is made of, for a reader that is not a run (the trial ingest, which has nothing after its end to warn of).
type OutcomeInput = ingest.OutcomeInput

// OutcomeOf makes an outcome (ingest.OutcomeOf).
func OutcomeOf(in OutcomeInput) Outcome { return ingest.OutcomeOf(in) }

// OutcomeCause is the cause of an end as the contract says it: the code, the words (nil when the caller may not read them) and whether the caller reads them.
type OutcomeCause = ingest.OutcomeCause

// NewOutcomeCause is the cause of a code and some words, for the readers that are not a run (the copy of a KG into FalkorDB); hidden says there are words the
// caller may not read.
func NewOutcomeCause(code, text string, hidden bool) *OutcomeCause {
	return ingest.NewOutcomeCause(code, ingest.CleanCause(text), hidden)
}

// RunWait is the other run of its KG a run waits for and why (ADR-0260); WaitOf reads it out of the refusal of a move at the gate.
type RunWait = ingest.RunWait

// The reasons a run waits for another run of its KG.
const (
	WaitKGBusy           = ingest.WaitKGBusy
	WaitOlderDefinitions = ingest.WaitOlderDefinitions
)

// WaitOf is the run an error of the gate (ingest.CodeKGGateTaken) says the call waits for, when it says one.
func WaitOf(err error) (RunWait, bool) { return ingest.WaitOf(err) }

// The reasons of the safeguards that have numbers, and the count of closed objects from which the objects alive of a type are not counted.
const (
	GuardMassLoss = ingest.GuardMassLoss
	// GuardStageLimit is the reason of a run stopped while it received the source for staging more bytes than the source allows.
	GuardStageLimit = ingest.GuardStageLimit
	// GuardExpectation is the reason of a run stopped while it received the source for a dataset that violated an expectation that fails.
	GuardExpectation = ingest.GuardExpectation
	GuardIncomplete  = ingest.GuardIncomplete
	MassLossCount    = ingest.MassLossCount
)

// Run is a run as a reader sees it. EndedAt is zero, and End empty, while the run is not over; CancelAskedAt is zero when no one asked to
// cancel it. Guard is the reasons the safeguards found for it, whether they stopped it or let it go on (none before they judged it).
type Run struct {
	ID        RunID
	KG        string
	Source    string
	Kind      string
	Trigger   string
	ApplyMode string
	// ApplyReason is why a run is applied after confirmation when it was started to be applied at once (ingest.ApplyReasonFirstRun); empty for any other run.
	ApplyReason string
	// TriggerRef is where the trigger came from when it says more (the webhook and the message id of a signal, ingest.TriggerWebhookSignal); empty otherwise.
	TriggerRef    string
	Stage         string
	StartedAt     time.Time
	UpdatedAt     time.Time
	EndedAt       time.Time
	End           End
	Accept        []string
	CancelAskedAt time.Time
	Report        Report
	Guard         []GuardReason
	// Times is how long each step of the run took, in milliseconds (ADR-0180).
	Times []RunTime
	// Definitions is the definition set the run took when it was opened (ADR-0156); zero for a run that keeps none.
	Definitions Definitions
	// Review is where the review of a run applied after confirmation stands (ADR-0183).
	Review Review
	// Waiting is the other run of the KG this run waits for, read from the record when the run was read (ADR-0260); nil when it waits for none.
	Waiting *ingest.RunWait
	// Warnings are what went wrong or was left out after the run ended and did not change how it ended (the copy into FalkorDB), as the record of the run keeps them (ingest.RunWarningKeeper).
	Warnings []Warning
	// Upgrade is what the run did when it was the first computation of an upgraded KG (ADR-0266 decision 6); nil for every other run.
	Upgrade *ingest.SettleUpgrade
}

// Warning is one of the warnings of a run: its code, the dataset it is about (empty for the run), and the code and the words of its cause. Only a caller who
// may inspect the source is given the words (CauseHidden says there are some that the caller may not read).
type Warning struct {
	Code        string
	Dataset     string
	CauseCode   string
	Cause       string
	CauseHidden bool
}

// GraphCopyWarning is the warning of a copy of the KG into FalkorDB that failed after the run (code is the code the copy ended with).
func GraphCopyWarning(code, cause string) Warning {
	return Warning{Code: ingest.WarnGraphCopy, CauseCode: code, Cause: ingest.CleanCause(cause)}
}

// End is how a run ended: the class only for a failure, the code and the words.
type End struct {
	Class  string
	Code   string
	Reason string
	// Cause is the words of the error a run failed with (ingest.CauseText). Only a caller who may inspect the source is given it (ADR-0238).
	Cause string
	// CauseHidden says that the run has a cause the caller may not read (it is not given in Cause).
	CauseHidden bool
}

// Outcome is the outcome of the run as its reader may read it: the end (nil while the run is not over) with the cause the reader may see, and the lines of
// its datasets that could not be read.
func (r Run) Outcome() Outcome {
	return ingest.OutcomeOf(ingest.OutcomeInput{Over: StageOver(r.Stage), Class: r.End.Class, Code: r.End.Code, Reason: r.End.Reason, Cause: r.End.Cause,
		CauseHidden: r.End.CauseHidden, Report: r.Report, Warnings: r.warningsOf(), Waiting: r.Waiting})
}

func (r Run) warningsOf() []ingest.OutcomeWarning {
	out := make([]ingest.OutcomeWarning, 0, len(r.Warnings))
	for _, w := range r.Warnings {
		out = append(out, ingest.WarningOf(w.Code, w.Dataset, w.CauseCode, w.Cause, w.CauseHidden))
	}
	return out
}

// Filter picks the runs of a list: the KG (its id, its name or main; empty is every KG), the source (empty is every source), the stages
// (none is every stage), the run a page goes on from (only runs with a smaller number; 0 is the first page) and how many a page holds
// (at most ingest.MaxRunListLimit).
type Filter struct {
	KG     string
	Source string
	Stages []string
	Before RunID
	Limit  int
}

// Page is a page of runs, newest first. Next is the Before of the next page, 0 when there is none.
type Page struct {
	Runs []Run
	Next RunID
}

// Get reads a run. A run that is not there is not found.
func (s *Service) Get(ctx context.Context, no RunID) (Run, error) {
	rec, err := s.cfg.Store.ReadRun(ctx, no)
	if err != nil {
		return Run{}, err
	}
	return s.waitsOf(ctx).of(s.view(rec)), nil
}

// waits says which other run of its KG a run waits for (ADR-0260): only a run that is receiving, computing or applying, or that waits for a person, has one to
// wait for. A store that cannot say, or a read that fails, leaves the run as it is read: what a run waits for is told besides it, and never keeps it from being read.
// The set a confirm would take is read once for the runs of a call, and only when a run waits for a person.
type waits struct {
	s    *Service
	ctx  context.Context
	kept ingest.RunSet
	read bool
}

func (s *Service) waitsOf(ctx context.Context) *waits { return &waits{s: s, ctx: ctx} }

// keptSet is the set Confirm gives a run it confirms: the set the held sources hold now, and none for sources that hold none.
func (w *waits) keptSet() ingest.RunSet {
	if !w.read {
		w.read = true
		if h, ok := w.s.cfg.Sources.(HeldSetReader); ok {
			if set, err := h.HeldSet(w.ctx); err == nil {
				w.kept = ingest.RunSet{No: set.No, Hash: set.Hash}
			}
		}
	}
	return w.kept
}

func (w *waits) of(r Run) Run {
	rw, ok := w.s.cfg.Store.(ingest.RunWaiter)
	if !ok || !slices.Contains([]string{string(ingest.RunReceiving), string(ingest.RunComputing), string(ingest.RunApplying), string(ingest.RunAwaitingConfirmation)}, r.Stage) {
		return r
	}
	var kept ingest.RunSet
	if r.Stage == string(ingest.RunAwaitingConfirmation) {
		kept = w.keptSet()
	}
	if wait, found, err := rw.RunWaitOf(w.ctx, r.ID, kept); err == nil && found {
		r.Waiting = &wait
	}
	return r
}

// List reads a page of the runs the filter picks. A KG that is not there is graph.CodeKGNotFound and a stage that is not one is
// kernel.CodeInvalidValue.
func (s *Service) List(ctx context.Context, f Filter) (Page, error) {
	rf := ingest.RunFilter{Source: f.Source, Before: f.Before, Limit: f.Limit}
	if f.KG != "" {
		kg, err := s.cfg.KGs.GetKG(ctx, f.KG)
		if err != nil {
			return Page{}, err
		}
		rf.KG = kg.ID
	}
	for _, st := range f.Stages {
		if !ingest.RunStage(st).Valid() {
			return Page{}, kernel.Errorf(kernel.CodeInvalidValue, "%q is not a stage of a run", st)
		}
		rf.Stages = append(rf.Stages, ingest.RunStage(st))
	}
	recs, err := s.cfg.Store.ListRuns(ctx, rf)
	if err != nil {
		return Page{}, err
	}
	page := Page{Runs: make([]Run, 0, len(recs))}
	w := s.waitsOf(ctx)
	for _, r := range recs {
		page.Runs = append(page.Runs, w.of(s.view(r)))
	}
	if len(recs) == rf.PageLimit() {
		page.Next = recs[len(recs)-1].No
	}
	return page, nil
}

// view is the run as a reader sees it, the types of its report named by the model the server serves.
func (s *Service) view(r ingest.RunRecord) Run {
	return Run{ID: r.No, KG: kgText(r.KG), Source: r.Source, Kind: r.Kind, Trigger: r.Trigger, ApplyMode: r.ApplyMode, ApplyReason: r.Totals.ApplyReason, TriggerRef: r.Totals.TriggerRef, Stage: string(r.Stage),
		StartedAt: r.StartedAt, UpdatedAt: r.UpdatedAt, EndedAt: r.EndedAt, End: End{Class: string(r.EndClass), Code: r.EndCode, Reason: r.EndReason, Cause: r.EndCause},
		Accept: r.Accept, CancelAskedAt: r.CancelAskedAt, Report: ingest.RunReportOf(r.Totals, s.cfg.Registry), Guard: r.Totals.Guard, Times: ingest.ReportTimes(r.Totals.Times),
		Definitions: Definitions{No: r.SetNo, Hash: r.SetHash}, Review: Review{Round: r.Totals.Review.Round, Changed: r.Totals.Review.Changed}, Warnings: warningsFrom(r.Totals.Warnings), Upgrade: r.Totals.Upgrade}
}

func kgText(id graph.KGID) string { return id.String() }

// warningsFrom is the warnings the record of a run keeps, as a reader sees them.
func warningsFrom(kept []ingest.RunWarning) []Warning {
	out := make([]Warning, 0, len(kept))
	for _, w := range kept {
		out = append(out, Warning{Code: w.Code, Dataset: w.Dataset, CauseCode: w.CauseCode, Cause: w.Cause})
	}
	return out
}
