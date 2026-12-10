package ingest

import (
	"context"
	"iter"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The smallest stream (REQ-125, REQ-126, REQ-127, ADR-0189). Changes that arrive as events are gathered and applied by a small run, which
// is the run of any other source but for its reader: the pages come from the events instead of the source. The definition is the same one
// a batch reads by (the paths of the columns, the natural key, the feeds), so the same records give the same result whether they come
// as one batch or as many events. What the events show is true and is not the whole dataset, so it is read as what was seen
// (CoverageSeenOnly) and closes nothing: what is gone from a dataset is found by the whole read that goes with the stream.

// ReadEvents is how a dataset that the events of a run gave is read (ReportDataset.Read).
const ReadEvents = "events"

// TriggerStream is the trigger of a run that applies the events a stream gathered.
const TriggerStream = "stream"

// ChangeEvent is one change of one record of a dataset: Record is the record as the source gives it (a JSON object, the document an HTTP or
// a PostgreSQL dataset reads its columns from), and ID is the sender's: an event that comes twice with the same ID is applied once.
//
// Observed is when the sender says it saw the record so; zero is "when it was taken in". The events a run applies are read in the order of it (the
// order they came in for the events that have the same time), so that of two events of one record the one seen later is the row, whichever came first.
type ChangeEvent struct {
	ID       string
	Dataset  string
	Record   map[string]any
	Observed time.Time
}

// EventReader is the reader of the pages of a run that applies events. It gives, for every dataset that has events, the rows the definition
// of the dataset makes of them, in the order they came; of two events of one natural key the later is the row, as a run of a source that
// is read twice gives the later. A dataset with no event is not given (not_found), which leaves it as it is.
type EventReader struct {
	events map[string][]ChangeEvent
	n      int
}

var _ PageReader = (*EventReader)(nil)

// NewEventReader makes the reader of the events, in the order they were seen and, for the same time, in the order they are given.
func NewEventReader(events []ChangeEvent) *EventReader {
	r := &EventReader{events: map[string][]ChangeEvent{}}
	events = append([]ChangeEvent(nil), events...)
	sort.SliceStable(events, func(i, j int) bool { return events[i].Observed.Before(events[j].Observed) })
	for _, e := range events {
		r.events[e.Dataset] = append(r.events[e.Dataset], e)
		r.n++
	}
	return r
}

// Count is how many events the reader has.
func (r *EventReader) Count() int { return r.n }

// ByEvents says that the pages come from events: the intake reads them as what was seen, with no cursor of a source to follow.
func (r *EventReader) ByEvents() bool { return true }

// Check reads the first page, as a check of any other reader does.
func (r *EventReader) Check(ctx context.Context, source string, ds Dataset) CheckResult {
	return CheckFirstPage(ctx, r, source, ds)
}

// ReadPages gives the events of the dataset as pages, and ends them as what was seen.
func (r *EventReader) ReadPages(ctx context.Context, _ string, ds Dataset, opts PageOptions) iter.Seq2[Page, error] {
	return func(yield func(Page, error) bool) {
		events := r.events[ds.ID]
		if len(events) == 0 {
			yield(Page{}, kernel.Errorf(kernel.CodeNotFound, "the events have none of the dataset %s", ds.ID))
			return
		}
		b, err := NewRowBuilder(ds)
		if err != nil {
			yield(Page{}, kernel.Wrap(kernel.CodeInvalidValue, err, "the columns of the dataset "+ds.ID+" cannot be read from a record"))
			return
		}
		var tables []Table
		at := map[string]int{} // the natural key -> the place of its row in tables
		for i, e := range events {
			t := b.Record(e.Record, i+1, "")
			if len(t.Rows) == 1 {
				if j, again := at[t.Rows[0].Key]; again {
					tables[j] = Table{}
				}
				at[t.Rows[0].Key] = len(tables)
			}
			tables = append(tables, t)
		}
		w := NewPageWriter(ds, opts)
		for _, t := range tables {
			if len(t.Rows) == 0 && len(t.Unreadable) == 0 && len(t.Skipped) == 0 {
				continue
			}
			if !w.Add(ctx, t, nil, yield) {
				return
			}
		}
		w.Finish(yield, Completeness{SeenOnly: true})
	}
}
