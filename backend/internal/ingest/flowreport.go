package ingest

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The report of a run (ADR-0129): one value made of what every step counted, in a shape that a REST answer gives as it is. It holds counts
// and codes only, never a value of the source (a key, a cell, the words of a problem): the names in it are the ids of the datasets, the
// names of the types of the model and the closed codes of the problems.

// ReceivedDataset is what the receiving of a run said of a dataset, as the record of the run keeps it.
type ReceivedDataset struct {
	Dataset    string
	Pages      int
	Records    int
	Unreadable int
	Skipped    int
	Coverage   Coverage
	// Read says how an incremental dataset was read (ReadFull or ReadSince); empty for any other.
	Read string
	// PostRead says that the dataset was read with POST (REQ-411).
	PostRead bool
	Problems map[string]int
	// Samples are the lines of the dataset that could not be read, with why (ADR-0238).
	Samples []LineSample
	// NotSent is how many values of the steps before were not sent in a request, for each reason.
	NotSent []NotSent
	// RateReduced is what the read of the dataset tells of a source that asked it to slow down; nil when none did.
	RateReduced *RateReduced
	// Derive is what the making of a derived dataset did with its inputs (ADR-0196); nil for a dataset of the source.
	Derive *DeriveCount
	// Fates is what became of the rows the run staged of the dataset (the census of the cleaning); nil while the run has not got that far.
	Fates *SettleFates
}

// RunTotals is what the record of a run counts of its steps (the counts the steps wrote to it), as a store reads them: the time of the run,
// a line for every dataset received, the counts of every step, and the problems the computation wrote, by kind (counted once its
// difference was done). A step that has not written its counts has zero counts. Guard is the reasons the safeguards found, each with
// whether it stopped the run (none before they judged it, and none for a run they found none for: ADR-0154).
type RunTotals struct {
	// SourceRevision is the revision of the definition of the source the run collected by (pin.go); empty for a run that did not keep one.
	SourceRevision string
	At             time.Time
	Receive        []ReceivedDataset
	RawDiff        RawDiffReport
	Identify       IdentifyCounts
	Expand         ExpandCounts
	Recompute      RecomputeCounts
	Links          RecomputeLinksCounts
	Isolate        IsolateCounts
	Diff           DiffCounts
	Problems       map[string]int
	// OtherProblems is the problems of the records of other sources that the computation of the run gave, by kind (REQ-480).
	OtherProblems map[string]int
	// Waiting is what the computation set aside because it waits for a source that is not collected (REQ-478), by the kind of problem it would have been.
	Waiting map[string]int
	// WaitingRefs is the rows of Waiting by the reference they are of (WaitingRef.Key).
	WaitingRefs map[string]int
	// Dormant is the records the identification did not read again because their unresolved references wait for a source that is not collected and
	// the run cannot resolve them (IdentifyStart.Dormant), by the reference (WaitingRef.Key); they wait as the rows of WaitingRefs do (ADR-0218).
	Dormant map[string]int
	Guard   []GuardReason
	// EndCause is the cause a run that failed ended with (RunEnd.Cause).
	EndCause string
	// ApplyReason is why the run is applied after confirmation when it was not asked to be (RunOpen.ApplyReason); empty for any other run.
	ApplyReason string
	// TriggerRef is what RunOpen.TriggerRef said when the run was opened; empty for a run whose trigger had no more to say.
	TriggerRef string
	// Times is how many milliseconds each step took (by TimedSteps), as the runners of the run kept them (ADR-0180).
	Times map[string]int64
	// Review is where the review of a run applied after confirmation stands (ADR-0183); zero for a run that was never held for it.
	Review ReviewState
	// Window is the report of a run that is the open run of a stream closed (ADR-0228): the reports of its chunks added up. It is nil for any other run.
	Window *RunReport
	// Warnings are what went wrong after the run ended and did not change how it ended, as they were kept with the run (RunWarningKeeper); the oldest first.
	Warnings []RunWarning
	// Upgrade is what the run did when it was the first computation of an upgraded KG (SettleCounts.Upgrade); nil for every other run.
	Upgrade *SettleUpgrade
}

// RunWarning is a warning kept with a run in its record (ADR-0250): the code of the warning, the dataset it is about (empty for the run), and the code and the
// words of its cause. The words are taken out of the shapes of a secret (CleanCause) before they are kept.
type RunWarning struct {
	Code      string `json:"code"`
	Dataset   string `json:"dataset,omitempty"`
	CauseCode string `json:"cause_code,omitempty"`
	Cause     string `json:"cause,omitempty"`
}

