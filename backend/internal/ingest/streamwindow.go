package ingest

import (
	"context"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The open run of a stream (REQ-1300, ADR-0228). The events of a source that keeps coming are applied in many small runs (ADR-0227); the record of runs,
// the signals, the events and the judgements of the alerts were made for a run that is read and looked at, so a run every few seconds would bury what
// they hold. A run of events that succeeded and was never held is a chunk: it is taken into the open run of its source in the transaction that removes it
// (the events of the chunk are applied in the same one), and the open run is closed into one run of the record after a time or a number of chunks.
// The record of the open runs is the database's: a server that is restarted goes on with the open run of the source.

// StreamChunk is a run of events that succeeded and is taken into the open run of its source.
type StreamChunk struct {
	// Run is the run to take in; it is removed when it is taken.
	Run    int64
	KG     graph.KGID
	Source string
	// Started and At are when the chunk began and ended.
	Started, At time.Time
	// Events is how many events the chunk applied, and Lag how long they waited.
	Events  int
	Lag     StreamLag
	Applied AppliedRange
	Report  RunReport
	// Loud says that the chunk made a version, an object or a problem: that it is more than a change of volatile values.
	Loud bool
}

// StreamWindow is the open run of a source, as the record keeps it.
type StreamWindow struct {
	No     int64
	KG     graph.KGID
	Source string
	// Opened is when the first chunk of the run began, Last when the last one ended.
	Opened, Last time.Time
	// Chunks is how many chunks the run holds, and Loud how many of them were more than a change of volatile values.
	Chunks, Loud    int
	Events          int
	VolatileWritten int
	// FromSeq and ToSeq are the change numbers the versions of the chunks took the KG through; 0 when there are none.
	FromSeq, ToSeq int64
	// LagMax is the longest an event waited, and LagSum the waits of all the events added up (so that the mean is LagSum over Events).
	LagMax, LagSum time.Duration
	// SetNo and SetHash are the definition set of the last chunk.
	SetNo   int64
	SetHash kernel.Hash
	// Report is the reports of the chunks added up (MergeReports).
	Report RunReport
}

// Lag is the lag of the events of the run.
func (w StreamWindow) Lag() StreamLag {
	l := StreamLag{Events: w.Events, Max: w.LagMax}
	if w.Events > 0 {
		l.Mean = w.LagSum / time.Duration(w.Events)
	}
	return l
}

// StreamClosed is what closing the open run of a source came to: the run as it was, and the number of the run it was made into in the record of
// runs (0 when it was only changes of volatile values, which make no run).
type StreamClosed struct {
	Window StreamWindow
	Run    int64
}

// StreamRuns is the record of the open runs of the streams. Every method is a transaction of the database.
type StreamRuns interface {
	// FoldStreamChunk takes the run of events into the open run of its source (opening it when there is none), marks the events of the run as applied
	// and removes the run, in one transaction. A run that is not there or did not succeed is not found.
	FoldStreamChunk(ctx context.Context, c StreamChunk) (StreamWindow, error)
	// StreamWindows lists the open runs, the oldest first.
	StreamWindows(ctx context.Context) ([]StreamWindow, error)
	// CloseStreamWindow closes the open run of the source at the time: a run that holds more than changes of volatile values is made a run of
	// the record (succeeded, kind stream) with the report of the chunks added up, and the open run is let go. A source with no open run gives
	// a zero StreamClosed.
	CloseStreamWindow(ctx context.Context, kg graph.KGID, source string, at time.Time) (StreamClosed, error)
}

// Merge adds a chunk to the open run: the counts, the change numbers, the waits and the report.
func (w StreamWindow) Merge(c StreamChunk) StreamWindow {
	if w.Chunks == 0 || c.Started.Before(w.Opened) {
		w.Opened = c.Started
	}
	if c.At.After(w.Last) {
		w.Last = c.At
	}
	w.Chunks++
	if c.Loud {
		w.Loud++
	}
	w.Events += c.Events
	w.VolatileWritten += c.Applied.VolatileWritten
	if c.Applied.ToSeq > c.Applied.FromSeq {
		if w.FromSeq == 0 || c.Applied.FromSeq < w.FromSeq {
			w.FromSeq = c.Applied.FromSeq
		}
		w.ToSeq = max(w.ToSeq, c.Applied.ToSeq)
	}
	w.LagMax = max(w.LagMax, c.Lag.Max)
	w.LagSum += c.Lag.Mean * time.Duration(c.Lag.Events)
	w.Report = MergeReports(w.Report, c.Report)
	return w
}

// MergeReports adds the report b of a chunk to the report a of the chunks before it: the counts of the steps are added, the lines of the datasets, the
// rows of the difference by type and the counts by code are added line by line, and what is a state (the coverage of a dataset, the revision of the
// source, the fingerprint) is the one of the later chunk.
func MergeReports(a, b RunReport) RunReport {
	out := a
	if out.At == "" {
		out.At = b.At
	}
	if b.SourceRevision != "" {
		out.SourceRevision = b.SourceRevision
	}
	out.Datasets = mergeDatasets(a.Datasets, b.Datasets)
	out.Coverage = ReportCoverage{Complete: a.Coverage.Complete + b.Coverage.Complete, SeenOnly: a.Coverage.SeenOnly + b.Coverage.SeenOnly,
		Incomplete: a.Coverage.Incomplete + b.Coverage.Incomplete}
	out.Identify = ReportIdentify{Bound: a.Identify.Bound + b.Identify.Bound, NewObjects: a.Identify.NewObjects + b.Identify.NewObjects,
		NewKeys: a.Identify.NewKeys + b.Identify.NewKeys, Dropped: a.Identify.Dropped + b.Identify.Dropped, Unresolved: a.Identify.Unresolved + b.Identify.Unresolved,
		LostClaims: a.Identify.LostClaims + b.Identify.LostClaims, Left: a.Identify.Left + b.Identify.Left, Unsettled: a.Identify.Unsettled + b.Identify.Unsettled}
	out.Expand = ReportExpand{Everything: a.Expand.Everything + b.Expand.Everything, OldObjects: a.Expand.OldObjects + b.Expand.OldObjects,
		RetiringNew: a.Expand.RetiringNew + b.Expand.RetiringNew}
	x, y := a.Recompute, b.Recompute
	out.Recompute = ReportRecompute{Objects: x.Objects + y.Objects, RetiringAll: x.RetiringAll + y.RetiringAll, Empty: x.Empty + y.Empty, Left: x.Left + y.Left,
		TooMany: x.TooMany + y.TooMany, Unreadable: x.Unreadable + y.Unreadable, Isolated: x.Isolated + y.Isolated, MultiSource: x.MultiSource + y.MultiSource,
		BySourceID: x.BySourceID + y.BySourceID}
	out.Links = ReportLinks{Links: a.Links.Links + b.Links.Links, Missing: a.Links.Missing + b.Links.Missing, Ambiguous: a.Links.Ambiguous + b.Links.Ambiguous,
		Conflicts: a.Links.Conflicts + b.Links.Conflicts, Lost: a.Links.Lost + b.Links.Lost}
	out.Isolate = ReportIsolate{Idents: a.Isolate.Idents + b.Isolate.Idents, Missing: a.Isolate.Missing + b.Isolate.Missing,
		Retiring: a.Isolate.Retiring + b.Isolate.Retiring, Cardinality: a.Isolate.Cardinality + b.Isolate.Cardinality}
	out.Diff = ReportDiff{Rows: a.Diff.Rows + b.Diff.Rows, Chunks: a.Diff.Chunks + b.Diff.Chunks, Fingerprint: b.Diff.Fingerprint,
		RetiredObjects: a.Diff.RetiredObjects + b.Diff.RetiredObjects, Tally: mergeTally(a.Diff.Tally, b.Diff.Tally)}
	out.Problems = mergeCounts(a.Problems, b.Problems)
	out.OtherSources = mergeCounts(a.OtherSources, b.OtherSources)
	out.Warnings = mergeCounts(a.Warnings, b.Warnings)
	out.Notices = mergeCounts(a.Notices, b.Notices)
	if w := mergeCounts(a.Waiting, b.Waiting); len(w) > 0 {
		out.Waiting = w
	}
	out.WaitingSources = mergeNames(a.WaitingSources, b.WaitingSources)
	out.WaitingFor = mergeWaitingFor(a.WaitingFor, b.WaitingFor)
	return out
}

func mergeDatasets(a, b []ReportDataset) []ReportDataset {
	out := append([]ReportDataset{}, a...)
	at := map[string]int{}
	for i, d := range out {
		at[d.Dataset] = i
	}
	for _, d := range b {
		i, ok := at[d.Dataset]
		if !ok {
			at[d.Dataset] = len(out)
			out = append(out, d)
			continue
		}
		o := out[i]
		o.Pages, o.Records, o.Unreadable, o.Skipped = o.Pages+d.Pages, o.Records+d.Records, o.Unreadable+d.Unreadable, o.Skipped+d.Skipped
		o.Added, o.Modified, o.Unchanged, o.Deleted = o.Added+d.Added, o.Modified+d.Modified, o.Unchanged+d.Unchanged, o.Deleted+d.Deleted
		o.Unseen, o.Returned, o.Duplicates, o.Released = o.Unseen+d.Unseen, o.Returned+d.Returned, o.Duplicates+d.Duplicates, o.Released+d.Released
		o.Coverage, o.Read, o.PostRead = d.Coverage, d.Read, d.PostRead
		o.Samples = mergeSamples(o.Samples, d.Samples)
		if d.Derive != nil {
			o.Derive = d.Derive
		}
		switch {
		case o.Fates != nil && d.Fates != nil:
			f := ReportFates{Used: o.Fates.Used + d.Fates.Used, Filtered: o.Fates.Filtered + d.Fates.Filtered, Problem: o.Fates.Problem + d.Fates.Problem,
				Unused: o.Fates.Unused + d.Fates.Unused}
			o.Fates = &f
		case d.Fates != nil:
			o.Fates = d.Fates
		}
		out[i] = o
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Dataset < out[j].Dataset })
	return out
}

