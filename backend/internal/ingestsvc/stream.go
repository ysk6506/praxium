package ingestsvc

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The stream (REQ-125, REQ-126, REQ-127, ADR-0189, ADR-0227). PushEvents takes the changes of the records of a source in as events and writes them to the
// record of runs before it answers (ADR-0212): a server that goes down loses none of them. FlushStream (and the tick of the service) applies what is
// gathered as a small run of the source: its pages are the events, its definition is the one the source's batch reads by, and it is read as what was
// seen, so it closes nothing. A run that changes only volatile values makes no version (the staged volatile step writes them in place, ADR-0099); one
// whose events also change versioned values or make objects is any other run. One run of a source is open at a time, so while a run waits (for a place,
// or for a person to confirm what a safeguard stopped) the events go on being gathered, up to the limits of the buffer, and the next run takes them in
// batches. A source that an operator put on hold has its events gathered and not applied until it is let go. The windows and the breaker of a source
// are of reading it, which a stream does not do, so they do not stop a stream and its failures do not count against the source.

// The defaults of the stream: events a run applies at the most, how long the oldest event waits for more, how many events are gathered for all the
// sources and for one before more are refused, how long the id of an applied event is remembered and how many runs may fail with the same events.
const (
	DefaultStreamBatch        = 10_000
	DefaultStreamWait         = 2 * time.Second
	DefaultStreamBuffer       = 200_000
	DefaultStreamSourceBuffer = 50_000
	DefaultStreamDedupe       = time.Hour
	DefaultStreamAttempts     = 5
	// DefaultStreamTick is how often a server looks for the events that are due to be applied.
	DefaultStreamTick = time.Second
	// MaxStreamPush is how many events one push holds at the most.
	MaxStreamPush = 1000
	// streamRetryFloor is the least a sender whose push was refused as full is told to wait.
	streamRetryFloor = 5 * time.Second
)

// CodeStreamFull is a push that the service did not take because it holds as many events as it may: nothing of the push is kept, and the sender sends
// it again later (StreamFullError says when).
const CodeStreamFull kernel.Code = "ingest_stream_full"

// CodeStreamUnsupported is a push to a server whose record of runs cannot keep the events of a stream.
const CodeStreamUnsupported kernel.Code = "ingest_stream_unsupported"

// StreamFullError is CodeStreamFull with when to send again (RetryAfter) and which limit was reached ("source" or "total").
type StreamFullError struct {
	RetryAfter time.Duration
	Which      string
	err        error
}

func (e *StreamFullError) Error() string { return e.err.Error() }
func (e *StreamFullError) Unwrap() error { return e.err }

// StreamPushResult says what a push did with its events: how many were gathered, and how many were an event the service had already (the same id).
type StreamPushResult struct {
	Accepted  int
	Duplicate int
}

// ChangeEvent is one change of one record of a dataset, as the entrance of the stream gives it (ingest.ChangeEvent).
type ChangeEvent = ingest.ChangeEvent

type streamKey struct{ kg, source string }

// inputStream is the kind of input a run of events keeps (the rows are in the buffer, under the number of the run).
const inputStream = "stream"

func (s *Service) buffer() (ingest.StreamBuffer, error) {
	if b, ok := s.cfg.Store.(ingest.StreamBuffer); ok {
		return b, nil
	}
	return nil, kernel.Errorf(CodeStreamUnsupported, "the record of runs of this server cannot keep the events of a stream")
}

func (s *Service) streamLimits() ingest.StreamLimits {
	lim := ingest.StreamLimits{Total: s.cfg.StreamBuffer, PerSource: s.cfg.StreamSourceBuffer}
	if lim.Total <= 0 {
		lim.Total = DefaultStreamBuffer
	}
	if lim.PerSource <= 0 {
		lim.PerSource = DefaultStreamSourceBuffer
	}
	return lim
}

func (s *Service) streamBatch() int {
	if s.cfg.StreamBatch > 0 {
		return s.cfg.StreamBatch
	}
	return DefaultStreamBatch
}

func (s *Service) streamWait() time.Duration {
	if s.cfg.StreamWait > 0 {
		return s.cfg.StreamWait
	}
	return DefaultStreamWait
}