// RunWarningKeeper keeps a warning with a run that is over. It holds no lease: the warning is told after the run ended (the copy into FalkorDB follows the end),
// and it is written in a transaction of its own. A warning of the same code and dataset that is kept already is replaced, not added again, so that a copy that
// is tried again does not make two.
type RunWarningKeeper interface {
	AddRunWarning(ctx context.Context, no int64, w RunWarning) error
}

// RunTotalsReader reads what the record of a run counts. It holds no lease.
type RunTotalsReader interface {
	RunTotals(ctx context.Context, no int64) (RunTotals, error)
}

// RunReport is the report of a run. The meaning of every field is in ADR-0129; a field is never renamed or given another meaning.
type RunReport struct {
	At string `json:"at"`
	// SourceRevision is the revision of the definition of the source the run collected by: the hash of the definition as it was written, pinned when the
	// run began to collect and held to when it was done (REQ-481). It is not the definition set, which is what the run applies by.
	SourceRevision string          `json:"source_revision,omitempty"`
	Datasets       []ReportDataset `json:"datasets"`
	Coverage       ReportCoverage  `json:"coverage"`
	Identify       ReportIdentify  `json:"identify"`
	Expand         ReportExpand    `json:"expand"`
	Recompute      ReportRecompute `json:"recompute"`
	Links          ReportLinks     `json:"links"`
	Isolate        ReportIsolate   `json:"isolate"`
	Diff           ReportDiff      `json:"diff"`
	Problems       []ReportCount   `json:"problems"`
	// OtherSources is the problems this run newly gave records of other sources, by kind, counted apart from the problems of the rows it collected (REQ-480).
	OtherSources []ReportCount `json:"other_sources"`
	Warnings     []ReportCount `json:"warnings"`
	// Waiting is what is not a problem because the source that makes the object it needs is not collected yet (REQ-478), by the kind of problem it would have
	// been (value_without_object, link_target_missing, context_parent_missing), and WaitingSources the sources that are not collected and that these wait for.
	// Both are left out when nothing waits.
	Waiting        []ReportCount `json:"waiting,omitempty"`
	WaitingSources []string      `json:"waiting_sources,omitempty"`
	// WaitingFor is the same rows by the source they wait for, with the reason that source is not collected (not_yet_ingested, source_disabled or
	// source_held; ADR-0218). A row that waits for two sources is counted for both. It is left out when nothing waits.
	WaitingFor []WaitingFor `json:"waiting_for,omitempty"`
	// Notices are the things that passed and still ask a look: a link that only a general rule of the bindings allows. They are not
	// problems and are counted apart from them; -fail-on-problem does not fail for them (ADR-0059, REQ-431).
	Notices []ReportCount `json:"notices,omitempty"`
}

// ReportDataset is what the run received of a dataset and what the comparison with the raw records made of it.
type ReportDataset struct {
	Dataset    string `json:"dataset"`
	Pages      int    `json:"pages"`
	Records    int    `json:"records"`
	Unreadable int    `json:"unreadable"`
	Skipped    int    `json:"skipped"`
	Coverage   string `json:"coverage"`
	// Read is ReadFull or ReadSince for an incremental dataset: what a read after a cursor did not show is not counted as gone.
	Read string `json:"read,omitempty"`
	// PostRead is true when the dataset was read with POST (post_reads): a POST is not retried, and the screens say "POST로 읽는다" for it (REQ-411).
	PostRead   bool `json:"post_read,omitempty"`
	Added      int  `json:"added"`
	Modified   int  `json:"modified"`
	Unchanged  int  `json:"unchanged"`
	Deleted    int  `json:"deleted"`
	Unseen     int  `json:"unseen"`
	Returned   int  `json:"returned"`
	Duplicates int  `json:"duplicates"`
	Released   int  `json:"released"`
	// Derive is what the making of a derived dataset did with every input: the rows that came, the rows that made a row and the rows that did not and
	// why (ADR-0196). It is only on the line of a derived dataset.
	Derive *DeriveCount `json:"derive,omitempty"`
	// Samples are the first lines of the dataset that could not be read, with the parser's reason, the column and the place; the count is Unreadable (ADR-0238). Left out for a dataset with none. The list is
	// empty for a caller who does not read the whole KG.
	Samples *LineSamples `json:"samples,omitempty"`
	// NotSent is how many values of the steps before a request did not take, for each reason (fixed words, never a value). A dataset with some is not what the
	// source has, and the outcome of the run tells it as a warning of the dataset (NotSentWarning). The words are left out for a caller who may not inspect the
	// source, with the counts.
	NotSent []NotSent `json:"not_sent,omitempty"`
	// RateReduced tells that the source answered 429 or 503 while the dataset was read, so that the rest of the read went slower: the status of the first
	// such answer, how many there were, how long the read waited, and the rate of the host before and after (ADR-0261). The dataset is no less complete for it,
	// and the outcome of the run tells it as a warning of the dataset (RateReducedWarning). The numbers of the connection are left out for a caller who may
	// not inspect the source; the status and the number of answers stay. Left out for a dataset that was not slowed.
	RateReduced *RateReduced `json:"rate_reduced,omitempty"`
	// Fates is what became of the rows the run staged of the dataset: used, filtered by a rule, a problem, or unused, which add up to Records (REQ-117, REQ-480).
	// It is there once the run has cleaned.
	Fates *ReportFates `json:"fates,omitempty"`
}

