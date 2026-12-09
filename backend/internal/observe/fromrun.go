package observe

import (
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The detail of run_result.
const (
	ResultSucceeded = "succeeded"
	ResultFailed    = "failed"
	ResultCanceled  = "canceled"
	ResultAwaiting  = "awaiting"
)

// RunFacts is what a run left that the signals are made of: the end of the run, its time and its report (ADR-0129). It is the record of the run, and no
// number in it is counted again. Stage is the end of the run (succeeded, failed or canceled); a run that waits for a confirmation has no end and its Left
// is ingest.LeftAwaiting.
type RunFacts struct {
	Run     int64
	KG      string
	Source  string
	Stage   ingest.RunStage
	Left    string
	Class   ingest.EndClass
	Code    string
	Started time.Time
	Ended   time.Time
	Set     int64
	Report  ingest.RunReport
	Guard   []ingest.GuardReason
	Times   []ingest.ReportTime
}

// result is the detail of run_result for the run, or "" for a run that gives no signal (one that is left for another reason).
func (f RunFacts) result() string {
	switch {
	case f.Stage == ingest.RunSucceeded:
		return ResultSucceeded
	case f.Stage == ingest.RunFailed:
		return ResultFailed
	case f.Stage == ingest.RunCanceled:
		return ResultCanceled
	case f.Stage == "" && f.Left == ingest.LeftAwaiting:
		return ResultAwaiting
	}
	return ""
}

// FromRun makes the signals of a run (REQ-180): how it ended and how long it took, what its datasets received and what became of the records, what the
// safeguards held it for, the problems it gave, and the rows of its difference by type. A run that gives no signal gives none. The datasets give theirs
// only for a run that got as far as its report is whole: one that succeeded or waits for a confirmation.
func FromRun(f RunFacts) []Signal {
	res := f.result()
	if res == "" || f.KG == "" || f.Source == "" {
		return nil
	}
	at := f.Ended
	if at.IsZero() {
		at = f.Started
	}
	base := func(kind, id, metric string) Signal {
		return Signal{KG: f.KG, Kind: kind, ID: id, Metric: metric, Window: WindowRun, At: at, Run: f.Run, Set: f.Set}
	}
	var out []Signal
	add := func(s Signal) { out = append(out, s) }
	whole := res == ResultSucceeded || res == ResultAwaiting

	rr := ratio(withDetail(base(ResPipeline, f.Source, MRunResult), res), int64(f.Report.Coverage.Complete), int64(len(f.Report.Datasets)))
	rr.Value = 1
	add(rr)
	if !f.Started.IsZero() && !f.Ended.IsZero() && !f.Ended.Before(f.Started) {
		s := base(ResPipeline, f.Source, MRunDuration)
		s.Value = f.Ended.Sub(f.Started).Seconds()
		add(s)
	}
	for _, t := range f.Times {
		if SafeText(t.Step) {
			s := withDetail(base(ResPipeline, f.Source, MStageDuration), t.Step)
			s.Value = float64(t.Millis) / 1000
			add(s)
		}
	}
	if (res == ResultFailed || res == ResultCanceled) && f.Code != "" {
		s := withDetail(base(ResPipeline, f.Source, MErrorCount), f.Code)
		s.Value = 1
		add(s)
	}
	for _, g := range f.Guard {
		if !g.Stop || !SafeText(g.Code) {
			continue
		}
		s := withDetail(base(ResPipeline, f.Source, MApplyHeld), g.Code)
		s.Value = 1
		add(s)
	}
	for _, p := range f.Report.Problems {
		if SafeText(p.Code) && p.Count > 0 {
			s := withDetail(base(ResPipeline, f.Source, MProblemRecords), p.Code)
			s.Value, s.Num = float64(p.Count), int64(p.Count)
			add(s)
		}
	}
	if !whole {
		return out
	}
	for _, d := range f.Report.Datasets {
		id := f.Source + "/" + d.Dataset
		if !SafeText(id) {
			continue
		}
		counter := func(metric string, n int) {
			s := base(ResDataset, id, metric)
			s.Value, s.Num = float64(n), int64(n)
			add(s)
		}
		counter(MRecordsReceived, d.Records)
		counter(MUnreadable, d.Unreadable)
		cc := base(ResDataset, id, MCaptureComplete)
		if d.Coverage == string(ingest.CoverageComplete) {
			cc.Value = 1
		}
		add(cc)
		if fa := d.Fates; fa != nil {
			for detail, n := range map[string]int{"used": fa.Used, "filtered": fa.Filtered, "problem": fa.Problem, "unused": fa.Unused} {
				s := withDetail(base(ResDataset, id, MRecordOutcome), detail)
				s.Value, s.Num = float64(n), int64(n)
				add(s)
			}
			rb := base(ResDataset, id, MReconciliation)
			if fa.Total() == d.Records {
				rb.Value = 1
			}
			add(rb)
		}
	}
	for _, g := range f.Guard {
		if g.Code == ingest.GuardExpectation && g.Dataset != "" && SafeText(g.Expectation) && SafeText(f.Source+"/"+g.Dataset) {
			s := withDetail(base(ResDataset, f.Source+"/"+g.Dataset, MExpectationViol), g.Expectation)
			s.Value, s.Num = float64(g.Violations), int64(g.Violations)
			add(s)
		}
	}
	tally := append([]ingest.ReportTally(nil), f.Report.Diff.Tally...)
	sort.SliceStable(tally, func(i, j int) bool {
		a, b := tally[i], tally[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		return a.Change < b.Change
	})
	for _, t := range tally {
		metric, kind := tallyMetric(t)
		if metric == "" || !SafeText(t.Type) || t.Rows == 0 {
			continue
		}
		s := base(kind, t.Type, metric)
		s.Value, s.Num = float64(t.Rows), int64(t.Rows)
		add(s)
	}
	return out
}

func withDetail(s Signal, detail string) Signal { s.Detail = detail; return s }

// tallyMetric is the metric and the resource kind of a row of the difference of a run.
func tallyMetric(t ingest.ReportTally) (metric, kind string) {
	switch {
	case t.Kind == ingest.DiffObject && t.Change == ingest.DiffAdded:
		return MObjectsCreated, ResObjectType
	case t.Kind == ingest.DiffObject && t.Change == ingest.DiffChanged:
		return MObjectsUpdated, ResObjectType
	case t.Kind == ingest.DiffObject && t.Change == ingest.DiffRetired:
		return MObjectsRetired, ResObjectType
	case t.Kind == ingest.DiffLink && t.Change == ingest.DiffAdded:
		return MLinksCreated, ResLinkType
	case t.Kind == ingest.DiffLink && t.Change == ingest.DiffRetired:
		return MLinksRemoved, ResLinkType
	}
	return "", ""
}
