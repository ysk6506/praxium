package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The signals of the runs this server did not drive (ADR-0219). A run that the command line makes (praxium ingest run) writes its record to the same database
// and tells nobody: the service of the runs of the server tells the observability of the runs it drives, so a source that is collected by cron beside a server
// would look late for ever and its objectives would be missed. The server reads the record of runs, which the command line writes as the service does, and makes
// the signals of every run that came to an end (or waits for a confirmation) that it was not told of. A signal has the key of its run and its time, so a run that
// is made twice leaves one set of signals (observe.Store); the server tells itself of the runs it drives and does not read them again.

// runBook is the record of runs a server reads (pgingest.Store is it).
type runBook interface {
	ListRuns(ctx context.Context, f ingest.RunFilter) ([]ingest.RunRecord, error)
}

const (
	// catchUpMaxRuns is the most runs one round looks at; the rest is for the next round, which starts again where the floor is.
	catchUpMaxRuns = 2000
)

// endedStages are the stages in which a run gives its signals, and openStages the others: a run that is still at work or waits for a confirmation holds the
// floor of the round, because it comes to an end later with a number lower than the runs that came to an end before it.
var (
	endedStages = []ingest.RunStage{ingest.RunSucceeded, ingest.RunFailed, ingest.RunCanceled}
	openStages  = []ingest.RunStage{ingest.RunReceiving, ingest.RunComputing, ingest.RunAwaitingConfirmation, ingest.RunApplying, ingest.RunVolatile, ingest.RunSettling}
)

// told notes that the signals of a run in a stage were made, so that the round does not make them again.
func (o *observeDesk) told(run int64, stage ingest.RunStage) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.madeRuns == nil {
		o.madeRuns = map[int64]ingest.RunStage{}
	}
	o.madeRuns[run] = stage
}

// catchUp makes the signals of the runs that came to an end without the server telling the observability, and asks for the KGs they are of to be judged. It
// goes from the newest run back to the floor: the number below which every run is over and was made (or is older than the signals are kept). A run that is
// still at work, or waits for a confirmation, holds the floor under its number.
func (o *observeDesk) catchUp(ctx context.Context, reg func() *model.Registry) {
	if o.runs == nil {
		return
	}
	horizon := o.now().Add(-observe.DefaultRetention.Signals)
	opened, err := o.listAll(ctx, openStages, 0, catchUpMaxRuns)
	if err != nil {
		o.log.Warn("the runs that are not over could not be read to make their signals", slog.String("error", err.Error()))
		return
	}
	o.mu.Lock()
	floor := o.runFloor
	o.mu.Unlock()
	newest, kgs, ok := o.catchUpEnded(ctx, reg, floor, horizon)
	if !ok {
		return // the floor stays where it was, so the runs that were not looked at are looked at in the next round
	}
	for _, rec := range opened {
		if rec.Stage == ingest.RunAwaitingConfirmation && !o.made(rec) && o.record(ctx, rec, reg) {
			kgs[rec.KG.String()] = true
		}
	}
	o.moveFloor(newest, opened)
	for kg := range kgs {
		o.judgeSoon(kg)
	}
}

// catchUpEnded makes the signals of the runs that are over, from the newest back to the floor or to the horizon, and gives the newest number it saw and the KGs it
// made signals of. A read that fails gives ok false: the round ends and moves nothing.
func (o *observeDesk) catchUpEnded(ctx context.Context, reg func() *model.Registry, floor int64, horizon time.Time) (newest int64, kgs map[string]bool, ok bool) {
	kgs = map[string]bool{}
	var before int64
	for looked := 0; looked < catchUpMaxRuns; {
		page, err := o.runs.ListRuns(ctx, ingest.RunFilter{Stages: endedStages, Before: before, Limit: ingest.MaxRunListLimit})
		if err != nil {
			o.log.Warn("the runs could not be read to make their signals", slog.String("error", err.Error()))
			return newest, kgs, false
		}
		stop := len(page) == 0
		for _, rec := range page {
			looked++
			before = rec.No
			newest = max(newest, rec.No)
			if rec.No <= floor || !rec.EndedAt.IsZero() && rec.EndedAt.Before(horizon) {
				stop = true
				break
			}
			if !o.made(rec) && o.record(ctx, rec, reg) {
				kgs[rec.KG.String()] = true
			}
		}
		if stop || len(page) < ingest.MaxRunListLimit {
			break
		}
	}
	return newest, kgs, true
}

// listAll reads the runs of the stages, newest first, up to max of them.
func (o *observeDesk) listAll(ctx context.Context, stages []ingest.RunStage, before int64, max int) ([]ingest.RunRecord, error) {
	var out []ingest.RunRecord
	for len(out) < max {
		page, err := o.runs.ListRuns(ctx, ingest.RunFilter{Stages: stages, Before: before, Limit: ingest.MaxRunListLimit})
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if len(page) < ingest.MaxRunListLimit {
			break
		}
		before = page[len(page)-1].No
	}
	return out, nil
}

// made says whether the signals of the run in the stage it is in were made.
func (o *observeDesk) made(rec ingest.RunRecord) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.madeRuns[rec.No] == rec.Stage
}

// record makes the signals of a run from its record, as the service tells them when it drives the run, and says whether it made any.
func (o *observeDesk) record(ctx context.Context, rec ingest.RunRecord, reg func() *model.Registry) bool {
	f := observe.RunFacts{Run: rec.No, KG: rec.KG.String(), Source: rec.Source, Started: rec.StartedAt, Ended: rec.EndedAt, Set: rec.SetNo, Guard: rec.Totals.Guard,
		Times: ingest.ReportTimes(rec.Totals.Times)}
	if rec.Stage == ingest.RunAwaitingConfirmation {
		f.Left = ingest.LeftAwaiting
	} else {
		f.Stage, f.Class, f.Code = rec.Stage, rec.EndClass, rec.EndCode
	}
	if reg != nil {
		f.Report = ingest.RunReportOf(rec.Totals, reg())
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := o.svc.Record(wctx, f); err != nil {
		o.log.Warn("the signals of a run could not be kept", slog.Int64("run", rec.No), slog.String("error", err.Error()))
		return false
	}
	o.told(rec.No, rec.Stage)
	return true
}

// moveFloor moves the floor of the rounds up to the newest run that came to an end, or under the lowest run that is not over, whichever is lower, and forgets
// what it noted of the runs under it.
func (o *observeDesk) moveFloor(newest int64, opened []ingest.RunRecord) {
	floor := newest
	for _, rec := range opened {
		floor = min(floor, rec.No-1)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if floor > o.runFloor {
		o.runFloor = floor
	}
	for no := range o.madeRuns {
		if no <= o.runFloor {
			delete(o.madeRuns, no)
		}
	}
}
