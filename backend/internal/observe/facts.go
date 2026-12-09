package observe

import (
	"context"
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
}

// LoadFacts reads the newest signals of a KG.
func LoadFacts(ctx context.Context, st Store, kg string) (*Facts, error) {
	f := &Facts{Runs: map[string]*SourceRuns{}, Datasets: map[string]*DatasetFacts{}, Fill: map[string]Signal{}}
	if err := f.loadRuns(ctx, st, kg); err != nil {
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
