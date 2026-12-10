package kafkasource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// consumer reads the topics of one source. It lives until its context ends; a session that fails is made again after a wait that grows.
type consumer struct {
	cfg     Config
	src     ingest.Source
	secrets secrets.Opener
	log     *slog.Logger
	clock   kernel.Clock
	sink    Sink
	topics  []string
	byTopic map[string]ingest.Dataset

	mu       sync.Mutex
	state    string
	reason   string
	since    time.Time
	received int64
	problems int64
	connFail int64
	comFail  int64
	last     time.Time
	delay    time.Duration
	pos      map[tp]int64
	end      map[tp]int64
	assigned map[tp]bool
	recent   []ingest.KafkaProblem
	wins     map[time.Time]*Stat
	// consecutive failures of the connections of the session, and the reason of the newest
	streak       int
	streakReason string
	// progressed says that the session read a batch and kept it, so that the wait after a failure starts from its floor again.
	progressed bool
}

type tp struct {
	topic string
	part  int32
}

func newConsumer(cfg Config, src ingest.Source) *consumer {
	c := &consumer{cfg: cfg, src: src, secrets: cfg.Secrets, log: cfg.Log, clock: cfg.Clock, sink: cfg.Sink,
		byTopic: src.KafkaDatasets(), pos: map[tp]int64{}, end: map[tp]int64{}, assigned: map[tp]bool{}, wins: map[time.Time]*Stat{}}
	for t := range c.byTopic {
		c.topics = append(c.topics, t)
	}
	sort.Strings(c.topics)
	c.setState(ingest.KafkaConnecting, "")
	return c
}

func (c *consumer) now() time.Time { return c.clock.Now() }