// ReportFates is the four ends a record has: the number of staged rows whose record was used for an object or a link, was filtered by a rule, has a problem or
// was not used.
type ReportFates struct {
	Used     int `json:"used"`
	Filtered int `json:"filtered"`
	Problem  int `json:"problem"`
	Unused   int `json:"unused"`
}

// Total is the four added up.
func (f ReportFates) Total() int { return f.Used + f.Filtered + f.Problem + f.Unused }

// ReportCoverage is how many datasets were read whole, as what was seen, and not to their end.
type ReportCoverage struct {
	Complete   int `json:"complete"`
	SeenOnly   int `json:"seen_only"`
	Incomplete int `json:"incomplete"`
}

// ReportIdentify is what the identification did. Unresolved is the records of the run's own source that have no object when the run ends (ADR-0264): the number of its
// context_parent_missing problems, never the records of another source that the run read again.
type ReportIdentify struct {
	Bound      int `json:"bound"`
	NewObjects int `json:"new_objects"`
	NewKeys    int `json:"new_keys"`
	Dropped    int `json:"dropped"`
	Unresolved int `json:"unresolved"`
	LostClaims int `json:"lost_claims"`
	Left       int `json:"left"`
	Unsettled  int `json:"unsettled"`
}

// ReportExpand is what the expansion added. RetiringNew is the candidates for retirement that are not retired yet.
type ReportExpand struct {
	Everything  int `json:"everything"`
	OldObjects  int `json:"old_objects"`
	RetiringNew int `json:"expand_retiring_new"`
}

// ReportRecompute is what the computation of the objects did. RetiringAll is every candidate for retirement, the ones retired already too.
// MultiSource is the attributes of the objects computed that two sources or more gave, and BySourceID the ones of them the ids of the
// sources decided, their ranks being the same (ADR-0148 decision 10, ADR-0154): of the objects the run computed, not of the whole KG.
type ReportRecompute struct {
	Objects     int `json:"objects"`
	RetiringAll int `json:"recompute_retiring_all"`
	Empty       int `json:"empty"`
	Left        int `json:"left"`
	TooMany     int `json:"too_many"`
	Unreadable  int `json:"unreadable"`
	Isolated    int `json:"isolated"`
	MultiSource int `json:"multi_source_attributes"`
	BySourceID  int `json:"decided_by_source_id"`
}

// ReportLinks is what the computation of the links did.
type ReportLinks struct {
	Links     int `json:"links"`
	Missing   int `json:"missing"`
	Ambiguous int `json:"ambiguous"`
	Conflicts int `json:"conflicts"`
	Lost      int `json:"lost"`
}

// ReportIsolate is what the isolation took out.
type ReportIsolate struct {
	Idents      int `json:"idents"`
	Missing     int `json:"missing"`
	Retiring    int `json:"retiring"`
	Cardinality int `json:"cardinality"`
}

// ReportDiff is the difference: its rows and chunks, the first 12 hex digits of its fingerprint, the objects it retires (the final number of
// the objects the run closes) and the rows by kind, type and change.
type ReportDiff struct {
	Rows           int           `json:"rows"`
	Chunks         int           `json:"chunks"`
	Fingerprint    string        `json:"fingerprint"`
	RetiredObjects int           `json:"retired_objects"`
	Tally          []ReportTally `json:"tally"`
}

// ReportTally is how many rows of the difference a kind, a type (its name in the model) and a change have.
type ReportTally struct {
	Kind   string `json:"kind"`
	Type   string `json:"type"`
	Change string `json:"change"`
	Rows   int    `json:"rows"`
}

