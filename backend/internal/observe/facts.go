package observe

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The facts the health and the objectives are judged by are the newest signals of the runs (ADR-0203 decision 3). They are read once for an evaluation.

// RunInfo is one end of a run of a source as its signals say it.
type RunInfo struct {
	Run    int64
	Result string
	At     time.Time
	Code   string
	// Complete and All are the datasets the run read whole and all the datasets it read.
	Complete, All int64
	// Held are the codes of the safeguards that held the run, and Stop says that one of them stops a run for good until a person looks.
	Held []string
}

// SourceRuns is what the signals say of the runs of a source: the newest end that counts (Last) and the newest run that succeeded (Good).
type SourceRuns struct {
	Last *RunInfo
	Good *RunInfo
	// Reported is the newest run that has a whole report (it succeeded or waits for a confirmation): what its report said of the rows that wait is the
	// state of the waits now.
	Reported *RunInfo
}

// WaitFact is a source whose rows wait for another source that is not collected, as the newest report of the waiting source says: the source waited for, why
// it is not collected, how many rows wait and since when the reports have said so without a run between that did not (ADR-0218).
type WaitFact struct {
	Source string
	Reason string
	Count  int64
	Since  time.Time
}

// DatasetFacts is what the newest whole run said of a dataset.
type DatasetFacts struct {
	Run        int64
	Records    int64
	Unreadable int64
	Complete   bool
	Balanced   bool
	HasBalance bool
	Outcome    map[string]int64
	Violations int64
}

// Facts are the signals an evaluation reads.
type Facts struct {
	Runs     map[string]*SourceRuns
	Datasets map[string]*DatasetFacts
	// Fill is the fill of the attributes (Type.attribute) at the newest measure.
	Fill map[string]Signal
	// Waiting is what the newest report of each source says its rows wait for, by the id of the source that waits.
	Waiting map[string][]WaitFact
}

// LoadFacts reads the newest signals of a KG.
func LoadFacts(ctx context.Context, st Store, kg string) (*Facts, error) {
	f := &Facts{Runs: map[string]*SourceRuns{}, Datasets: map[string]*DatasetFacts{}, Fill: map[string]Signal{}, Waiting: map[string][]WaitFact{}}
	if err := f.loadRuns(ctx, st, kg); err != nil {
		return nil, err
	}
	if err := f.loadWaiting(ctx, st, kg); err != nil {
		return nil, err
	}
	if err := f.loadDatasets(ctx, st, kg); err != nil {
		return nil, err
	}
	fills, err := st.LatestSignals(ctx, kg, MAttributeFill, ResAttribute, WindowVersion)
	if err != nil {
		return nil, err
	}
	for _, s := range fills {
		f.Fill[s.ID] = s
	}
	return f, nil
}

// loadRuns reads how the runs of each source ended: the newest end that counts and the newest that succeeded.
func (f *Facts) loadRuns(ctx context.Context, st Store, kg string) error {
	latest := func(metric string) ([]Signal, error) {
		return st.LatestSignals(ctx, kg, metric, ResPipeline, WindowRun)
	}
	results, err := latest(MRunResult)
	if err != nil {
		return err
	}
	errs, err := latest(MErrorCount)
	if err != nil {
		return err
	}
	held, err := latest(MApplyHeld)
	if err != nil {
		return err
	}
	codeOf, heldOf := map[[2]any]string{}, map[[2]any][]string{}
	for _, e := range errs {
		codeOf[[2]any{e.ID, e.Run}] = e.Detail
	}
	for _, h := range held {
		k := [2]any{h.ID, h.Run}
		heldOf[k] = append(heldOf[k], h.Detail)
	}
	for _, r := range results {
		info := &RunInfo{Run: r.Run, Result: r.Detail, At: r.At, Code: codeOf[[2]any{r.ID, r.Run}], Complete: r.Num, All: r.Den, Held: heldOf[[2]any{r.ID, r.Run}]}
		if info.Result == ResultCanceled && info.Code != string(ingest.CodeGuardStop) {
			continue
		}
		sr := f.Runs[r.ID]
		if sr == nil {
			sr = &SourceRuns{}
			f.Runs[r.ID] = sr
		}
		sr.take(info)
	}
	return nil
}

// take keeps an end of a run as the newest one that counts, and as the newest that succeeded.
func (sr *SourceRuns) take(info *RunInfo) {
	if sr.Last == nil || info.newer(sr.Last) {
		sr.Last = info
	}
	if info.Result == ResultSucceeded && (sr.Good == nil || info.newer(sr.Good)) {
		sr.Good = info
	}
	if (info.Result == ResultSucceeded || info.Result == ResultAwaiting) && (sr.Reported == nil || info.newer(sr.Reported)) {
		sr.Reported = info
	}
}