// PushEvents gathers the events of a source: each names the dataset it is of and is the record as the source gives it. An event of a dataset the
// source does not have, of a dataset that is read only for the values of another, or without a record, refuses the whole push. The events that are
// gathered already (the same id of the same source, waiting or applied lately) are passed over. The source has to be one the service reads and not a
// disabled one. The events are written to the record of runs before PushEvents answers; nothing is applied by it: the run that applies them is
// started by FlushStream, or by the tick of the service. A buffer that would hold more than its limit takes nothing of the push (CodeStreamFull).
func (s *Service) PushEvents(ctx context.Context, kg, source string, events []ingest.ChangeEvent) (StreamPushResult, error) {
	return s.pushEvents(ctx, kg, source, events, false)
}

// PushBrokerEvents is PushEvents for the consumer of a Kafka source (ADR-0231): the source is of the kafka adapter, which has no push of its own to open,
// and it is the only entrance of the events of such a source. It answers as PushEvents does, so the consumer reads a full buffer as the HTTP entrance does.
func (s *Service) PushBrokerEvents(ctx context.Context, kg, source string, events []ingest.ChangeEvent) (StreamPushResult, error) {
	return s.pushEvents(ctx, kg, source, events, true)
}

func (s *Service) pushEvents(ctx context.Context, kg, source string, events []ingest.ChangeEvent, broker bool) (StreamPushResult, error) {
	if err := s.open(); err != nil {
		return StreamPushResult{}, err
	}
	buf, err := s.buffer()
	if err != nil {
		return StreamPushResult{}, err
	}
	if len(events) > MaxStreamPush {
		return StreamPushResult{}, kernel.Errorf(kernel.CodeInvalidValue, "a push holds at most %d events, not %d", MaxStreamPush, len(events))
	}
	plan, err := s.planFor(ctx, source)
	if err != nil {
		return StreamPushResult{}, err
	}
	if err := checkEvents(plan, events); err != nil {
		return StreamPushResult{}, err
	}
	if broker != (plan.Source.Adapter == ingest.AdapterKafka) || (!broker && (plan.Source.Push == nil || !plan.Source.Push.Enabled)) {
		return StreamPushResult{}, kernel.Errorf(CodePushClosed, "the source %q has not opened the push: its definition says push.enabled to take events", source)
	}
	res, err := s.addEvents(ctx, buf, kg, source, events)
	if err == nil {
		// the events a push brought, repeats included: it is what the entrance received
		if id := s.kgID(ctx, kg); !id.IsZero() {
			s.stats.received(id, source, s.cfg.Clock.Now(), events)
		}
	}
	return res, err
}

