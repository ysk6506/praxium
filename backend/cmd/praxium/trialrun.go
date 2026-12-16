package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
)

// The work of one trial (ADR-0245): it runs the flow of a run of the source, by the plan of the candidate, in a space of its own (pgingest.BuildTrialSpace): the
// tables of the KG are read through views that refuse a write, and the record of runs is a copy of its own. It is the code of a run, to the end of the
// computing: the comparison with the KG, the safeguards and the digest of the difference are the ones a run makes, and the flow stops where a run waits for its
// review. Nothing of it touches a table of a KG.

// trialJob is what the work of one trial is given: the plan of the source the trial is of and the plans of all the sources of the candidate.
type trialJob struct {
	row    pgingest.TrialRow
	plan   *ingest.Plan
	plans  []*ingest.Plan
	limits trialLimit
	kg     graph.KGID
}

// trialUsed is what a trial has used of its limits. Requests are the pages read, which is how the reader gives the work it does for a dataset.
type trialUsed struct {
	Requests     int     `json:"requests"`
	Records      int     `json:"records"`
	Seconds      float64 `json:"seconds"`
	LimitReached *string `json:"limit_reached"`
}

// trialEnd is how a trial that is over came to its end, in the words of the end of a run.
type trialEnd struct {
	Class  string
	Code   string
	Reason string
	// Cause is the words of the error a trial that failed ended with (ingest.CauseText): the caller of a trial inspects sources, so it reads them (ADR-0238).
	Cause string
}

// trialOutcome is everything a trial ends with.
type trialOutcome struct {
	stage    string
	used     trialUsed
	reads    []trialRead
	report   *ingest.RunReport
	guard    []map[string]any
	end      trialEnd
	times    []ingest.ReportTime
	samples  []pgingest.TrialSample
	overlaps trialOverlaps
}

// trialResult is the result as it is kept with the trial and read back.
type trialResult struct {
	Report  json.RawMessage `json:"report"`
	Guard   json.RawMessage `json:"guard"`
	Reads   json.RawMessage `json:"reads"`
	End     json.RawMessage `json:"end"`
	Times   json.RawMessage `json:"times"`
	Samples json.RawMessage `json:"samples"`
	// Overlaps is the possible overlaps with the KG (trialoverlap.go); a trial kept before they were made has none.
	Overlaps json.RawMessage `json:"possible_overlaps"`
}

// trialRead says how a dataset was read and why: a trial has no cursor and no kept records of its own, so every dataset is read whole; the reason is that it is
// the first read (the request asked for the usual) or that the request asked for the whole read.
type trialRead struct {
	Dataset string `json:"dataset"`
	Mode    string `json:"mode"`
	Because string `json:"because"`
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// run is the whole life of a trial: it reads, computes, ends the trial and drops its schema, and tells the end.
func (d *trialDesk) run(ctx context.Context, stop context.CancelCauseFunc, j trialJob) {
	defer d.wg.Done()
	defer func() {
		stop(nil)
		d.mu.Lock()
		delete(d.live, j.row.No)
		d.mu.Unlock()
	}()
	watching := make(chan struct{})
	go d.watch(ctx, stop, j, watching)
	out := d.work(ctx, j)
	close(watching)
	d.finish(j, out)
}

// watch looks for a cancel that a person asked (on this server or another) and for a run of the source that started: the trial gives way to a run (ADR-0241), as
// the two reading the same source at once would add up on the system they read.
func (d *trialDesk) watch(ctx context.Context, stop context.CancelCauseFunc, j trialJob, done <-chan struct{}) {
	t := time.NewTicker(trialWatchEvery)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-t.C:
			if row, err := d.store.ReadTrial(ctx, j.row.No); err == nil && row.CancelAsked {
				stop(errTrialCanceled)
				return
			}
			if _, open, err := d.runOpen(ctx, j.kg, j.row.Source); err == nil && open {
				stop(errTrialPreempted)
				return
			}
		}
	}
}

// work runs the flow. It never returns an error: what went wrong is the end of the outcome.
func (d *trialDesk) work(ctx context.Context, j trialJob) trialOutcome {
	out := trialOutcome{stage: pgingest.TrialFailed}
	ses, err := d.ops.open(ctx, j.row.CreatedBy, j.plan.Source)
	if err != nil {
		out.end = failedEnd(err)
		return out
	}
	defer ses.close()
	pages := newTrialPages(ses.reader, j.limits, d.limits.MaxRecordsCap, d.clock, j.row.Read)
	err = d.flow(ctx, j, pages, &out)
	out.used, out.reads = pages.snapshot()
	if ended, done := d.interrupted(ctx, &out); done {
		out.end = ended
		return out
	}
	if err != nil {
		out.stage, out.end = pgingest.TrialFailed, failedEnd(err)
	}
	return out
}

