package main

import (
	"context"
	"iter"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The reading of a trial (ADR-0245). The flow of a run reads the datasets of the source through the reader a run reads with, page by page; a trial gives it this
// reader, which holds the reading to the limits of the trial and counts what it used. A dataset a limit cuts ends with a page that says it was seen only, so that
// the flow takes nothing as gone from it; a dataset the reading never came to ends with a page that says it was not given whole, which the flow reads as left out.

// The limits a trial can reach, as used.limit_reached names them.
const (
	limitRequests = "requests"
	limitRecords  = "records"
	limitSeconds  = "seconds"
)

// trialCutWhy is the reason a page that ends a cut dataset gives.
const trialCutWhy = "trial_limit"

// trialPages is the reader of a trial: the reader of the source, held to the limits.
type trialPages struct {
	inner   ingest.PageReader
	limits  trialLimit
	cap     int // the most records of all the datasets together
	clock   kernel.Clock
	begun   time.Time
	because string

	mu    sync.Mutex
	used  trialUsed
	reads []trialRead
	// stopped says a limit that ends the whole reading was reached.
	stopped bool
}

func newTrialPages(inner ingest.PageReader, limits trialLimit, recordsCap int, clock kernel.Clock, read string) *trialPages {
	because := "first_read"
	if read == "full" {
		because = "full_requested"
	}
	return &trialPages{inner: inner, limits: limits, cap: recordsCap, clock: clock, begun: clock.Now(), because: because}
}

// Check is the connection check of the reader of the source.
func (r *trialPages) Check(ctx context.Context, source string, ds ingest.Dataset) ingest.CheckResult {
	return r.inner.Check(ctx, source, ds)
}

// snapshot is what the trial has used so far and how it read each dataset.
func (r *trialPages) snapshot() (trialUsed, []trialRead) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u := r.used
	u.Seconds = r.clock.Now().Sub(r.begun).Seconds()
	return u, append([]trialRead{}, r.reads...)
}

// timeUp notes that the time of the trial is up, which ends the whole reading.
func (r *trialPages) timeUp() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.note(limitSeconds)
	r.stopped = true
}

// begin notes that a dataset is read, and says how long the reading may go on.
func (r *trialPages) begin(ds ingest.Dataset) (left time.Duration, stopped bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads = append(r.reads, trialRead{Dataset: ds.ID, Mode: "full", Because: r.because})
	return time.Duration(r.limits.MaxSeconds)*time.Second - r.clock.Now().Sub(r.begun), r.stopped
}

// take counts a page of the dataset and says how many of its rows the trial keeps (rows is how many it kept of the dataset before), and whether the page is the
// last the trial reads of the dataset (cut). A limit of the whole trial also stops the datasets that come after.
func (r *trialPages) take(page ingest.Page, rows int) (kept int, cut bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.used.Requests >= r.limits.MaxRequests {
		r.note(limitRequests)
		r.stopped = true
		return 0, true
	}
	r.used.Requests++
	room := min(r.limits.MaxRecords-rows, r.cap-r.used.Records)
	kept = len(page.Rows)
	if kept > room {
		kept, cut = max(room, 0), true
		r.note(limitRecords)
	}
	r.used.Records += kept
	if r.used.Records >= r.cap && !page.Last {
		r.note(limitRecords)
		r.stopped, cut = true, true
	}
	return kept, cut
}

// note says a limit was reached, with the lock held: the first one is the one the trial says it reached.
func (r *trialPages) note(limit string) {
	if r.used.LimitReached == nil {
		r.used.LimitReached = &limit
	}
}

// ReadPages gives the pages of the dataset until a limit is reached. The page that ends a cut dataset is the last page the reader of the source gave, with
// the rows it may keep and an end that says what was seen only.
func (r *trialPages) ReadPages(ctx context.Context, source string, ds ingest.Dataset, opts ingest.PageOptions) iter.Seq2[ingest.Page, error] {
	return func(yield func(ingest.Page, error) bool) {
		left, stopped := r.begin(ds)
		if stopped || left <= 0 {
			if !stopped {
				r.timeUp()
			}
			yield(trialEnding(ds.ID, 0, ingest.Completeness{Reason: trialCutWhy}), nil)
			return
		}
		rctx, cancel := context.WithTimeout(ctx, left)
		defer cancel()
		rows, no := 0, 0
		for page, err := range r.inner.ReadPages(rctx, source, ds, opts) {
			if err != nil {
				r.failed(ctx, rctx, trialEnding(ds.ID, no, ingest.Completeness{SeenOnly: true, Reason: trialCutWhy}), page, err, yield)
				return
			}
			kept, cut := r.take(page, rows)
			if cut {
				yield(trialCut(ds.ID, no, page, kept), nil)
				return
			}
			rows += kept
			no = page.No
			if !yield(page, nil) || page.Last {
				return
			}
		}
	}
}

// failed gives the end of a read that went wrong: when the time of the trial is up the dataset is cut there, and any other error is the reader's own.
func (r *trialPages) failed(ctx, rctx context.Context, ending, page ingest.Page, err error, yield func(ingest.Page, error) bool) {
	if rctx.Err() != nil && ctx.Err() == nil {
		r.timeUp()
		yield(ending, nil)
		return
	}
	yield(page, err)
}

// trialCut is the last page of a dataset a limit cut: the rows the trial keeps of the page, said to be what was seen only.
func trialCut(dataset string, after int, page ingest.Page, kept int) ingest.Page {
	end := ingest.Completeness{SeenOnly: true, Reason: trialCutWhy}
	if kept == 0 && len(page.Unreadable) == 0 {
		return trialEnding(dataset, after, end)
	}
	page.Rows, page.Last, page.End = page.Rows[:kept], true, end
	return page
}

// trialEnding is the page that ends a dataset the trial stops reading: no rows, and the end it is given.
func trialEnding(dataset string, after int, end ingest.Completeness) ingest.Page {
	return ingest.Page{Dataset: dataset, No: after + 1, Last: true, End: end}
}
