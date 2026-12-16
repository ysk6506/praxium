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
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
)

// The work of one trial (ADR-0245): it reads each dataset of the source, keeps the rows in the schema of the trial, and computes what a run would make of them by
// the plan of the candidate. Nothing of it touches a table of a KG.

// trialJob is what the work of one trial is given.
type trialJob struct {
	row    pgingest.TrialRow
	plan   *ingest.Plan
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
}

// trialOutcome is everything a trial ends with.
type trialOutcome struct {
	stage   string
	used    trialUsed
	reads   []trialRead
	report  *trialReport
	end     trialEnd
	times   []trialTime
	samples []trialSample
	stats   []trialStat
}

// trialResult is the result as it is kept with the trial and read back.
type trialResult struct {
	Report  json.RawMessage `json:"report"`
	Reads   json.RawMessage `json:"reads"`
	End     json.RawMessage `json:"end"`
	Times   json.RawMessage `json:"times"`
	Samples json.RawMessage `json:"samples"`
}

type trialTime struct {
	Step string `json:"step"`
	MS   int64  `json:"ms"`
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
	begun := d.clock.Now()
	watching := make(chan struct{})
	go d.watch(ctx, stop, j, watching)
	out := d.work(ctx, j)
	close(watching)
	out.used.Seconds = d.clock.Now().Sub(begun).Seconds()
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

// work reads and computes. It never returns an error: what went wrong is the end of the outcome.
func (d *trialDesk) work(ctx context.Context, j trialJob) trialOutcome {
	begun := d.clock.Now()
	out := trialOutcome{stage: pgingest.TrialFailed}
	readCtx, cancel := context.WithTimeout(ctx, time.Duration(j.limits.MaxSeconds)*time.Second)
	defer cancel()
	ses, err := d.ops.open(readCtx, j.row.CreatedBy, j.plan.Source)
	if err != nil {
		out.end = failedEnd(err)
		return out
	}
	defer ses.close()
	rd := &trialReader{desk: d, job: j, out: &out, ses: ses}
	err = rd.readAll(readCtx)
	out.times = append(out.times, trialTime{Step: "receiving", MS: d.clock.Now().Sub(begun).Milliseconds()})
	if ended, done := d.interrupted(ctx, readCtx, err, &out); done {
		out.end = ended
		return out
	}
	if err != nil && out.used.LimitReached == nil {
		out.end = failedEnd(err)
		return out
	}
	_ = d.store.MoveTrial(context.WithoutCancel(ctx), j.row.No, pgingest.TrialComputing, mustJSON(out.used))
	computed := d.clock.Now()
	if err := d.compute(ctx, j, &out); err != nil {
		out.end = failedEnd(err)
		return out
	}
	out.times = append(out.times, trialTime{Step: "computing", MS: d.clock.Now().Sub(computed).Milliseconds()})
	out.stage, out.end = pgingest.TrialSucceeded, trialEnd{}
	return out
}

// interrupted says whether the trial was stopped from outside (a person canceled it, a run of its source started, the server stops), and with which end. The
// time limit of the trial itself is not an interruption: it is a limit being reached, and the trial goes on to compute what it has.
func (d *trialDesk) interrupted(ctx, readCtx context.Context, readErr error, out *trialOutcome) (trialEnd, bool) {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errTrialCanceled):
		out.stage = pgingest.TrialCanceled
		return trialEnd{Code: endTrialCanceled, Reason: "a person canceled the trial"}, true
	case errors.Is(cause, errTrialPreempted):
		out.stage = pgingest.TrialCanceled
		return trialEnd{Code: endTrialPreempted, Reason: "a run of the source started, and the trial gave way to it"}, true
	case errors.Is(cause, errTrialStopped):
		return trialEnd{Class: string(ingest.EndTransient), Code: endTrialStopped, Reason: "the server stopped while the trial ran"}, true
	}
	if readErr != nil && readCtx.Err() != nil && ctx.Err() == nil {
		reached := "seconds"
		out.used.LimitReached = &reached
	}
	return trialEnd{}, false
}

func failedEnd(err error) trialEnd {
	class, code := ingest.ClassifyRunError(err)
	return trialEnd{Class: string(class), Code: code, Reason: ingest.RunErrorReason(err)}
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
	end := map[string]any{"class": nil, "code": nil, "reason": nil}
	if out.end.Code != "" {
		end["code"], end["reason"] = out.end.Code, out.end.Reason
		if out.end.Class != "" {
			end["class"] = out.end.Class
		}
	}
	reads, times, samples := out.reads, out.times, out.samples
	if reads == nil {
		reads = []trialRead{}
	}
	if times == nil {
		times = []trialTime{}
	}
	if samples == nil {
		samples = []trialSample{}
	}
	return mustJSON(map[string]any{"report": out.report, "reads": reads, "end": end, "times": times, "samples": samples})
}
