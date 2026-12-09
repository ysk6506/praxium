package ingestsvc

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The smallest stream (REQ-125, REQ-126, REQ-127, ADR-0189). PushEvents gathers the changes of the records of a source as events; FlushStream (and
// the tick of the service) applies what is gathered as a small run of the source: its pages are the events, its definition is the one the
// source's batch reads by, and it is read as what was seen, so it closes nothing. One run of a source is open at a time, so while a run waits
// (for a place, or for a person to confirm what a safeguard stopped) the events go on being gathered, up to the buffer, and the next run takes
// them in batches. A run that a safeguard stops is held for its review whoever started it: the apply of the source waits, and the gathering does
// not stop (REQ-127).
//
// The events that are gathered and not yet in a run are in memory: a server that goes down loses them. That is what the whole read that goes
// with the stream is for (an incremental dataset's full_every, or a run a person asks to read whole): it finds what the events did not bring.

// The defaults of the stream: events a run applies at the most, how long the oldest event waits for more, and how many events are gathered
// for all the sources before more are refused (defaults.md: a batch of 10 000 rows or 2 seconds).
const (
	DefaultStreamBatch  = 10_000
	DefaultStreamWait   = 2 * time.Second
	DefaultStreamBuffer = 200_000
	// streamSeenFactor is how many event ids are remembered, as a multiple of the buffer: the repeats of an event that are far enough apart to
	// have been forgotten are the content hash's to stop (it makes no change of a record that says the same).
	streamSeenFactor = 2
)

// CodeStreamFull is a push that the service did not take because it holds as many events as it may: nothing of the push is kept, and the
// sender sends it again later.
const CodeStreamFull kernel.Code = "ingest_stream_full"

// CodeStreamLost is the end of a run of events that was left in the middle of its receiving when its server went down: the events were in
// that server's memory, so no other server can go on. The senders' next events, and the whole read that goes with the stream, make up for them.
const CodeStreamLost kernel.Code = "ingest_stream_lost"

// StreamPushResult says what PushEvents did with its events: how many were gathered, and how many were an event the service had already (the same id).
type StreamPushResult struct {
	Accepted  int
	Duplicate int
}

type streamKey struct{ kg, source string }

// streamBuf is the events of one source of one KG, in the order they came, and when the oldest of them came. flushing says that a run is
// being opened for them, so that two flushes do not take the same events.
type streamBuf struct {
	events   []ingest.ChangeEvent
	since    time.Time
	flushing bool
}

// streamBuffers is every buffer of the service, with the ids it has seen.
type streamBuffers struct {
	mu    sync.Mutex
	by    map[streamKey]*streamBuf
	total int
	seen  map[string]struct{}
	order []string
	cfg   struct {
		batch, buffer int
		wait          time.Duration
	}
}

func (b *streamBuffers) init(cfg Config) {
	b.by, b.seen = map[streamKey]*streamBuf{}, map[string]struct{}{}
	b.cfg.batch, b.cfg.buffer, b.cfg.wait = cfg.StreamBatch, cfg.StreamBuffer, cfg.StreamWait
	if b.cfg.batch <= 0 {
		b.cfg.batch = DefaultStreamBatch
	}
	if b.cfg.buffer <= 0 {
		b.cfg.buffer = DefaultStreamBuffer
	}
	if b.cfg.wait <= 0 {
		b.cfg.wait = DefaultStreamWait
	}
}

// PushEvents gathers the events of a source: each names the dataset it is of and is the record as the source gives it. An event of a dataset the
// source does not have, of a dataset that is read only for the values of another, or without a record, refuses the whole push. The events
// that are already gathered (the same id of the same source) are passed over. The source has to be one the service reads and not a disabled
// one. Nothing is applied by PushEvents: the run that applies them is started by FlushStream, or by the tick of the service.
func (s *Service) PushEvents(ctx context.Context, kg, source string, events []ingest.ChangeEvent) (StreamPushResult, error) {
	if err := s.open(); err != nil {
		return StreamPushResult{}, err
	}
	plan, err := s.planFor(ctx, source)
	if err != nil {
		return StreamPushResult{}, err
	}
	if err := checkEvents(plan, events); err != nil {
		return StreamPushResult{}, err
	}
	return s.streams.add(streamKey{kg, source}, events, s.cfg.Clock.Now())
}

// planFor is the plan of the source as the definitions are now, and a refusal for a source that cannot be pushed to.
func (s *Service) planFor(ctx context.Context, source string) (*ingest.Plan, error) {
	setup, err := s.cfg.Sources.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = setup.Close() }()
	plan := planOf(setup.Plans(), source)
	switch {
	case plan == nil:
		return nil, kernel.Errorf(kernel.CodeNotFound, "the definitions have no source %q with a mapping", source)
	case plan.Source.Disabled:
		return nil, kernel.Errorf(CodeSourceDisabled, "the source %q is disabled in its definition", source)
	}
	return plan, nil
}

func checkEvents(plan *ingest.Plan, events []ingest.ChangeEvent) error {
	datasets := map[string]bool{}
	for _, ds := range plan.Source.Datasets {
		if !ds.Helper() && !ds.IsChild() && plan.Source.Adapter != ingest.AdapterFile {
			datasets[ds.ID] = true
		}
	}
	for i, e := range events {
		switch {
		case e.ID == "":
			return kernel.Errorf(kernel.CodeInvalidValue, "event %d has no id: an event that is sent twice is told by it", i)
		case !datasets[e.Dataset]:
			return kernel.Errorf(kernel.CodeInvalidValue, "event %d is of the dataset %q, which is not a dataset of source %s whose records come as JSON objects", i, e.Dataset, plan.Source.ID)
		case e.Record == nil:
			return kernel.Errorf(kernel.CodeInvalidValue, "event %d has no record", i)
		}
	}
	return nil
}