// run keeps sessions until the context ends.
func (c *consumer) run(ctx context.Context) {
	wait := c.cfg.backoffMin()
	for ctx.Err() == nil {
		c.mu.Lock()
		c.progressed = false
		c.mu.Unlock()
		err := c.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, ErrStopped) {
			c.setState(ingest.KafkaStopped, "")
			return
		}
		reason := reasonOf(err)
		c.setState(ingest.KafkaFailed, reason)
		if c.log != nil {
			c.log.Warn("kafka: the consumer of a source stopped and will try again", slog.String("source", c.src.ID), slog.String("reason", reason), slog.Duration("wait", wait))
		}
		c.mu.Lock()
		if c.progressed {
			wait = c.cfg.backoffMin()
		}
		c.mu.Unlock()
		if !sleep(ctx, wait) {
			return
		}
		wait = min(wait*2, c.cfg.backoffMax())
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// session makes the client and reads until something that the client cannot get over happens, or the context ends.
func (c *consumer) session(ctx context.Context) error {
	m, err := c.material(ctx)
	if err != nil {
		return err
	}
	dial, err := c.dialOf(ctx, m)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.streak, c.streakReason = 0, ""
	c.assigned = map[tp]bool{}
	c.mu.Unlock()
	cl, err := kgo.NewClient(c.options(m, dial)...)
	if err != nil {
		return &failure{ingest.KafkaReasonUnknown}
	}
	defer cl.Close()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go c.watchEnds(sctx, cl)
	for {
		recs, closed := c.poll(sctx, cl)
		if closed || ctx.Err() != nil {
			return ctx.Err()
		}
		if len(recs) == 0 {
			if err := c.idle(); err != nil {
				return err
			}
			continue
		}
		if err := c.handle(ctx, cl, recs); err != nil {
			return err
		}
	}
}

// dialOf is how the session connects: through the dialer of the server, to the brokers the definition lists, with the CA of the secret.
func (c *consumer) dialOf(ctx context.Context, m material) (egress.DialFunc, error) {
	if c.cfg.Dialer == nil {
		return nil, &failure{ingest.KafkaReasonEgress}
	}
	dialer, err := c.cfg.Dialer(ctx)
	if err != nil {
		return nil, &failure{ingest.KafkaReasonEgress}
	}
	dial, err := dialer.BrokerDial(m.caPEM, c.src.Kafka.Brokers)
	if err != nil {
		return nil, &failure{ingest.KafkaReasonSecret}
	}
	return dial, nil
}

// options are the settings of the client: the group, the topics, the manual commit, where to start, the sign-in and the waits.
func (c *consumer) options(m material, dial egress.DialFunc) []kgo.Opt {
	start := kgo.NewOffset().AtStart()
	if c.src.Kafka.StartOrDefault() == ingest.KafkaStartLatest {
		start = kgo.NewOffset().AtEnd()
	}
	opts := []kgo.Opt{
		kgo.SeedBrokers(c.src.Kafka.Brokers...),
		kgo.Dialer(dial),
		kgo.ClientID("praxium"),
		kgo.ConsumerGroup(c.src.Kafka.Group),
		kgo.ConsumeTopics(c.topics...),
		kgo.DisableAutoCommit(),
		kgo.WithHooks(hooks{c}),
		kgo.OnPartitionsAssigned(c.onAssigned),
		kgo.OnPartitionsRevoked(c.onRevoked),
		kgo.OnPartitionsLost(c.onRevoked),
		kgo.FetchMaxWait(time.Second),
		kgo.RequestRetries(2),
		kgo.RetryTimeout(10 * time.Second),
		kgo.ConsumeResetOffset(start),
	}
	if m.mech != nil {
		opts = append(opts, kgo.SASL(m.mech))
	}
	if c.cfg.Session > 0 {
		opts = append(opts, kgo.SessionTimeout(c.cfg.Session), kgo.HeartbeatInterval(c.cfg.Session/3), kgo.RebalanceTimeout(c.cfg.Session))
	}
	return opts
}

// poll waits for messages for one poll time. It tells what the client said of a topic or a group that failed, and whether the client is closed.
func (c *consumer) poll(ctx context.Context, cl *kgo.Client) ([]*kgo.Record, bool) {
	pctx, cancel := context.WithTimeout(ctx, c.cfg.poll())
	fs := cl.PollRecords(pctx, c.cfg.maxBatch())
	cancel()
	if fs.IsClientClosed() {
		return nil, true
	}
	for _, fe := range fs.Errors() {
		if errors.Is(fe.Err, context.DeadlineExceeded) || errors.Is(fe.Err, context.Canceled) {
			continue
		}
		c.noteFetchError(fe.Err)
	}
	return fs.Records(), false
}

// idle is what a poll that gave nothing says of the connection: a session whose connections fail again and again is ended, so that the next one opens the
// secrets again (a secret that was replaced is read anew) and the wait before it grows.
func (c *consumer) idle() error {
	c.mu.Lock()
	streak, reason, assigned := c.streak, c.streakReason, len(c.assigned)
	c.mu.Unlock()
	switch {
	case streak >= 3 && reason != "":
		return &failure{reason}
	case streak > 0 && reason != "":
		c.setState(ingest.KafkaConnecting, reason)
	case assigned > 0:
		c.setState(ingest.KafkaReading, "")
	}
	return nil
}

// handle turns a batch of messages into events, hands them to the stream and, when they are kept, commits the position of the group.
func (c *consumer) handle(ctx context.Context, cl *kgo.Client, recs []*kgo.Record) error {
	events := make([]ingest.ChangeEvent, 0, len(recs))
	now := c.now()
	var maxDelay time.Duration
	for _, r := range recs {
		ds := c.byTopic[r.Topic].ID
		ev, reason := eventOf(r, ds, now)
		if reason != "" {
			c.noteProblem(r, ds, reason, now)
		} else {
			events = append(events, ev)
		}
		if d := now.Sub(r.Timestamp); !r.Timestamp.IsZero() && d > maxDelay {
			maxDelay = d
		}
	}
	if len(events) > 0 {
		if err := c.push(ctx, cl, events); err != nil {
			return err
		}
	}
	c.mu.Lock()
	c.progressed = true
	c.received += int64(len(events))
	c.last = now
	c.delay = maxDelay
	for _, r := range recs {
		k := tp{r.Topic, r.Partition}
		if r.Offset+1 > c.pos[k] {
			c.pos[k] = r.Offset + 1
		}
	}
	c.window(now).ReadDelay = max(c.window(now).ReadDelay, maxDelay)
	c.mu.Unlock()
	c.setState(ingest.KafkaReading, "")
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := cl.CommitRecords(cctx, recs...); err != nil && ctx.Err() == nil {
		c.mu.Lock()
		c.comFail++
		c.mu.Unlock()
		if c.log != nil {
			c.log.Warn("kafka: the position of the group was not committed; the batch may be read again, and its events are duplicates", slog.String("source", c.src.ID))
		}
	}
	return nil
}

// push hands the events to the sink until it keeps them. A full buffer stops the reading for the time the sink says; a store that fails is tried again with a
// growing wait; a source that is stopped ends the session; an event the definition no longer takes ends the session, so that the next one reads the new definition.
func (c *consumer) push(ctx context.Context, cl *kgo.Client, events []ingest.ChangeEvent) error {
	wait := c.cfg.backoffMin()
	paused := false
	defer func() {
		if paused {
			cl.ResumeFetchTopics(c.topics...)
		}
	}()
	for {
		err := c.sink.Push(ctx, c.src.ID, events)
		var full *FullError
		switch {
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, ErrStopped):
			return ErrStopped
		case errors.As(err, &full):
			if !paused {
				cl.PauseFetchTopics(c.topics...)
				paused = true
			}
			c.setState(ingest.KafkaBufferFull, "")
			if !sleep(ctx, max(full.RetryAfter, 100*time.Millisecond)) {
				return ctx.Err()
			}
		case kernel.CodeOf(err) == kernel.CodeInvalidValue || kernel.CodeOf(err) == kernel.CodeNotFound:
			return &failure{ingest.KafkaReasonUnknown}
		default:
			c.setState(ingest.KafkaFailed, ingest.KafkaReasonStoreFailed)
			if !sleep(ctx, wait) {
				return ctx.Err()
			}
			wait = min(wait*2, c.cfg.backoffMax())
		}
	}
}

// eventOf makes the event of a message: its id is the topic, the partition and the offset, so the same message is the same event however many times it is
// read; it is observed when the broker stored it. A message that is no change of a record is a problem and gives the reason.
func eventOf(r *kgo.Record, dataset string, now time.Time) (ingest.ChangeEvent, string) {
	switch {
	case len(r.Value) == 0:
		return ingest.ChangeEvent{}, "empty"
	case len(r.Value) > ingest.MaxKafkaMessageBytes:
		return ingest.ChangeEvent{}, "too_large"
	}
	dec := json.NewDecoder(bytes.NewReader(r.Value))
	dec.UseNumber()
	var rec map[string]any
	if err := dec.Decode(&rec); err != nil {
		return ingest.ChangeEvent{}, "not_json"
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ingest.ChangeEvent{}, "not_json"
	}
	if rec == nil {
		return ingest.ChangeEvent{}, "not_object"
	}
	at := r.Timestamp
	if at.IsZero() {
		at = now
	}
	return ingest.ChangeEvent{ID: EventID(r.Topic, r.Partition, r.Offset), Dataset: dataset, Record: rec, Observed: at.UTC()}, ""
}

// EventID is the id of the event of a message: where the message is, so that it does not change when the message is read again.
func EventID(topic string, partition int32, offset int64) string {
	return "kafka:" + topic + ":" + strconv.Itoa(int(partition)) + ":" + strconv.FormatInt(offset, 10)
}
