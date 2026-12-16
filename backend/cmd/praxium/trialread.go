package main

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The reading and the computing of a trial (ADR-0245). The reading goes through the reader a run reads with, page by page, and keeps the rows in the schema of
// the trial as they come, so that what a trial holds is in the database and not in the memory of the server. The computing reads them back and makes of them,
// by the plan of the candidate, what the receiving of a run makes.

// maxTrialSamples is how many problems of the rows a trial lists by their place (never by their value).
const maxTrialSamples = 20

// The limits a trial can reach, as used.limit_reached names them.
const (
	limitRequests = "requests"
	limitRecords  = "records"
	limitSeconds  = "seconds"
)

// trialStat is what the reading of one dataset gave.
type trialStat struct {
	dataset                string
	pages, rows            int
	unreadable, skipped    int
	cut, complete, started bool
}

func (s trialStat) coverage() string {
	switch {
	case s.complete && !s.cut:
		return string(ingest.CoverageComplete)
	case s.cut:
		return string(ingest.CoverageSeenOnly)
	}
	return string(ingest.CoverageIncomplete)
}

type trialReader struct {
	desk *trialDesk
	job  trialJob
	out  *trialOutcome
	ses  *opSession
	// stats are the datasets in the order they were read; stop says a limit that ends the whole reading was reached.
	stats []trialStat
	stop  bool
}

// reach notes the first limit a trial reached.
func (r *trialReader) reach(limit string) {
	if r.out.used.LimitReached == nil {
		r.out.used.LimitReached = &limit
	}
}

// readAll reads each dataset of the source that gives rows of its own, until a limit of the whole trial is reached.
func (r *trialReader) readAll(ctx context.Context) error {
	sets, err := chosen(r.job.plan.Source, "")
	if err != nil {
		return err
	}
	because := "first_read"
	if r.job.row.Read == "full" {
		because = "full_requested"
	}
	defer func() { r.out.stats = r.stats }()
	for _, ds := range sets {
		if r.stop {
			break
		}
		r.out.reads = append(r.out.reads, trialRead{Dataset: ds.ID, Mode: "full", Because: because})
		stat := trialStat{dataset: ds.ID, started: true}
		err := r.readDataset(ctx, ds, &stat)
		r.stats = append(r.stats, stat)
		if err != nil {
			return err
		}
	}
	return nil
}

// readDataset reads the pages of one dataset into the schema of the trial. The dataset is cut at the records the trial may read of it.
func (r *trialReader) readDataset(ctx context.Context, ds ingest.Dataset, stat *trialStat) error {
	lim := r.job.limits
	opts := ingest.PageOptions{MaxDatasetRows: lim.MaxRecords}.WithDefaults()
	var from int64
	for page, err := range r.ses.reader.ReadPages(ctx, r.job.plan.Source.ID, ds, opts) {
		if err != nil {
			return err
		}
		if r.out.used.Requests >= lim.MaxRequests {
			r.reach(limitRequests)
			stat.cut, r.stop = true, true
			return nil
		}
		r.out.used.Requests++
		stat.pages++
		room := min(lim.MaxRecords-stat.rows, r.desk.limits.MaxRecordsCap-r.out.used.Records)
		rows := page.Rows
		if len(rows) > room {
			rows, stat.cut = rows[:max(room, 0)], true
			r.reach(limitRecords)
		}
		if err := r.keep(ctx, ds.ID, from, rows); err != nil {
			return err
		}
		from += int64(len(rows))
		stat.rows += len(rows)
		r.out.used.Records += len(rows)
		stat.unreadable += len(page.Unreadable)
		for _, n := range page.Skipped {
			stat.skipped += n
		}
		if r.out.used.Records >= r.desk.limits.MaxRecordsCap {
			r.reach(limitRecords)
			stat.cut, r.stop = true, true
			return nil
		}
		if stat.cut {
			return nil
		}
		if page.Last {
			stat.complete = page.End.Complete
			if !page.End.Complete && stat.rows >= lim.MaxRecords {
				stat.cut = true // the reader stopped at the records the trial may read of the dataset
				r.reach(limitRecords)
			}
			return nil
		}
	}
	return nil
}

// keep puts the rows of a page in the schema of the trial.
func (r *trialReader) keep(ctx context.Context, dataset string, from int64, rows []ingest.Row) error {
	docs := make([]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		b, err := json.Marshal(row)
		if err != nil {
			return err
		}
		docs = append(docs, b)
	}
	return r.desk.store.PutTrialRows(ctx, r.job.row.No, dataset, from, docs)
}

