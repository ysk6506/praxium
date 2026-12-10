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
	// Stream is how long the events of a stream run waited from their receipt to the end of the run; nil for a run that applied no events (ADR-0227).
	Stream *ingest.StreamLag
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
	m := &runSignals{f: f, at: at}
	m.ofTheRun(res)
	if res == ResultSucceeded || res == ResultAwaiting {
		m.ofTheDatasets()
		m.ofTheWaiting()
		m.ofTheExpectations()
		m.ofTheDifference()
	}
	return m.out
}

// runSignals is the signals of one run being made.
type runSignals struct {
	f   RunFacts
	at  time.Time
	out []Signal
}

func (m *runSignals) base(kind, id, metric string) Signal {
	return Signal{KG: m.f.KG, Kind: kind, ID: id, Metric: metric, Window: WindowRun, At: m.at, Run: m.f.Run, Set: m.f.Set}
}

// count adds the signal of a number of records or rows; detail is empty for a metric that has none.
func (m *runSignals) count(kind, id, metric, detail string, n int) {
	s := withDetail(m.base(kind, id, metric), detail)
	s.Value, s.Num = float64(n), int64(n)
	m.out = append(m.out, s)
}

// unit adds the signal of one thing that happened, which has no total to be counted against.
func (m *runSignals) unit(kind, id, metric, detail string) {
	s := withDetail(m.base(kind, id, metric), detail)
	s.Value = 1
	m.out = append(m.out, s)
}

// flag adds the signal that is 1 when the condition holds and 0 when it does not.
func (m *runSignals) flag(kind, id, metric string, on bool) {
	s := m.base(kind, id, metric)
	if on {
		s.Value = 1
	}
	m.out = append(m.out, s)
}

// ofTheRun is what the run says of the pipeline of its source: how it ended, how long it took, what held it and the problems it gave.
func (m *runSignals) ofTheRun(res string) {
	f := m.f
	rr := ratio(withDetail(m.base(ResPipeline, f.Source, MRunResult), res), int64(f.Report.Coverage.Complete), int64(len(f.Report.Datasets)))
	rr.Value = 1
	m.out = append(m.out, rr)
	if !f.Started.IsZero() && !f.Ended.IsZero() && !f.Ended.Before(f.Started) {
		s := m.base(ResPipeline, f.Source, MRunDuration)
		s.Value = f.Ended.Sub(f.Started).Seconds()
		m.out = append(m.out, s)
	}
	if f.Stream != nil && f.Stream.Events > 0 && res == ResultSucceeded {
		s := m.base(ResPipeline, f.Source, MStreamLag)
		s.Value = f.Stream.Max.Seconds()
		m.out = append(m.out, s)
	}
	for _, t := range f.Times {
		if SafeText(t.Step) {
			s := withDetail(m.base(ResPipeline, f.Source, MStageDuration), t.Step)
			s.Value = float64(t.Millis) / 1000
			m.out = append(m.out, s)
		}
	}
	if (res == ResultFailed || res == ResultCanceled) && f.Code != "" {
		m.unit(ResPipeline, f.Source, MErrorCount, f.Code)
	}
	m.ofWhatHeldIt()
}

// ofWhatHeldIt is the safeguards that stopped the run and the problems it gave.
func (m *runSignals) ofWhatHeldIt() {
	for _, g := range m.f.Guard {
		if g.Stop && SafeText(g.Code) {
			m.unit(ResPipeline, m.f.Source, MApplyHeld, g.Code)
		}
	}
	for _, p := range m.f.Report.Problems {
		if SafeText(p.Code) && p.Count > 0 {
			m.count(ResPipeline, m.f.Source, MProblemRecords, p.Code, p.Count)
		}
	}
}

// ofTheDatasets is what each dataset received and what became of its records.
func (m *runSignals) ofTheDatasets() {
	for _, d := range m.f.Report.Datasets {
		id := m.f.Source + "/" + d.Dataset
		if !SafeText(id) {
			continue
		}
		m.count(ResDataset, id, MRecordsReceived, "", d.Records)
		m.count(ResDataset, id, MUnreadable, "", d.Unreadable)
		m.flag(ResDataset, id, MCaptureComplete, d.Coverage == string(ingest.CoverageComplete))
		if fa := d.Fates; fa != nil {
			for detail, n := range map[string]int{"used": fa.Used, "filtered": fa.Filtered, "problem": fa.Problem, "unused": fa.Unused} {
				m.count(ResDataset, id, MRecordOutcome, detail, n)
			}
			m.flag(ResDataset, id, MReconciliation, fa.Total() == d.Records)
		}
	}
}

// ofTheWaiting is the rows that wait for a source that is not collected, by the source and the reason it is not collected (ADR-0218). They are no problems
// and the signal says how many there are and for what, so that a wait that does not end is seen.
func (m *runSignals) ofTheWaiting() {
	for _, w := range m.f.Report.WaitingFor {
		if detail := WaitDetail(w.Reason, w.Source); SafeText(detail) && w.Count > 0 {
			m.count(ResPipeline, m.f.Source, MWaitingRecords, detail, w.Count)
		}
	}
}

// WaitDetail is the detail of the signals of a wait: the reason the source waited for is not collected, a colon and the id of the source.
func WaitDetail(reason, source string) string { return reason + ":" + source }

// ofTheExpectations is the violations of the expectations that held the run.
func (m *runSignals) ofTheExpectations() {
	for _, g := range m.f.Guard {
		if g.Code == ingest.GuardExpectation && g.Dataset != "" && SafeText(g.Expectation) && SafeText(m.f.Source+"/"+g.Dataset) {
			m.count(ResDataset, m.f.Source+"/"+g.Dataset, MExpectationViol, g.Expectation, g.Violations)
		}
	}
}

// ofTheDifference is the rows of the difference of the run by type.
func (m *runSignals) ofTheDifference() {
	tally := append([]ingest.ReportTally(nil), m.f.Report.Diff.Tally...)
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
		m.count(kind, t.Type, metric, "", t.Rows)
	}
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
