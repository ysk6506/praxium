package ingestsvc

import (
	"context"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// What the service tells of a run while it works (ADR-0224, Config.Note): that it started, each stage it comes to, and how far its receiving has got. The end
// of a run is told by Config.Changed. A run of a stream tells none of these: a run of a stream is made every few seconds for each source, and what it changed
// is told by the event of the objects it changed.

// RunNote is one thing the service tells of a run.
type RunNote struct {
	Run    int64
	KG     graph.KGID
	Source string
	// Started says that the run was opened just now, by Trigger (ingest.TriggerManual and the others).
	Started bool
	Trigger string
	// From and Stage are the stage the run was found in before (empty for the first this server sees) and the one it is in now.
	From, Stage ingest.RunStage
	// Progress says that Rows is how many rows the receiving has taken in so far; Expected is how many the last successful run of the source took in, or 0
	// when there was none.
	Progress       bool
	Rows, Expected int64
}

// noteWait is how long the service may take to read what a note names.
const noteWait = 3 * time.Second

// isStreamJob says that the run is of a stream.
func isStreamJob(j *job) bool {
	_, ok := j.reader.(*ingest.EventReader)
	return ok
}

// noteStarted tells that a run was opened.
func (s *Service) noteStarted(j *job, source, trigger string) {
	if s.cfg.Note == nil || isStreamJob(j) {
		return
	}
	s.cfg.Note(RunNote{Run: j.lease.No, KG: j.kg, Source: source, Started: true, Trigger: trigger})
}

// noter turns what the runner tells of one run into notes of the service. The source of the run and what it received the last time are read when the runner
// first tells of it.
type noter struct {
	s        *Service
	j        *job
	once     sync.Once
	source   string
	expected int64
}

// noterOf is the function the runner of the job tells Flow.Note to, or nil when no one wants it.
func (s *Service) noterOf(j *job) func(ingest.FlowNote) {
	if s.cfg.Note == nil || isStreamJob(j) {
		return nil
	}
	return (&noter{s: s, j: j}).note
}

func (n *noter) note(f ingest.FlowNote) {
	n.once.Do(n.learn)
	if n.source == "" {
		return
	}
	n.s.cfg.Note(RunNote{Run: f.Run, KG: n.j.kg, Source: n.source, From: f.From, Stage: f.Stage, Progress: f.Progress, Rows: f.Rows, Expected: n.expected})
}

// learn reads the source of the run (a run taken over has none in its job) and how many rows its source gave the last time it succeeded.
func (n *noter) learn() {
	ctx, cancel := context.WithTimeout(n.s.ctx, noteWait)
	defer cancel()
	n.source = n.j.source
	rec, err := n.s.cfg.Store.ReadRun(ctx, n.j.lease.No)
	if err != nil {
		return
	}
	if n.source == "" {
		n.source = rec.Source
	}
	if rec.Trigger == ingest.TriggerStream || rec.Kind == ingest.RunKindStream {
		n.source = "" // a run of a stream is told by the objects it changed
		return
	}
	n.expected = n.s.lastRows(ctx, rec)
}

// lastRows is how many rows the receiving of the last successful run of the source took in (not counting the runs of a stream, which take in the events of
// a few seconds); 0 when there was none or it cannot be read.
func (s *Service) lastRows(ctx context.Context, rec ingest.RunRecord) int64 {
	runs, err := s.cfg.Store.ListRuns(ctx, ingest.RunFilter{KG: rec.KG, Source: rec.Source, Stages: []ingest.RunStage{ingest.RunSucceeded}, Limit: 5})
	if err != nil {
		return 0
	}
	for _, r := range runs {
		if r.Kind == ingest.RunKindStream || r.No == rec.No {
			continue
		}
		totals, err := s.cfg.Store.RunTotals(ctx, r.No)
		if err != nil {
			return 0
		}
		var rows int64
		for _, d := range totals.Receive {
			rows += int64(d.Records)
		}
		return rows
	}
	return 0
}
