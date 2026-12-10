package ingestsvc

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The open run of a stream, and what the stream tells in aggregate (REQ-1300 to REQ-1304, ADR-0228). A run of events that succeeded is not told as a run:
// it is a chunk, taken into the open run of its source (ingest.StreamRuns) in the transaction that removes it, and told to the events of the KG as the objects
// it changed. The open run is closed into one run of the record after DefaultStreamRun or DefaultStreamRunChunks chunks, and that run is told once, with the
// reports of its chunks added up. An open run that held only changes of volatile values makes no run. What is left of every chunk, run or not, is a count by
// the minute of the events received and applied, the longest wait and the chunks that failed (StreamStat).
//
// A run that is not plain stays what it was: one that is held for a person (a safeguard, the first apply of a source, the review), one that was held once, one
// that a safeguard gave reasons for, and one that failed or was canceled. Such a run is a run of the record, told as any run, and it closes the open run of
// its source first so that the record reads in the order it happened.

// The defaults of the open run: how long it stays open and how many chunks it takes, and the longest a source that fails waits before its next run.
const (
	DefaultStreamRun       = 10 * time.Minute
	DefaultStreamRunChunks = 1000
	maxStreamBackoff       = time.Minute
)

// StreamStat is what a stream did in one minute: the events its source received and applied by dataset, how many chunks it applied and how many runs failed,
// and the longest an applied event waited. It is made from memory: a server that goes down loses at most the minute it was in (the open run and the events
// are in the database, and are not lost).
type StreamStat struct {
	KG     graph.KGID
	Source string
	// Minute is the start of the minute the counts are of.
	Minute time.Time
	// Received and Applied are events by dataset; an event is received when a push keeps it and applied when the chunk that took it succeeded.
	Received, Applied map[string]int
	Chunks, Failed    int
	LagMax            time.Duration
}

type statKey struct {
	kg, source string
	minute     time.Time
}

// streamStats collects the counts of the minutes until they are told.
type streamStats struct {
	mu sync.Mutex
	by map[statKey]*StreamStat
}

func (c *streamStats) of(kg graph.KGID, source string, at time.Time) *StreamStat {
	k := statKey{kg.String(), source, at.UTC().Truncate(time.Minute)}
	if c.by == nil {
		c.by = map[statKey]*StreamStat{}
	}
	st := c.by[k]
	if st == nil {
		st = &StreamStat{KG: kg, Source: source, Minute: k.minute, Received: map[string]int{}, Applied: map[string]int{}}
		c.by[k] = st
	}
	return st
}

func (c *streamStats) received(kg graph.KGID, source string, at time.Time, events []ingest.ChangeEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.of(kg, source, at)
	for _, e := range events {
		st.Received[e.Dataset]++
	}
}

func (c *streamStats) applied(kg graph.KGID, source string, at time.Time, report ingest.RunReport, lag time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.of(kg, source, at)
	for _, d := range report.Datasets {
		st.Applied[d.Dataset] += d.Records
	}
	st.Chunks++
	st.LagMax = max(st.LagMax, lag)
}

func (c *streamStats) failed(kg graph.KGID, source string, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.of(kg, source, at).Failed++
}

// take gives the counts of the minutes that are over at the time (all of them when all is set), the oldest first.
func (c *streamStats) take(now time.Time, all bool) []StreamStat {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []StreamStat
	for k, st := range c.by {
		if all || !k.minute.Add(time.Minute).After(now) {
			out = append(out, *st)
			delete(c.by, k)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Minute.Equal(out[j].Minute) {
			return out[i].Minute.Before(out[j].Minute)
		}
		if out[i].KG != out[j].KG {
			return out[i].KG.String() < out[j].KG.String()
		}
		return out[i].Source < out[j].Source
	})
	return out
}