func (b *streamBuffers) add(k streamKey, events []ingest.ChangeEvent, now time.Time) (StreamPushResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var fresh []ingest.ChangeEvent
	inPush := map[string]bool{}
	for _, e := range events {
		id := k.kg + "\x00" + k.source + "\x00" + e.ID
		if _, again := b.seen[id]; again || inPush[id] {
			continue
		}
		inPush[id] = true
		fresh = append(fresh, e)
	}
	if b.total+len(fresh) > b.cfg.buffer {
		return StreamPushResult{}, kernel.Errorf(CodeStreamFull, "the service holds %d events and may hold %d: the push of %d events is not taken; send it again later", b.total, b.cfg.buffer, len(fresh))
	}
	buf := b.by[k]
	if buf == nil {
		buf = &streamBuf{}
		b.by[k] = buf
	}
	if len(buf.events) == 0 && len(fresh) > 0 {
		buf.since = now
	}
	for _, e := range fresh {
		id := k.kg + "\x00" + k.source + "\x00" + e.ID
		b.seen[id] = struct{}{}
		b.order = append(b.order, id)
	}
	for len(b.order) > b.cfg.buffer*streamSeenFactor {
		delete(b.seen, b.order[0])
		b.order = b.order[1:]
	}
	buf.events = append(buf.events, fresh...)
	b.total += len(fresh)
	return StreamPushResult{Accepted: len(fresh), Duplicate: len(events) - len(fresh)}, nil
}

// Gathered is how many events of the source are gathered and not yet in a run.
func (s *Service) Gathered(kg, source string) int {
	s.streams.mu.Lock()
	defer s.streams.mu.Unlock()
	if buf := s.streams.by[streamKey{kg, source}]; buf != nil {
		return len(buf.events)
	}
	return 0
}

// FlushStream starts the run that applies the events gathered for the source, up to StreamBatch of them, the oldest first, and gives its
// number. It starts nothing (started is false) when none are gathered, when another flush is at work, and when the source has a run that is not
// over: the events stay gathered and the next flush takes them. The run is held for its review when a safeguard stops it.
func (s *Service) FlushStream(ctx context.Context, kg, source string) (run RunID, started bool, err error) {
	batch, release := s.streams.take(streamKey{kg, source})
	if len(batch) == 0 {
		return 0, false, nil
	}
	defer release()
	run, err = s.startRun(ctx, kg, source, nil, runAsk{mode: ingest.ApplyAutomatic, trigger: ingest.TriggerStream, events: ingest.NewEventReader(batch)})
	if _, open := ExistingRun(err); open {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	s.streams.drop(streamKey{kg, source}, len(batch))
	return run, true, nil
}

// take gives the events a flush applies and a way to let the buffer go, or nothing when there are none or a flush is at work.
func (b *streamBuffers) take(k streamKey) ([]ingest.ChangeEvent, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	buf := b.by[k]
	if buf == nil || buf.flushing || len(buf.events) == 0 {
		return nil, nil
	}
	buf.flushing = true
	n := min(len(buf.events), b.cfg.batch)
	return append([]ingest.ChangeEvent(nil), buf.events[:n]...), func() {
		b.mu.Lock()
		buf.flushing = false
		b.mu.Unlock()
	}
}

// drop removes the first n events of a buffer, which the run that was just opened has taken.
func (b *streamBuffers) drop(k streamKey, n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	buf := b.by[k]
	buf.events = buf.events[n:]
	b.total -= n
	if len(buf.events) == 0 {
		buf.events = nil
	}
}

// due lists the buffers whose events are to be applied now: as many as a run takes, or the oldest has waited long enough.
func (b *streamBuffers) due(now time.Time) []streamKey {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []streamKey
	for k, buf := range b.by {
		if buf.flushing || len(buf.events) == 0 {
			continue
		}
		if len(buf.events) >= b.cfg.batch || !now.Before(buf.since.Add(b.cfg.wait)) {
			out = append(out, k)
		}
	}
	return out
}

// FlushDueStreams applies the events that are due, one run for each source that has some, and gives the sources it started a run of.
func (s *Service) FlushDueStreams(ctx context.Context) ([]string, error) {
	if err := s.open(); err != nil {
		return nil, err
	}
	var started []string
	for _, k := range s.streams.due(s.cfg.Clock.Now()) {
		_, ok, err := s.FlushStream(ctx, k.kg, k.source)
		if err != nil {
			s.cfg.Log.Warn("praxium could not start the run of the events a stream gathered", slog.String("source", k.source), slog.String("error", err.Error()))
			continue
		}
		if ok {
			started = append(started, k.source)
		}
	}
	return started, nil
}

func (s *Service) runStreams() {
	defer s.wg.Done()
	t := time.NewTicker(s.cfg.StreamTick)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		if _, err := s.FlushDueStreams(s.ctx); err != nil && s.ctx.Err() == nil {
			s.cfg.Log.Warn("praxium could not look at the events a stream gathered", slog.String("error", err.Error()))
		}
	}
}