// WithTally gives the report with the rows by type that keep says yes to, by kind and type name; the report given is not changed and the list is never nil.
func (r RunReport) WithTally(keep func(kind, typ string) bool) RunReport {
	out := make([]ReportTally, 0, len(r.Diff.Tally))
	for _, t := range r.Diff.Tally {
		if keep(t.Kind, t.Type) {
			out = append(out, t)
		}
	}
	r.Diff.Tally = out
	return r
}

// WithoutSamples gives the report with the lines that could not be read left out of its datasets; the report given is not changed.
func (r RunReport) WithoutSamples() RunReport {
	ds := make([]ReportDataset, len(r.Datasets))
	copy(ds, r.Datasets)
	for i := range ds {
		if ds[i].Samples != nil {
			ds[i].Samples = &LineSamples{Count: ds[i].Samples.Count, Items: []LineSample{}}
		}
		if len(ds[i].NotSent) > 0 { // the counts stay, the words of why go
			hidden := make([]NotSent, len(ds[i].NotSent))
			for j, n := range ds[i].NotSent {
				hidden[j] = NotSent{Count: n.Count}
			}
			ds[i].NotSent = hidden
		}
		if rr := ds[i].RateReduced; rr != nil { // the status and the answers stay, the numbers of the connection go
			ds[i].RateReduced = &RateReduced{Status: rr.Status, Answers: rr.Answers}
		}
	}
	r.Datasets = ds
	return r
}

// ReportCount is how many there are of a code (a kind of problem, or a warning).
type ReportCount struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

// The warnings of a report: what is not a problem of a record and still asks to be looked at.
const (
	// WarnIdentifyUnsettled is the pairs of a record and a feed that the identification did not bind because the search for their groups
	// stopped at its limit: they are left unresolved, with no problem line (ADR-0129).
	WarnIdentifyUnsettled = "identify_unsettled"
	// WarnIdentifyLeft is the records of the unresolved references that were not looked at, because their source had no plan.
	WarnIdentifyLeft = "identify_left"
	// WarnReconcileMismatch is the datasets whose rows do not add up: the rows the run staged are not the used, filtered, problem and unused of the
	// records they stand for (REQ-480). It is a fault of the product to be reported, and no run is stopped by it.
	WarnReconcileMismatch = "reconcile_mismatch"
	// WarnRecomputeLeft is the objects the computation left as they are (too many lines, or a record that cannot be read).
	WarnRecomputeLeft = "recompute_left"
)

// FingerprintDigits is how many hex digits of the fingerprint of the difference a report shows.
const FingerprintDigits = 12

// RunReportOf makes the report of a run from what its record counts, with the model the types are named by.
func RunReportOf(t RunTotals, reg *model.Registry) RunReport {
	if t.Window != nil {
		return *t.Window
	}
	r := RunReport{Datasets: []ReportDataset{}, Problems: []ReportCount{}, OtherSources: reportCounts(t.OtherProblems), Warnings: []ReportCount{}, SourceRevision: t.SourceRevision}
	if !t.At.IsZero() {
		r.At = t.At.UTC().Format(time.RFC3339Nano)
	}
	diffs := map[string]RawDiffCounts{}
	for _, c := range t.RawDiff.Counts {
		diffs[c.Dataset] = c
	}
	problems := map[string]int{}
	mismatch := 0
	for _, d := range t.Receive {
		c := diffs[d.Dataset]
		line := ReportDataset{Dataset: d.Dataset, Pages: d.Pages, Records: d.Records, Unreadable: d.Unreadable, Skipped: d.Skipped,
			Coverage: string(d.Coverage), Read: d.Read, PostRead: d.PostRead, Added: c.Added, Modified: c.Modified, Unchanged: c.Unchanged, Deleted: c.Deleted, Unseen: c.Unseen, Returned: c.Returned,
			Duplicates: c.Duplicates, Released: c.Released, Derive: d.Derive, Samples: SamplesOf(d.Samples), NotSent: d.NotSent, RateReduced: d.RateReduced}
		if f := d.Fates; f != nil {
			line.Fates = &ReportFates{Used: f.Used, Filtered: f.Filtered, Problem: f.Problem, Unused: f.Unused}
			if f.Total() != d.Records {
				mismatch++
			}
		}
		r.Datasets = append(r.Datasets, line)
		switch d.Coverage {
		case CoverageComplete:
			r.Coverage.Complete++
		case CoverageSeenOnly:
			r.Coverage.SeenOnly++
		default:
			r.Coverage.Incomplete++
		}
		for kind, n := range d.Problems {
			problems[kind] += n
		}
	}
	for kind, n := range t.Problems {
		problems[kind] += n
	}
	r.Problems = reportCounts(problems)
	i := t.Identify
	r.Identify = ReportIdentify{Bound: i.Bound, NewObjects: i.NewObjects, NewKeys: i.NewKeys, Dropped: i.Dropped, Unresolved: i.Unresolved, LostClaims: i.Lost,
		Left: i.Left, Unsettled: i.Unsettled}
	r.Expand = ReportExpand{Everything: t.Expand.Everything, OldObjects: t.Expand.OldObjects, RetiringNew: t.Expand.Retiring}
	o := t.Recompute
	r.Recompute = ReportRecompute{Objects: o.Objects, RetiringAll: o.Retiring, Empty: o.Empty, Left: o.Left, TooMany: o.TooMany, Unreadable: o.Unreadable, Isolated: o.Isolated,
		MultiSource: o.MultiSource, BySourceID: o.BySourceID}
	l := t.Links
	r.Links = ReportLinks{Links: l.Links, Missing: l.Missing, Ambiguous: l.Ambiguous, Conflicts: l.Conflicts, Lost: l.Lost}
	s := t.Isolate
	r.Isolate = ReportIsolate{Idents: s.Idents, Missing: s.Missing, Retiring: s.Retiring, Cardinality: s.Cardinality}
	r.Diff = reportDiff(t.Diff, reg)
	if w := reportCounts(t.Waiting); len(w) > 0 {
		r.Waiting = w
	}
	r.Warnings = reportCounts(map[string]int{WarnIdentifyUnsettled: i.Unsettled, WarnIdentifyLeft: i.Left, WarnRecomputeLeft: o.Left, WarnReconcileMismatch: mismatch})
	return r
}