// streamBackoff keeps a source whose runs fail from being tried every tick: the wait doubles with every failure in a row, up to maxStreamBackoff, and a run
// that succeeds ends it. It is in memory.
type streamBackoff struct {
	mu sync.Mutex
	by map[streamKey]backoff
}

type backoff struct {
	n     int
	until time.Time
}

func (b *streamBackoff) fail(k streamKey, now time.Time, base time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.by == nil {
		b.by = map[streamKey]backoff{}
	}
	cur := b.by[k]
	cur.n++
	wait := base
	for i := 1; i < cur.n && wait < maxStreamBackoff; i++ {
		wait *= 2
	}
	cur.until = now.Add(min(wait, maxStreamBackoff))
	b.by[k] = cur
}

func (b *streamBackoff) ok(k streamKey) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.by, k)
}

func (b *streamBackoff) waiting(k streamKey, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return now.Before(b.by[k].until)
}

func (s *Service) streamRuns() (ingest.StreamRuns, bool) {
	r, ok := s.cfg.Store.(ingest.StreamRuns)
	return r, ok
}

func (s *Service) streamRunFor() time.Duration {
	if s.cfg.StreamRun > 0 {
		return s.cfg.StreamRun
	}
	return DefaultStreamRun
}

func (s *Service) streamRunChunks() int {
	if s.cfg.StreamRunChunks > 0 {
		return s.cfg.StreamRunChunks
	}
	return DefaultStreamRunChunks
}

// kgID is the id of the KG a push names (its id, its name or main), which the counts are kept under; a KG that cannot be read keeps the name as it was given.
func (s *Service) kgID(ctx context.Context, ref string) graph.KGID {
	if id, ok := s.kgIDs.Load(ref); ok {
		return id.(graph.KGID)
	}
	kg, err := s.cfg.KGs.GetKG(ctx, ref)
	if err != nil {
		return graph.KGID{}
	}
	s.kgIDs.Store(ref, kg.ID)
	return kg.ID
}

// loud says whether a run did more than change volatile values: it moved a chunk of the KG, or it gave problems, waits or warnings. A run of events reads its
// datasets as what was seen, so every one of them is an incomplete capture (ingest.ProblemIncomplete): that is what a stream is, not a problem to look at.
func loud(res ingest.FlowResult) bool {
	r := res.Report
	for _, p := range r.Problems {
		if p.Code != ingest.ProblemIncomplete && p.Count > 0 {
			return true
		}
	}
	return res.Applied.ToSeq > res.Applied.FromSeq || r.Diff.Chunks > 0 || len(r.OtherSources) > 0 || len(r.Waiting) > 0 || len(r.Warnings) > 0
}

// plain says whether a run of events that succeeded was never held for a person and no safeguard gave a reason for it.
func plain(rec ingest.RunRecord, res ingest.FlowResult) bool {
	return rec.ApplyMode == ingest.ApplyAutomatic && rec.Totals.Review.Round == 0 && len(res.Guard) == 0 && len(rec.Totals.Guard) == 0
}

