package ingest

import (
	"context"
	"iter"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Intake is the receiving step of the new ingestion flow (ADR-0086): it reads the datasets of a source through the read
// port, page by page, turns each page into prepared rows and hands it to the sink, before it reads the next. It holds one
// page at a time, whatever the size of the source: the reader gives the next page only when the loop comes back for it.
// The context is looked at between pages, so a canceled run stops after the page in hand.
type Intake struct {
	Reader  PageReader
	Sink    StageSink
	Plan    *Plan
	Options PageOptions
	// Clock times the receiving (IntakeReport.Read, Prepare and Stage); without one nothing is timed and the times are zero (REQ-001: the
	// code outside the kernel never reads the wall clock itself).
	Clock kernel.Clock
	// Reads says how each incremental dataset is read this time (PlanRead); a dataset it has no line of is read whole. It is made by whoever
	// holds the cursors of the source (the store), before the receiving begins.
	Reads map[string]ReadPlan
	// Spool makes the place the spools of the derived datasets keep their sorted pieces in (nil: the memory), and SpoolRows, SpoolBytes and
	// GroupRows the size of a sorted piece of a spool and the most rows of one key a derived dataset holds at once (0: the defaults).
	Spool      SpoolFiles
	SpoolRows  int
	SpoolBytes int
	GroupRows  int
	// Pin is the revision of the definition of the source the run collects by (REQ-481), kept in the report; Verify, when set, is asked once every dataset is
	// received and before the report is kept, and an error from it ends the receiving with the pages that were staged to be thrown away.
	Pin    string
	Verify func(ctx context.Context) error
	// Progress is told after each page that was stored how many rows the receiving has taken in so far, over all the datasets of the run (nil is told nothing).
	Progress func(rows int64)
}

// now is the time on the clock of the intake, the zero time without one.
func (in Intake) now() time.Time {
	if in.Clock == nil {
		return time.Time{}
	}
	return in.Clock.Now()
}

// DatasetIntake says what the receiving of one dataset did: the pages and the rows it gave, whether the dataset was read to
// its end and why not when it was not. NotRead is the reason a header that lacks a declared column gave rows none.
type DatasetIntake struct {
	Dataset    string
	Collected  bool
	Pages      int
	Records    int
	Unreadable int
	Complete   bool
	Reason     string
	NotRead    string
	// NotSent is how many values of the steps before were not sent in a request, for each reason (Completeness.NotSent).
	NotSent []NotSent
	// RateReduced is what the read tells of a source that asked it to slow down (Completeness.RateReduced); nil when none did.
	RateReduced *RateReduced
	// SeenOnly is the dataset read as what the source showed (Completeness.SeenOnly), with Complete false.
	SeenOnly bool
	// Read says how an incremental dataset was read (ReadFull or ReadSince); empty for a dataset that is not incremental. CursorIn is the cursor
	// the read began from and CursorOut the biggest value of the cursor column it saw, at least CursorIn: what the next run begins from once this
	// one is applied (empty when the read found no value of it).
	Read      string
	CursorIn  string
	CursorOut string
	// PostRead says that the dataset was read with POST (post_reads, REQ-411): the run record and the screens say so, because a POST is
	// not retried and a source may do more than read with it.
	PostRead bool
	// Problems is how many problems of each kind the pages of the dataset had (the report of a run counts them, ADR-0129).
	Problems map[string]int
	// Derive is what the making of a derived dataset did with its inputs (derivedrun.go); nil for a dataset of the source.
	Derive *DeriveCount
	// Samples are the first MaxLineSamples lines of the dataset that could not be read, with why (ADR-0238).
	Samples []LineSample
}

// Coverage is what the comparison with the raw records may count of the dataset: a dataset whose header lacks a declared column
// gave no rows however it ended and is left out whole, and any other is what its last page said.
func (d DatasetIntake) Coverage() Coverage {
	if d.NotRead != "" {
		return CoverageIncomplete
	}
	return Completeness{Complete: d.Complete, SeenOnly: d.SeenOnly}.Coverage()
}

// IntakeReport is what one receiving did, a line for every dataset of the source in the order of the definition.
type IntakeReport struct {
	// SourceRevision is the revision of the definition of the source the datasets were received by (Intake.Pin).
	SourceRevision string
	Datasets       []DatasetIntake
	// Read, Prepare and Stage are how long the receiving spent reading and parsing the files, making the keys and hashes of the records, and
	// storing the pages (ADR-0180).
	Read, Prepare, Stage time.Duration
}

// recordsWith is how many records the datasets received so far have, and the one that is being received.
func (r *IntakeReport) recordsWith(line *DatasetIntake) int64 {
	n := int64(line.Records)
	for _, d := range r.Datasets {
		n += int64(d.Records)
	}
	return n
}

// Run receives every dataset of the source of the plan. A dataset the reader does not give this time (the error not_found)
// is no failure: it is left as it is. Any other error stops the run, and so does the sink's.
func (in Intake) Run(ctx context.Context) (IntakeReport, error) {
	var rep IntakeReport
	staged := stageBudget{limit: stageLimitOf(in.Plan.Source.Limits)}
	env := &judgeEnv{plan: in.Plan, files: &spoolHolder{files: in.Spool}, budget: &staged, refs: newRefChecks(in.Plan), rows: in.SpoolRows, bytes: in.SpoolBytes}
	defer env.files.close()
	if err := env.prepare(); err != nil {
		return rep, err
	}
	dv, err := in.deriverFor(&staged)
	if err != nil {
		return rep, err
	}
	defer dv.close()
	for _, ds := range in.Plan.Source.Datasets {
		if ds.Helper() || (ds.Derived() && dv == nil) {
			// a helper is read for its values by the dataset that has it as its parent, and has no rows of its own (ADR-0111); the events of a stream give no
			// whole input to make a derived dataset of, so it stays as it is until a read of the whole
			continue
		}
		line, err := in.receiveDataset(ctx, ds, receiving{rep: &rep, staged: &staged, dv: dv, env: env})
		if err != nil {
			if notGiven(err) {
				continue
			}
			return rep, err
		}
		dv.received(ds.ID, line)
		rep.Datasets = append(rep.Datasets, line)
	}
	return rep, in.finishRun(ctx, &rep, env)
}

// notGiven says that the reader does not give the dataset this time (the error not_found), which is no failure. An error of a source is never that, whatever
// is under it: a secret that is not put in is a SourceError that has the error not_found of the store under it, and it ends the run with its cause (ADR-0250).
func notGiven(err error) bool {
	if _, ok := SourceErrorOf(err); ok {
		return false
	}
	return kernel.CodeOf(err) == kernel.CodeNotFound
}

// deriverFor makes the deriver of the derived datasets of the plan; nil when there are none, or when the reader gives events (no whole input to make them of).
func (in Intake) deriverFor(staged *stageBudget) (*deriver, error) {
	if len(in.Plan.derived) == 0 || in.byEvents() {
		return nil, nil
	}
	return newDeriver(in.Plan, in.Options.WithDefaults(), in, staged)
}

// finishRun judges what needs every dataset (the references expectations), keeps the revision of the source the run collected by, and asks whether the
// definition of the source is still that one.
func (in Intake) finishRun(ctx context.Context, rep *IntakeReport, env *judgeEnv) error {
	if err := env.refs.finish(rep); err != nil {
		return err
	}
	rep.SourceRevision = in.Pin
	if in.Verify != nil {
		return in.Verify(ctx)
	}
	return nil
}

// count adds a page that was stored: its records, its lines that could not be read and its problems by kind.
func (d *DatasetIntake) count(sp StagePage) {
	d.Pages++
	d.Records += len(sp.Records)
	d.Unreadable += sp.Unreadable
	for _, pr := range sp.Problems {
		if d.Problems == nil {
			d.Problems = map[string]int{}
		}
		d.Problems[pr.Kind]++
		if pr.No < 0 && pr.Kind == ProblemUnreadable && len(d.Samples) < MaxLineSamples {
			d.Samples = append(d.Samples, LineSampleOf(pr))
		}
	}
}

// readOf says how the dataset is read this time: by events, after a cursor, or whole. track follows the cursor of an incremental read.
func (in Intake) readOf(ds Dataset, line *DatasetIntake, opts *PageOptions) (track *cursorTrack) {
	if in.byEvents() {
		// the pages come from events: they are what was seen, and no cursor of the source moves by them
		line.Read = ReadEvents
		return nil
	}
	if !ds.IsIncremental() {
		return nil
	}
	plan := in.Reads[ds.ID]
	if plan.Read == "" {
		plan.Read = ReadFull
	}
	line.Read, line.CursorIn = plan.Read, plan.CursorIn
	opts.Since = plan.Since
	return &cursorTrack{col: ds.Incremental.Cursor, kind: ds.Incremental.CursorKind(), max: plan.CursorIn}
}

// endOf records how the last page ended: what a read after a cursor shows is true and is not the whole dataset, so it closes nothing, and
// a read that did not reach its end whole leaves no cursor (the rows it did not see may be before the biggest it saw).
func (line *DatasetIntake) endOf(page Page, track *cursorTrack) error {
	if err := page.End.Check(); err != nil {
		return err
	}
	end := page.End
	if line.Read == ReadSince && end.Complete {
		end = Completeness{SeenOnly: true}
	}
	line.Complete, line.Reason, line.SeenOnly, line.NotSent, line.RateReduced = end.Complete, end.Reason, end.SeenOnly, page.End.NotSent, page.End.RateReduced
	if track != nil && page.End.Complete {
		line.CursorOut = track.max
	}
	return nil
}

// byEvents says that the reader gives events that were seen and not the datasets.
func (in Intake) byEvents() bool {
	ev, ok := in.Reader.(interface{ ByEvents() bool })
	return ok && ev.ByEvents()
}

// receiveDataset receives a dataset of the source from the reader, or a derived dataset from its spools.
func (in Intake) receiveDataset(ctx context.Context, ds Dataset, run receiving) (DatasetIntake, error) {
	dv := run.dv
	line := DatasetIntake{Dataset: ds.ID, Collected: true}
	if ds.Derived() {
		err := in.receive(ctx, ds, &line, run, dv.pages(ctx, ds), nil)
		line.Derive = dv.counts[ds.ID]
		return line, err
	}
	line.PostRead = readsWithPost(ds)
	opts := in.Options
	opts.MaxDatasetRows = datasetRowLimit(in.Plan.Source.Limits, opts.MaxDatasetRows)
	track := in.readOf(ds, &line, &opts)
	err := in.receive(ctx, ds, &line, run, capRows(in.Reader.ReadPages(ctx, in.Plan.Source.ID, ds, opts), ds.ID, opts.MaxDatasetRows), track)
	return line, err
}

// datasetRowLimit is the most rows one dataset may have in a run (REQ-656): the source's max_dataset_rows when it sets one, else the server's
// value (the options the service was given), else the default of 50 million.
func datasetRowLimit(l *Limits, server int) int {
	if l != nil && l.MaxDatasetRows > 0 {
		return l.MaxDatasetRows
	}
	if server > 0 {
		return server
	}
	return DefaultDatasetRowsMax
}

// capRows is the receiving's own count of the rows of a dataset (REQ-656): a reader is asked not to pass the limit, but the receiving does not rely
// on it. When the rows read so far are more than the limit the dataset ends there as not complete, with the page that passed it left out, so that
// nothing of it is used and nothing of it counts as gone.
func capRows(pages iter.Seq2[Page, error], dataset string, limit int) iter.Seq2[Page, error] {
	return func(yield func(Page, error) bool) {
		total := 0
		for page, err := range pages {
			if err == nil {
				total += page.Received()
				if total > limit {
					yield(Page{Dataset: dataset, No: page.No, Last: true, End: Completeness{Reason: "the dataset has more than " + itoa(limit) +
						" data rows, the most a dataset may have in this flow (limits.max_dataset_rows of the source definition); the rest was not read"}}, nil)
					return
				}
			}
			if !yield(page, err) {
				return
			}
		}
	}
}

// receiving is what the receiving of one run holds while it goes through the datasets: its report, the bytes it has staged and the making of its derived datasets.
type receiving struct {
	rep    *IntakeReport
	staged *stageBudget
	dv     *deriver
	env    *judgeEnv
}

// judged judges what a page stored and notes the columns a page was seen to lack.
func (run receiving) judged(ds Dataset, judged *judge, line *DatasetIntake, page Page, sp StagePage) error {
	if err := run.env.judgePage(ds, judged, sp); err != nil {
		return err
	}
	if page.Shape != nil && len(page.Shape.Missing) > 0 {
		judged.missing(page.Shape.Missing)
		line.NotRead = shapeReason(Table{Missing: page.Shape.Missing, Header: page.Shape.Header, Hint: page.Shape.Hint})
	}
	return nil
}

// receive stages the pages of a dataset one at a time: each is prepared, put in the places the derived datasets read it from, and stored.
func (in Intake) receive(ctx context.Context, ds Dataset, line *DatasetIntake, run receiving, pages iter.Seq2[Page, error], track *cursorTrack) error {
	rep, staged, dv := run.rep, run.staged, run.dv
	pr, err := NewPreparer(in.Plan, ds.ID)
	if err != nil {
		return err
	}
	pr.taps = dv.tapsOf(ds.ID)
	// the time between the end of one page's work and the start of the next page's is the reader's
	mark := in.now()
	judged, fjudges, err := run.env.judgesOf(ds)
	if err != nil {
		return err
	}
	pr.setFeedJudges(fjudges)
	for page, err := range pages {
		got := in.now()
		rep.Read += got.Sub(mark)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		sp, err := pr.Prepare(page)
		prepared := in.now()
		rep.Prepare += prepared.Sub(got)
		if err != nil {
			return err
		}
		track.see(page.Rows)
		if err := staged.add(sp); err != nil {
			return err
		}
		err = in.Sink.Stage(ctx, sp)
		mark = in.now()
		rep.Stage += mark.Sub(prepared)
		if err != nil {
			return err
		}
		in.counted(rep, line, sp)
		if err := run.judged(ds, judged, line, page, sp); err != nil {
			return err
		}
		if page.Last {
			if err := line.endOf(page, track); err != nil {
				return err
			}
			return doneJudging(line, judged, fjudges)
		}
	}
	return kernel.Errorf(kernel.CodeInternal, "the reader of dataset %s ended without a last page", ds.ID)
}

// counted counts a stored page into the line of its dataset and tells how many rows the run has taken in.
func (in Intake) counted(rep *IntakeReport, line *DatasetIntake, sp StagePage) {
	line.count(sp)
	if in.Progress != nil {
		in.Progress(rep.recordsWith(line))
	}
}

// stageBudget is the bytes one run has put in its staging tables so far, against the limit of its source (Limits.MaxStageBytes).
type stageBudget struct {
	limit, used int64
}

func stageLimitOf(l *Limits) int64 {
	if l == nil {
		return DefaultMaxStageBytes
	}
	return l.WithDefaults().MaxStageBytes
}

// addBytes counts bytes a spool is about to write to disk against the same limit as the staged pages (a derived dataset's inputs are kept until the
// receiving ends), and refuses them when the run would go over it.
func (b *stageBudget) addBytes(n int64) error {
	if b.used+n > b.limit {
		return &StageLimitError{Bytes: b.used + n, Limit: b.limit}
	}
	b.used += n
	return nil
}

// add counts a page that is about to be staged, or refuses it with a StageLimitError when the run would go over its limit: the
// page is not staged, so the tables never hold more than the limit and the page that came before it.
func (b *stageBudget) add(sp StagePage) error {
	n := sp.Bytes()
	if b.used+n > b.limit {
		return &StageLimitError{Bytes: b.used + n, Limit: b.limit}
	}
	b.used += n
	return nil
}

// StageLimitError says that a run would have put more bytes in its staging tables than limits.max_stage_bytes of its source allows. The
// runner ends the run as canceled with the reason stage_limit (GuardStageLimit).
type StageLimitError struct {
	Bytes, Limit int64
}

func (e *StageLimitError) Error() string {
	return "the run would stage " + strconv.FormatInt(e.Bytes, 10) + " bytes, more than limits.max_stage_bytes of the source (" + strconv.FormatInt(e.Limit, 10) + "); the rest was not read"
}

// Reason is the reason of the safeguards that the run is ended with.
func (e *StageLimitError) Reason() GuardReason {
	return GuardReason{Code: GuardStageLimit, Bytes: e.Bytes, Limit: e.Limit, Stop: true}
}

// cursorTrack follows the biggest value of the cursor column over the rows a read gives.
type cursorTrack struct {
	col, kind, max string
}

func (t *cursorTrack) see(rows []Row) {
	if t == nil {
		return
	}
	for _, r := range rows {
		if v, ok := r.Fields[t.col]; ok {
			t.max = CursorMax(t.kind, t.max, v)
		}
	}
}
