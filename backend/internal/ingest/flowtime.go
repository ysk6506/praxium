package ingest

import (
	"context"
	"time"
)

// The time of the steps of a run (ADR-0170): how long each step of the flow took, in milliseconds, so that a slow run says where it is
// slow. The runner measures a step and the store of the run keeps the milliseconds in the counts of the run, added up when a server takes
// the run over and does the step again. The report of the run has them in the order of TimedSteps.

// The steps that are timed, in the order a run goes through them. read, prepare and stage are the receiving: reading and parsing the files,
// making the keys and hashes in Go, and writing the pages to the staging tables. The next seven are the computing, and apply, volatile and
// settle are the stages of the same names.
const (
	StepRead      = "read"
	StepPrepare   = "prepare"
	StepStage     = "stage"
	StepRawDiff   = "rawdiff"
	StepIdentify  = "identify"
	StepExpand    = "expand"
	StepRecompute = "recompute"
	StepLinks     = "links"
	StepIsolate   = "isolate"
	StepDiff      = "diff"
	StepApply     = "apply"
	StepVolatile  = "volatile"
	StepSettle    = "settle"
)

// TimedSteps is the steps that are timed, in the order a report lists them.
var TimedSteps = []string{StepRead, StepPrepare, StepStage, StepRawDiff, StepIdentify, StepExpand, StepRecompute, StepLinks, StepIsolate, StepDiff,
	StepApply, StepVolatile, StepSettle}

// TimeKeeper keeps how long a step of a run took (milliseconds, added to what the record has for the step). The write names the attempt of
// the lease, and is made after the step, also for the last one, which ends the run. A store of the runner that is not one (the fakes of the
// tests of the runner) keeps nothing; the store of the service is one.
type TimeKeeper interface {
	KeepTime(ctx context.Context, lease RunLease, step string, millis int64) error
}

// timed runs the work of a step and keeps how long it took. A step that failed keeps nothing: it is done again.
func (r *flowRun) timed(step string, work func() error) error {
	start := r.f.Clock.Now()
	if err := work(); err != nil {
		return err
	}
	return r.keepTime(step, r.f.Clock.Now().Sub(start))
}

// keepTime keeps the time of a step, when the store keeps times.
func (r *flowRun) keepTime(step string, d time.Duration) error {
	k, ok := r.f.Store.(TimeKeeper)
	if !ok {
		return nil
	}
	return k.KeepTime(context.WithoutCancel(r.base), r.lease, step, d.Milliseconds())
}

// ReportTime is how long a step of a run took in milliseconds: the steps are those of TimedSteps, and a step the run did not do has none.
type ReportTime struct {
	Step   string `json:"step"`
	Millis int64  `json:"ms"`
}

// ReportTimes is the times of a run as a reader sees them: the steps that have a time, in the order of TimedSteps (an empty list, not nil,
// for a run that did none). They are beside the report of the run and not in it, since the report is what the run counted of its rows and
// two runs of the same rows give the same one (ADR-0170).
func ReportTimes(by map[string]int64) []ReportTime {
	out := []ReportTime{}
	for _, step := range TimedSteps {
		if ms, ok := by[step]; ok {
			out = append(out, ReportTime{Step: step, Millis: ms})
		}
	}
	return out
}