// foldChunk takes the run into the open run of its source, tells its changes of objects to the KG as a chunk, and counts it. False says the run is not taken in
// (it is not plain, the record cannot, or the transaction failed) and is told as any run.
func (s *Service) foldChunk(no int64, rec ingest.RunRecord, res ingest.FlowResult, lag *ingest.StreamLag) bool {
	runs, ok := s.streamRuns()
	if !ok || !plain(rec, res) {
		return false
	}
	now := s.cfg.Clock.Now()
	c := ingest.StreamChunk{Run: no, KG: rec.KG, Source: rec.Source, Started: now, At: now, Applied: res.Applied, Report: res.Report, Loud: loud(res)}
	if lag != nil {
		c.Events, c.Lag = lag.Events, *lag
	}
	if c.Events == 0 {
		for _, d := range res.Report.Datasets {
			c.Events += d.Records
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 30*time.Second)
	defer cancel()
	if _, err := runs.FoldStreamChunk(ctx, c); err != nil {
		s.cfg.Log.Warn("praxium could not take a run of events into the open run of its source", slog.Int64("run", no), slog.String("error", err.Error()))
		return false
	}
	s.backoff.ok(streamKey{rec.KG.String(), rec.Source})
	s.stats.applied(rec.KG, rec.Source, now, res.Report, c.Lag.Max)
	if s.cfg.Chunk != nil && s.ctx.Err() == nil {
		s.cfg.Chunk(RunChange{KG: rec.KG, Source: rec.Source, End: res.End, Applied: res.Applied, Report: res.Report, Started: rec.StartedAt, Ended: rec.EndedAt, Stream: lag})
	}
	return true
}

// closeWindow closes the open run of the source and tells the run it made, if it made one.
func (s *Service) closeWindow(ctx context.Context, kg graph.KGID, source string) {
	runs, ok := s.streamRuns()
	if !ok {
		return
	}
	closed, err := runs.CloseStreamWindow(ctx, kg, source, s.cfg.Clock.Now())
	if err != nil {
		s.cfg.Log.Warn("praxium could not close the open run of a stream", slog.String("source", source), slog.String("error", err.Error()))
		return
	}
	if closed.Run == 0 || s.cfg.Changed == nil || s.ctx.Err() != nil {
		return
	}
	w := closed.Window
	s.cfg.Changed(RunChange{Run: closed.Run, KG: w.KG, Source: w.Source, End: ingest.RunEnd{Stage: ingest.RunSucceeded},
		Applied: ingest.AppliedRange{FromSeq: w.FromSeq, ToSeq: w.ToSeq, VolatileWritten: w.VolatileWritten}, Report: w.Report,
		Started: w.Opened, Ended: s.cfg.Clock.Now(), Set: w.SetNo, Chunks: w.Chunks})
}

// closeDueWindows closes the open runs that have been open for the time or hold the chunks they may, and tells the counts of the minutes that are over.
func (s *Service) closeDueWindows(ctx context.Context) {
	if runs, ok := s.streamRuns(); ok {
		wins, err := runs.StreamWindows(ctx)
		if err != nil {
			s.cfg.Log.Warn("praxium could not look at the open runs of the streams", slog.String("error", err.Error()))
		}
		now := s.cfg.Clock.Now()
		for _, w := range wins {
			if !now.Before(w.Opened.Add(s.streamRunFor())) || w.Chunks >= s.streamRunChunks() {
				s.closeWindow(ctx, w.KG, w.Source)
			}
		}
	}
	s.tellStats(false)
}

// tellStats tells the counts of the minutes that are over (all of them when all is set) to Config.StreamStats.
func (s *Service) tellStats(all bool) {
	if s.cfg.StreamStats == nil {
		return
	}
	for _, st := range s.stats.take(s.cfg.Clock.Now(), all) {
		s.cfg.StreamStats(st)
	}
}

// streamTold decides what a run of events that came to a state is told as. True says the run was taken into the open run of its source as a chunk (and its
// changes were told), so it is not told as a run. Anything else is a run of the record: a run that failed is counted and makes its source wait before the next one,
// and a run that is held, canceled or not plain closes the open run of its source first, so that the record reads in the order it happened.
func (s *Service) streamTold(no int64, rec ingest.RunRecord, res ingest.FlowResult, change *RunChange) bool {
	k := streamKey{rec.KG.String(), rec.Source}
	now := s.cfg.Clock.Now()
	switch {
	case res.End.Stage == ingest.RunSucceeded:
		change.Stream = s.streamLag(no)
		if s.foldChunk(no, rec, res, change.Stream) {
			return true
		}
	case res.End.Stage == ingest.RunFailed:
		s.stats.failed(rec.KG, rec.Source, now)
		s.backoff.fail(k, now, s.streamWait())
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 30*time.Second)
	defer cancel()
	s.closeWindow(ctx, rec.KG, rec.Source)
	return false
}