// compute reads the rows back out of the schema of the trial and makes of them what the plan of the candidate makes.
func (d *trialDesk) compute(ctx context.Context, j trialJob, out *trialOutcome) error {
	rows := make(map[string][]ingest.Row, len(out.stats))
	for _, st := range out.stats {
		docs, err := d.store.TrialRows(ctx, j.row.No, st.dataset)
		if err != nil {
			return err
		}
		list := make([]ingest.Row, 0, len(docs))
		for _, doc := range docs {
			var row ingest.Row
			if err := json.Unmarshal(doc, &row); err != nil {
				return err
			}
			list = append(list, row)
		}
		rows[st.dataset] = list
	}
	sp, err := ingest.PreviewRows(j.plan, rows)
	if err != nil {
		return err
	}
	// the same rows must make the same of the plan: a preview that differs from itself is told before anything is shown (defect 10 of ADR-0241)
	if again, err := ingest.PreviewRows(j.plan, rows); err != nil || !reflect.DeepEqual(sp, again) {
		return kernel.Errorf(kernel.CodeInternal, "the same rows made two different things of the plan")
	}
	out.report, out.samples = reportOf(out.stats, sp)
	return nil
}

// trialReport is what the trial shows of the rows: the numbers of a report of a run that the reading and the plan give alone (the datasets, what the feeds
// identify, the links, the problems of the rows) and the names of what a trial does not look at (unchecked).
type trialReport struct {
	Datasets  []trialDataset `json:"datasets"`
	Feeds     []trialFeed    `json:"feeds"`
	Links     []trialLink    `json:"links"`
	Problems  []trialCount   `json:"problems"`
	Unchecked []string       `json:"unchecked"`
}

type trialDataset struct {
	Dataset    string `json:"dataset"`
	Pages      int    `json:"pages"`
	Rows       int    `json:"rows"`
	Records    int    `json:"records"`
	Unreadable int    `json:"unreadable"`
	Skipped    int    `json:"skipped"`
	Filtered   int    `json:"filtered"`
	Duplicates int    `json:"duplicates"`
	Coverage   string `json:"coverage"`
	Read       string `json:"read"`
}

type trialFeed struct {
	Dataset    string `json:"dataset"`
	Feed       string `json:"feed"`
	ObjectType string `json:"object_type"`
	Keyed      int    `json:"keyed"`
	Distinct   int    `json:"distinct"`
	NoIdentity int    `json:"no_identity"`
	Claims     int    `json:"claims"`
}

type trialLink struct {
	Link       string `json:"link"`
	LinkType   string `json:"link_type"`
	FromEnds   int    `json:"from_ends"`
	ToEnds     int    `json:"to_ends"`
	Matched    int    `json:"matched"`
	OutsideMay int    `json:"outside_may"`
}

type trialCount struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

// trialSample is where a problem of a row is, by its place and never by its value: the dataset, the feed, the kind of the problem, the column and the row.
type trialSample struct {
	Dataset string `json:"dataset"`
	Feed    string `json:"feed"`
	Kind    string `json:"kind"`
	Field   string `json:"field"`
	Row     int    `json:"row"`
}

// What a trial does not look at: the comparison of the rows with what the KG holds (so what a run would add, change or close), and the safeguards that judge that
// comparison. A trial writes nothing to the KG, and reads of it nothing but the definitions.
var trialUnchecked = []string{"kg_difference", "safeguards"}

// reportOf makes the report of a trial of what was read and what the plan makes of it.
func reportOf(stats []trialStat, sp ingest.SamplePreview) (*trialReport, []trialSample) {
	rep := &trialReport{Datasets: []trialDataset{}, Feeds: []trialFeed{}, Links: []trialLink{}, Problems: []trialCount{},
		Unchecked: append(append([]string{}, sp.Unchecked...), trialUnchecked...)}
	made := map[string]ingest.SampleDataset{}
	for _, d := range sp.Datasets {
		made[d.Dataset] = d
		for _, f := range d.Feeds {
			rep.Feeds = append(rep.Feeds, trialFeed{Dataset: d.Dataset, Feed: f.Feed, ObjectType: f.ObjectType, Keyed: f.Keyed, Distinct: f.Distinct, NoIdentity: f.NoIdentity, Claims: f.Claims})
		}
	}
	for _, st := range stats {
		m := made[st.dataset]
		rep.Datasets = append(rep.Datasets, trialDataset{Dataset: st.dataset, Pages: st.pages, Rows: st.rows, Records: m.Records, Unreadable: st.unreadable + m.Unreadable,
			Skipped: st.skipped + m.Skipped, Filtered: m.Filtered, Duplicates: m.DuplicateKeys, Coverage: st.coverage(), Read: "full"})
	}
	for _, l := range sp.Links {
		rep.Links = append(rep.Links, trialLink{Link: l.Link, LinkType: l.LinkType, FromEnds: l.FromEnds, ToEnds: l.ToEnds, Matched: l.Matched, OutsideMay: l.OutsideMay})
	}
	counts := map[string]int{}
	var samples []trialSample
	for _, p := range sp.Problems {
		counts[p.Kind]++
		if len(samples) < maxTrialSamples {
			samples = append(samples, trialSample{Dataset: p.Dataset, Feed: p.Feed, Kind: p.Kind, Field: p.Field, Row: p.Row})
		}
	}
	kinds := make([]string, 0, len(counts))
	for k := range counts {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		rep.Problems = append(rep.Problems, trialCount{Code: k, Count: counts[k]})
	}
	return rep, samples
}
