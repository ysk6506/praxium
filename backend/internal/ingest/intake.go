package ingest

import (
	"context"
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
	// SeenOnly is the dataset read as what the source showed (Completeness.SeenOnly), with Complete false.
	SeenOnly bool
	// Problems is how many problems of each kind the pages of the dataset had (the report of a run counts them, ADR-0129).
	Problems map[string]int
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
	Datasets []DatasetIntake
	// Read, Prepare and Stage are how long the receiving spent reading and parsing the files, making the keys and hashes of the records, and
	// storing the pages (ADR-0180).
	Read, Prepare, Stage time.Duration
}

// Run receives every dataset of the source of the plan. A dataset the reader does not give this time (the error not_found)
// is no failure: it is left as it is. Any other error stops the run, and so does the sink's.
func (in Intake) Run(ctx context.Context) (IntakeReport, error) {
	var rep IntakeReport
	staged := stageBudget{limit: stageLimitOf(in.Plan.Source.Limits)}
	for _, ds := range in.Plan.Source.Datasets {
		if ds.Helper() {
			continue // read for its values by the dataset that has it as its parent, and no rows of its own (ADR-0111)
		}
		line, err := in.receive(ctx, ds, &rep, &staged)
		if err != nil {
			if kernel.CodeOf(err) == kernel.CodeNotFound {
				continue
			}
			return rep, err
		}
		rep.Datasets = append(rep.Datasets, line)
	}
	return rep, nil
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
	}
}

func (in Intake) receive(ctx context.Context, ds Dataset, rep *IntakeReport, staged *stageBudget) (DatasetIntake, error) {
	line := DatasetIntake{Dataset: ds.ID, Collected: true}
	pr, err := NewPreparer(in.Plan, ds.ID)
	if err != nil {
		return line, err
	}
	// the time between the end of one page's work and the start of the next page's is the reader's
	mark := in.now()
	var judged *judge
	if len(ds.Expectations) > 0 {
		judged = newJudge(ds)
	}
	for page, err := range in.Reader.ReadPages(ctx, in.Plan.Source.ID, ds, in.Options) {
		got := in.now()
		rep.Read += got.Sub(mark)
		if err != nil {
			return line, err
		}
		if err := ctx.Err(); err != nil {
			return line, err
		}
		sp, err := pr.Prepare(page)
		prepared := in.now()
		rep.Prepare += prepared.Sub(got)
		if err != nil {
			return line, err
		}
		if err := staged.add(sp); err != nil {
			return line, err
		}
		err = in.Sink.Stage(ctx, sp)
		mark = in.now()
		rep.Stage += mark.Sub(prepared)
		if err != nil {
			return line, err
		}
		line.count(sp)
		if judged != nil {
			judged.page(sp)
		}
		if page.Shape != nil && len(page.Shape.Missing) > 0 {
			line.NotRead = shapeReason(Table{Missing: page.Shape.Missing, Header: page.Shape.Header, Hint: page.Shape.Hint})
		}
		if page.Last {
			if err := page.End.Check(); err != nil {
				return line, err
			}
			line.Complete, line.Reason, line.SeenOnly = page.End.Complete, page.End.Reason, page.End.SeenOnly
			if judged != nil {
				return line, judged.done(&line)
			}
			return line, nil
		}
	}
	return line, kernel.Errorf(kernel.CodeInternal, "the reader of dataset %s ended without a last page", ds.ID)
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