// NoticeGeneralRuleLink is the code of the notice of a link definition that passes only by a general rule of the bindings.
const NoticeGeneralRuleLink = "general_rule_link"

// Notice is one thing about a definition that passed and still asks to be looked at. It holds names of the model and ids of the
// definition, never a value of the source.
type Notice struct {
	Code string `json:"code"`
	// Link is the id of the link definition, Source the id of its source.
	Source   string `json:"source"`
	Link     string `json:"link"`
	LinkType string `json:"link_type"`
	FromType string `json:"from_type"`
	ToType   string `json:"to_type"`
	// Rule is the general rule the link passed by.
	Rule string `json:"rule"`
}

// Notices lists the notices of the plan, one for each link definition that no known combination of the model allows and a
// general rule does. The unit is the link definition, which has one pair of types.
func (p *Plan) Notices() []Notice {
	var out []Notice
	for _, lp := range p.links {
		if lp.general == "" {
			continue
		}
		out = append(out, Notice{Code: NoticeGeneralRuleLink, Source: p.Source.ID, Link: lp.def.ID, LinkType: lp.lt.Name,
			FromType: lp.from.typ.Name, ToType: lp.to.typ.Name, Rule: string(lp.general)})
	}
	return out
}

// reportDiff is the difference of a report, the types named by the model.
func reportDiff(d DiffCounts, reg *model.Registry) ReportDiff {
	out := ReportDiff{Rows: d.Rows, Chunks: d.Chunks, Fingerprint: d.Fingerprint.String()[:FingerprintDigits], RetiredObjects: d.Of(DiffObject, DiffRetired),
		Tally: []ReportTally{}}
	tally := append([]DiffTally(nil), d.Tally...)
	SortTally(tally)
	for _, x := range tally {
		out.Tally = append(out.Tally, ReportTally{Kind: x.Kind, Type: reportTypeName(reg, x.Kind, x.TypeNo), Change: x.Change, Rows: x.Rows})
	}
	return out
}

// reportTypeName is the name of the type of a row of the difference: a link type for a link, an object type for the rest. A number the model
// does not have is written as #n.
func reportTypeName(reg *model.Registry, kind string, no int) string {
	if reg != nil && kind == DiffLink {
		if lt, ok := reg.LinkTypeByNo(no); ok {
			return lt.Name
		}
	} else if reg != nil {
		if ot, ok := reg.ObjectTypeByNo(no); ok {
			return ot.Name
		}
	}
	return "#" + strconv.Itoa(no)
}

// reportCounts is the counts that are not zero, in the order of their codes.
func reportCounts(by map[string]int) []ReportCount {
	out := []ReportCount{}
	for code, n := range by {
		if n != 0 {
			out = append(out, ReportCount{Code: code, Count: n})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}