// loadWaiting reads what the newest whole report of each source says its rows wait for, and for how long: the waits of the newest report, each since the
// oldest report of the unbroken run of reports that said the same (ADR-0218). A source whose newest report says nothing waits for nothing. The history is read
// only when something waits, and a history that is cut by the limit of a read makes a wait look younger, never older.
func (f *Facts) loadWaiting(ctx context.Context, st Store, kg string) error {
	now, err := st.LatestSignals(ctx, kg, MWaitingRecords, ResPipeline, WindowRun)
	if err != nil {
		return err
	}
	current := f.newestWaits(now)
	if len(current) == 0 {
		return nil
	}
	history, err := st.Signals(ctx, SignalQuery{KG: kg, Kind: ResPipeline, Metrics: []string{MWaitingRecords, MRunResult}, Window: WindowRun, Newest: true, Limit: MaxSignals})
	if err != nil {
		return err
	}
	reports := wholeReports(history)
	for id, sigs := range current {
		for _, s := range sigs {
			reason, source, _ := strings.Cut(s.Detail, ":")
			f.Waiting[id] = append(f.Waiting[id], WaitFact{Source: source, Reason: reason, Count: s.Num, Since: waitingSince(reports[id], s)})
		}
		sortWaits(f.Waiting[id])
	}
	return nil
}

// newestWaits keeps the signals of waiting rows that belong to the newest whole report of their source, by source.
func (f *Facts) newestWaits(signals []Signal) map[string][]Signal {
	current := map[string][]Signal{}
	for _, s := range signals {
		if sr := f.Runs[s.ID]; sr != nil && sr.Reported != nil && sr.Reported.Run == s.Run && s.Num > 0 {
			current[s.ID] = append(current[s.ID], s)
		}
	}
	return current
}

// sortWaits orders the waits by the source waited for, then the reason.
func sortWaits(waits []WaitFact) {
	sort.Slice(waits, func(i, j int) bool {
		a, b := waits[i], waits[j]
		return a.Source < b.Source || a.Source == b.Source && a.Reason < b.Reason
	})
}

// waitReport is what one whole report of a source says of what its rows wait for.
type waitReport struct {
	run   int64
	at    time.Time
	whole bool
	waits map[string]bool
}

// wholeReports groups the signals of the pipeline by source and run, and gives for each source its whole reports, the newest run first. A run that failed or
// was canceled has no report: it neither says nor breaks a wait.
func wholeReports(history []Signal) map[string][]*waitReport {
	all := map[string]map[int64]*waitReport{}
	for _, s := range history {
		r := all[s.ID][s.Run]
		if r == nil {
			if all[s.ID] == nil {
				all[s.ID] = map[int64]*waitReport{}
			}
			r = &waitReport{run: s.Run, at: s.At, waits: map[string]bool{}}
			all[s.ID][s.Run] = r
		}
		switch {
		case s.Metric == MWaitingRecords && s.Num > 0:
			r.waits[s.Detail] = true
		case s.Metric == MRunResult && (s.Detail == ResultSucceeded || s.Detail == ResultAwaiting):
			r.at, r.whole = s.At, true
		}
	}
	out := map[string][]*waitReport{}
	for id, runs := range all {
		for _, r := range runs {
			if r.whole {
				out[id] = append(out[id], r)
			}
		}
		sort.Slice(out[id], func(i, j int) bool { return out[id][i].run > out[id][j].run })
	}
	return out
}

// waitingSince is when a wait began: the oldest report of the unbroken run of reports, up to the one of the signal, that said the same.
func waitingSince(list []*waitReport, s Signal) time.Time {
	since := s.At
	for _, r := range list {
		if r.run > s.Run {
			continue
		}
		if !r.waits[s.Detail] {
			break
		}
		since = r.at
	}
	return since
}

// loadDatasets reads what the newest whole run said of each dataset.
func (f *Facts) loadDatasets(ctx context.Context, st Store, kg string) error {
	for _, m := range []string{MRecordsReceived, MUnreadable, MCaptureComplete, MReconciliation, MExpectationViol, MRecordOutcome} {
		rows, err := st.LatestSignals(ctx, kg, m, ResDataset, WindowRun)
		if err != nil {
			return err
		}
		for _, s := range rows {
			d := f.Datasets[s.ID]
			if d == nil {
				d = &DatasetFacts{Outcome: map[string]int64{}}
				f.Datasets[s.ID] = d
			}
			if s.Run > d.Run {
				d.Run = s.Run
			}
			d.take(m, s)
		}
	}
	return nil
}

// take sets what a signal of a metric says of the dataset.
func (d *DatasetFacts) take(metric string, s Signal) {
	switch metric {
	case MRecordsReceived:
		d.Records = s.Num
	case MUnreadable:
		d.Unreadable = s.Num
	case MCaptureComplete:
		d.Complete = s.Value == 1
	case MReconciliation:
		d.Balanced, d.HasBalance = s.Value == 1, true
	case MExpectationViol:
		d.Violations += s.Num
	case MRecordOutcome:
		d.Outcome[s.Detail] = s.Num
	}
}

func (a *RunInfo) newer(b *RunInfo) bool {
	if !a.At.Equal(b.At) {
		return a.At.After(b.At)
	}
	return a.Run > b.Run
}

// Stops says whether the run is held by a safeguard that no run goes through by waiting: the data is not whole or a count is off, not a definition that waits
// for its first look.
func (r *RunInfo) Stops() bool {
	for _, c := range r.Held {
		switch c {
		case ingest.GuardFirstApply, ingest.GuardDefinitionsChanged, ingest.GuardRulesChanged:
		default:
			return true
		}
	}
	return false
}