// flow makes the space of the trial and drives the run in it to where it waits for its review, and takes what the run says of itself.
func (d *trialDesk) flow(ctx context.Context, j trialJob, pages *trialPages, out *trialOutcome) error {
	ref, err := d.store.BuildTrialSpace(ctx, j.row.No, j.kg, j.plan.Source.ID, datasetIDs(j.plan), typeNumbers(j.plans))
	if err != nil {
		return err
	}
	ts := d.store.ForTrial(j.row.No)
	plans, err := ingestsvc.NewBundle(ctx, ts, j.kg, j.plan.Source.ID, j.plans, d.notCollected)
	if err != nil {
		return err
	}
	open := ingest.RunOpen{KG: j.kg, Source: j.plan.Source.ID, Kind: ingest.RunKindFull, Trigger: ingest.TriggerManual, ApplyMode: ingest.ApplyAfterConfirmation,
		DefinitionSet: plans.DefinitionSet(), Owner: d.owner, Term: ingestsvc.RunTerm}
	if set, ok := plans.SourceSetOf(j.plan.Source.ID); ok {
		open.SourceSet = set
	}
	lease, err := ts.OpenRun(ctx, open)
	if err != nil {
		return err
	}
	keys, err := d.keysFor(ctx, j.kg)
	if err != nil {
		return err
	}
	f := &ingest.Flow{Store: ts, Graph: trialGraph{d.kgs}, KG: trialWriter{}, Keys: keys, Plans: plans, Reader: pages, Clock: d.clock,
		Guard: serviceGuards(ts)(nil), Spool: diskSpools(""), Note: d.noter(ctx, j, pages)}
	res, err := f.Run(ctx, lease, nil)
	if err != nil {
		return err
	}
	return d.settle(ctx, trialRan{store: ts, plans: plans, lease: lease, src: ref.SrcNo, no: j.row.No, kg: j.kg, source: j.plan.Source.ID}, res, out)
}

// noter moves the trial to computing when the flow has taken in the datasets.
func (d *trialDesk) noter(ctx context.Context, j trialJob, pages *trialPages) func(ingest.FlowNote) {
	return func(n ingest.FlowNote) {
		if n.Progress || n.Stage != ingest.RunComputing {
			return
		}
		used, _ := pages.snapshot()
		_ = d.store.MoveTrial(ctx, j.row.No, pgingest.TrialComputing, mustJSON(used))
	}
}

// notCollected is why a source of the candidate that no run has applied is not collected, as the service of the runs says it (a source that is on hold is
// told when the server has a list of them).
func (d *trialDesk) notCollected(src ingest.Source) string {
	switch {
	case src.Disabled:
		return ingest.WaitSourceDisabled
	case d.hold != nil && d.hold(src.ID):
		return ingest.WaitSourceHeld
	}
	return ingest.WaitNotYetIngested
}

// trialRan is the run of a trial the flow left: its store, the plans it ran by, its lease, and the number of its source.
type trialRan struct {
	store *pgingest.Store
	plans *ingest.PlanBundle
	lease ingest.RunLease
	src   int64
	// no, kg and source are the trial, the KG it is of and the source it reads.
	no     int64
	kg     graph.KGID
	source string
}

// settle takes the report, the reasons of the safeguards, the times and the places of the problems of the run the flow left, and the end it came to.
func (d *trialDesk) settle(ctx context.Context, ran trialRan, res ingest.FlowResult, out *trialOutcome) error {
	switch {
	case res.Left == ingest.LeftAwaiting:
		totals, err := ran.store.RunTotals(ctx, ran.lease.No)
		if err != nil {
			return err
		}
		rep := ran.plans.Report(totals)
		out.report, out.guard, out.times = &rep, httpapi.GuardViews(rep, totals.Guard), ingest.ReportTimes(totals.Times)
		if out.samples, err = ran.store.TrialSamples(ctx, ran.src, maxTrialSamples); err != nil {
			return err
		}
		if out.overlaps, err = d.overlapsOf(ctx, ran); err != nil {
			return err
		}
		out.stage, out.end = pgingest.TrialSucceeded, trialEnd{}
	case res.End.Stage == ingest.RunFailed:
		rep := res.Report
		out.report, out.guard, out.times = &rep, httpapi.GuardViews(rep, res.Guard), res.Times
		out.stage, out.end = pgingest.TrialFailed, trialEnd{Class: string(res.End.Class), Code: res.End.Code, Reason: res.End.Reason, Cause: res.End.Cause}
	case res.Left != "":
		return kernel.Errorf(kernel.CodeInternal, "the run of the trial was left where it is (%s)", res.Left)
	default:
		return kernel.Errorf(kernel.CodeInternal, "the run of the trial came to an end it should not (%s)", res.End.Stage)
	}
	return nil
}