// mergeSamples keeps the samples of the earlier chunk and fills what is left of MaxLineSamples with the ones of the later chunk, in the order the lines came, so
// that the lines that could not be read of a stream run are named as those of any run are (ADR-0250). Neither argument is changed.
func mergeSamples(a, b *LineSamples) *LineSamples {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	}
	items := append([]LineSample{}, a.Items...)
	for _, it := range b.Items {
		if len(items) >= MaxLineSamples {
			break
		}
		items = append(items, it)
	}
	return &LineSamples{Shown: a.Shown && b.Shown, Count: len(items), Items: items}
}

func mergeTally(a, b []ReportTally) []ReportTally {
	type key struct{ kind, typ, change string }
	sum := map[key]int{}
	for _, t := range a {
		sum[key{t.Kind, t.Type, t.Change}] += t.Rows
	}
	for _, t := range b {
		sum[key{t.Kind, t.Type, t.Change}] += t.Rows
	}
	out := make([]ReportTally, 0, len(sum))
	for k, n := range sum {
		out = append(out, ReportTally{Kind: k.kind, Type: k.typ, Change: k.change, Rows: n})
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.Kind != y.Kind {
			return x.Kind < y.Kind
		}
		if x.Type != y.Type {
			return x.Type < y.Type
		}
		return x.Change < y.Change
	})
	return out
}

func mergeCounts(a, b []ReportCount) []ReportCount {
	sum := map[string]int{}
	for _, c := range a {
		sum[c.Code] += c.Count
	}
	for _, c := range b {
		sum[c.Code] += c.Count
	}
	return reportCounts(sum)
}

func mergeNames(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range append(append([]string{}, a...), b...) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func mergeWaitingFor(a, b []WaitingFor) []WaitingFor {
	type key struct{ source, reason string }
	sum := map[key]int{}
	for _, w := range append(append([]WaitingFor{}, a...), b...) {
		sum[key{w.Source, w.Reason}] += w.Count
	}
	var out []WaitingFor
	for k, n := range sum {
		out = append(out, WaitingFor{Source: k.source, Reason: k.reason, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		return out[i].Reason < out[j].Reason
	})
	return out
}