// addEvents writes the events to the buffer, all or none. A buffer that is full is settled once (the events of runs that are over count until they are
// settled) and tried again before the push is turned away.
func (s *Service) addEvents(ctx context.Context, buf ingest.StreamBuffer, kg, source string, events []ingest.ChangeEvent) (StreamPushResult, error) {
	now := s.cfg.Clock.Now()
	res, err := buf.AddStream(ctx, kg, source, events, now, s.streamLimits())
	if err == nil && res.Full {
		if _, serr := buf.SettleStreams(ctx, now, s.settleOf()); serr == nil {
			res, err = buf.AddStream(ctx, kg, source, events, now, s.streamLimits())
		}
	}
	if err != nil {
		return StreamPushResult{}, kernel.Wrap(CodeRowsNotKept, err, "the events were not accepted: they could not be written to the database; send them again")
	}
	if res.Full {
		return StreamPushResult{}, &StreamFullError{Which: res.Which, RetryAfter: max(streamRetryFloor, 2*s.streamWait()),
			err: kernel.Errorf(CodeStreamFull, "the buffer of the stream holds as many events as it may (%s): the push of %d events is not taken; send it again later", res.Which, len(events))}
	}
	return StreamPushResult{Accepted: res.Accepted, Duplicate: res.Duplicate}, nil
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

// Gathered is how many events of the source are gathered and no run has taken yet.
func (s *Service) Gathered(kg, source string) int {
	buf, err := s.buffer()
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	n, err := buf.WaitingStream(ctx, kg, source)
	if err != nil {
		return 0
	}
	return n
}

// FlushStream starts the run that applies the events gathered for the source, up to StreamBatch of them, the oldest first, and gives its number. It
// starts nothing (started is false) when none are gathered, when another flush is at work, when the source is on hold, and when the source has a run
// that is not over: the events stay gathered and the next flush takes them. The events are given to the run in the transaction that keeps its input, so
// a server that takes the run over has them. The run is held for its review when a safeguard stops it.
func (s *Service) FlushStream(ctx context.Context, kg, source string) (run RunID, started bool, err error) {
	buf, err := s.buffer()
	if err != nil {
		return 0, false, err
	}
	if s.cfg.Hold != nil && s.cfg.Hold(source) {
		return 0, false, nil
	}
	k := streamKey{kg, source}
	if !s.flushing.take(k) {
		return 0, false, nil
	}
	defer s.flushing.release(k)
	stored, err := buf.NextStream(ctx, kg, source, s.streamBatch())
	if err != nil || len(stored) == 0 {
		return 0, false, err
	}
	events, seqs := make([]ingest.ChangeEvent, len(stored)), make([]int64, len(stored))
	for i, st := range stored {
		events[i], seqs[i] = st.Event, st.Seq
	}
	reader := ingest.NewEventReader(events)
	run, err = s.startRun(ctx, runStart{kg: kg, source: source, mode: ingest.ApplyAutomatic, trigger: ingest.TriggerStream, events: reader,
		via: &readVia{reader: reader, kind: inputStream, seqs: seqs}})
	if _, open := ExistingRun(err); open {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return run, true, nil
}

// FlushDueStreams settles what the runs that are over left in the buffer and applies the events that are due, one run for each source that has some
// (as many as a run takes, or the oldest has waited long enough), and gives the sources it started a run of.
func (s *Service) FlushDueStreams(ctx context.Context) ([]string, error) {
	if err := s.open(); err != nil {
		return nil, err
	}
	buf, err := s.buffer()
	if err != nil {
		return nil, err
	}
	if st, err := buf.SettleStreams(ctx, s.cfg.Clock.Now(), s.settleOf()); err != nil {
		s.cfg.Log.Warn("praxium could not settle the events of the runs of a stream", slog.String("error", err.Error()))
	} else if st.Dropped > 0 {
		s.cfg.Log.Warn("praxium dropped the events of runs that did not apply them", slog.Int("events", st.Dropped))
	}
	due, err := buf.DueStreams(ctx)
	if err != nil {
		return nil, err
	}
	now := s.cfg.Clock.Now()
	s.closeDueWindows(ctx)
	var started []string
	for _, d := range due {
		if d.Waiting < s.streamBatch() && now.Before(d.Oldest.Add(s.streamWait())) {
			continue
		}
		if s.backoff.waiting(streamKey{s.kgID(ctx, d.KG).String(), d.Source}, now) {
			continue // the runs of the source failed lately: it is tried again after a wait that grows (ADR-0228)
		}
		_, ok, err := s.FlushStream(ctx, d.KG, d.Source)
		if err != nil {
			s.cfg.Log.Warn("praxium could not start the run of the events a stream gathered", slog.String("source", d.Source), slog.String("error", err.Error()))
			continue
		}
		if ok {
			started = append(started, d.Source)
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

// streamGuard keeps two flushes of the events of one source from taking the same events.
type streamGuard struct {
	mu   sync.Mutex
	busy map[streamKey]bool
}

func (g *streamGuard) take(k streamKey) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.busy == nil {
		g.busy = map[streamKey]bool{}
	}
	if g.busy[k] {
		return false
	}
	g.busy[k] = true
	return true
}

func (g *streamGuard) release(k streamKey) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.busy, k)
}

// streamLag is how long the events of a run waited, as the service tells it; nil when it cannot be read.
func (s *Service) streamLag(no int64) *ingest.StreamLag {
	buf, err := s.buffer()
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lag, err := buf.StreamRunLag(ctx, no, s.cfg.Clock.Now())
	if err != nil || lag.Events == 0 {
		return nil
	}
	return &lag
}

// settleOf is how the rows of the runs that are over are settled.
func (s *Service) settleOf() ingest.StreamSettle {
	o := ingest.StreamSettle{Window: s.cfg.StreamDedupe, MaxAttempts: s.cfg.StreamAttempts}
	if o.Window <= 0 {
		o.Window = DefaultStreamDedupe
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = DefaultStreamAttempts
	}
	return o
}

// refuseReadOfStreamOnly refuses a run that reads a source of the kafka adapter: the server reads its topics all the time, and a run of events it already holds
// (a flush of the stream) is the only run it has.
func refuseReadOfStreamOnly(src ingest.Source, reads bool) error {
	if reads && src.Adapter == ingest.AdapterKafka {
		return kernel.Errorf(CodeSourceStreamOnly, "the source %q is of the kafka adapter: the server reads its topics all the time, and a run reads nothing of it", src.ID)
	}
	return nil
}