// maxTrialSamples is how many problems of the rows a trial lists by their place (never by their value).
const maxTrialSamples = 20

// datasetIDs are the ids of the datasets of the source of a plan.
func datasetIDs(p *ingest.Plan) []string {
	out := make([]string, 0, len(p.Source.Datasets))
	for _, ds := range p.Source.Datasets {
		out = append(out, ds.ID)
	}
	return out
}

// typeNumbers are the numbers of the object types of the model the plans were compiled by.
func typeNumbers(plans []*ingest.Plan) []int {
	seen := map[int]bool{}
	var out []int
	for _, p := range plans {
		for _, no := range p.ObjectTypeNos() {
			if !seen[no] {
				seen[no] = true
				out = append(out, no)
			}
		}
	}
	return out
}

// interrupted says whether the trial was stopped from outside (a person canceled it, a run of its source started, the server stops), and with which end. The
// limits of the trial itself are not an interruption: a limit cuts the reading, and the trial goes on with what it has.
func (d *trialDesk) interrupted(ctx context.Context, out *trialOutcome) (trialEnd, bool) {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errTrialCanceled):
		out.stage = pgingest.TrialCanceled
		return trialEnd{Code: endTrialCanceled, Reason: "a person canceled the trial"}, true
	case errors.Is(cause, errTrialPreempted):
		out.stage = pgingest.TrialCanceled
		return trialEnd{Code: endTrialPreempted, Reason: "a run of the source started, and the trial gave way to it"}, true
	case errors.Is(cause, errTrialStopped):
		out.stage = pgingest.TrialFailed
		return trialEnd{Class: string(ingest.EndTransient), Code: endTrialStopped, Reason: "the server stopped while the trial ran"}, true
	}
	return trialEnd{}, false
}

func failedEnd(err error) trialEnd {
	class, code := ingest.ClassifyRunError(err)
	return trialEnd{Class: string(class), Code: code, Reason: ingest.RunErrorReason(err), Cause: ingest.CauseText(err)}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// finish keeps the end of the trial, drops its schema, and tells the people who listen. An end that cannot be kept is said in the log: the sweep lets go of the
// rest.
func (d *trialDesk) finish(j trialJob, out trialOutcome) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(d.base), 30*time.Second)
	defer cancel()
	if _, err := d.store.EndTrial(ctx, j.row.No, out.stage, mustJSON(out.used), d.resultOf(out), d.clock.Now()); err != nil {
		d.log.Warn("praxium could not end a trial", slog.Int64("trial", j.row.No), slog.String("error", err.Error()))
		return
	}
	if d.events == nil {
		return
	}
	data := map[string]any{"trial_id": int(j.row.No), "source_id": j.row.Source, "kg": j.kg.String(), "stage": out.stage, "created_by": j.row.CreatedBy}
	if out.end.Code != "" {
		data["end_code"] = out.end.Code
	}
	if _, err := d.events.Append(events.KindTrialEnded, events.Resource{Type: "trial-ingests", ID: itoa(j.row.No)}, j.kg.String(), data); err != nil {
		d.log.Warn("an event of a trial could not be made", slog.String("error", err.Error()))
	}
}

// resultOf is the document a trial keeps of its end. The end of a trial that succeeded has its three words null, as the end of a run does.
func (d *trialDesk) resultOf(out trialOutcome) json.RawMessage {
	end := map[string]any{"class": nil, "code": nil, "reason": nil, "cause": nil}
	if out.end.Code != "" {
		end["code"], end["reason"] = out.end.Code, out.end.Reason
		if out.end.Class != "" {
			end["class"] = out.end.Class
		}
		if out.end.Cause != "" {
			end["cause"] = map[string]any{"code": out.end.Code, "text": out.end.Cause, "shown": true}
		}
	}
	guard, reads, times, samples := out.guard, out.reads, out.times, out.samples
	if guard == nil {
		guard = []map[string]any{}
	}
	if reads == nil {
		reads = []trialRead{}
	}
	if times == nil {
		times = []ingest.ReportTime{}
	}
	if samples == nil {
		samples = []pgingest.TrialSample{}
	}
	overlaps := out.overlaps
	if overlaps.Items == nil {
		overlaps.Items = []trialOverlapItem{}
	}
	return mustJSON(map[string]any{"report": out.report, "guard": guard, "reads": reads, "end": end, "times": times, "samples": samples, "possible_overlaps": overlaps})
}
