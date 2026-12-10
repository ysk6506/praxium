package kafkasource

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// Sink takes the events of a batch of messages into the stream buffer, and answers only when they are kept in the database. A buffer that is full is a
// *FullError and a source that is disabled or gone is ErrStopped; anything else is a failure to keep them, which the consumer tries again.
type Sink interface {
	Push(ctx context.Context, source string, events []ingest.ChangeEvent) error
}

// FullError is a buffer that holds as many events as it may (ingest_stream_full): the consumer stops reading for RetryAfter and sends the batch again.
type FullError struct{ RetryAfter time.Duration }

func (e *FullError) Error() string { return "the buffer of the stream is full" }

// ErrStopped is a source the stream does not take events of any more (disabled, or not in the definitions): the consumer ends.
var ErrStopped = errors.New("kafkasource: the source is stopped")

// Config is what a Manager is made from.
type Config struct {
	// Sources gives the sources the server is to read now: the sources of the adapter kafka that are not disabled.
	Sources func(ctx context.Context) ([]ingest.Source, error)
	Sink    Sink
	// Secrets opens the secrets the definitions name: the opening port only.
	Secrets secrets.Opener
	// Dialer gives the dialer of adapter.egress as the policy of the server is now; every connection goes through it. It is asked when a session starts.
	Dialer func(ctx context.Context) (*egress.Dialer, error)
	Clock  kernel.Clock
	Log    *slog.Logger
	// Stat is told the counts of every minute that is over (Stat); it runs on the goroutine of the manager.
	Stat func(Stat)
	// Tuning; zero is the default.
	Reconcile  time.Duration // how often the definitions are looked at (5s)
	MaxBatch   int           // messages in one batch (1000, at most ingestsvc.MaxStreamPush)
	Poll       time.Duration // how long one poll waits for a message (1s)
	LagEvery   time.Duration // how often the ends of the partitions are asked (10s)
	BackoffMin time.Duration // the wait after a failed session (1s)
	BackoffMax time.Duration // and its ceiling (1m)
	// Rebalance is how long a group waits for a member that does not answer (kgo's session timeout; 30s). Tests make it short.
	Session time.Duration
}

func (c Config) reconcile() time.Duration { return orDur(c.Reconcile, 5*time.Second) }
func (c Config) maxBatch() int {
	if c.MaxBatch > 0 {
		return c.MaxBatch
	}
	return 1000
}
func (c Config) poll() time.Duration       { return orDur(c.Poll, time.Second) }
func (c Config) lagEvery() time.Duration   { return orDur(c.LagEvery, 10*time.Second) }
func (c Config) backoffMin() time.Duration { return orDur(c.BackoffMin, time.Second) }
func (c Config) backoffMax() time.Duration { return orDur(c.BackoffMax, time.Minute) }

func orDur(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// Stat is what the consumers of a source did in one minute, for the signals: the messages passed over as problems by dataset, the connections that failed, the
// lag of each dataset at the last look in the minute and the longest a message waited in its topic before it was read.
type Stat struct {
	Source          string
	Minute          time.Time
	Problems        map[string]int
	ConnectFailures int
	Lag             map[string]int64
	ReadDelay       time.Duration
}

// Manager keeps the consumers: one for each source it is given, restarted when the part of the definition it reads by changes and ended when the source is
// gone. It is safe for use from several goroutines.
type Manager struct {
	cfg     Config
	mu      sync.Mutex
	running map[string]*entry
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

type entry struct {
	print  [32]byte
	c      *consumer
	cancel context.CancelFunc
	done   chan struct{}
}

// New makes a Manager; Start starts it.
func New(cfg Config) *Manager {
	if cfg.Clock == nil {
		cfg.Clock = kernel.SystemClock{}
	}
	return &Manager{cfg: cfg, running: map[string]*entry{}}
}

// Start begins to look at the definitions and to keep the consumers, until ctx ends or Close is called. It returns at once.
func (m *Manager) Start(ctx context.Context) {
	ctx, m.cancel = context.WithCancel(ctx)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		t := time.NewTicker(m.cfg.reconcile())
		defer t.Stop()
		for {
			m.Reconcile(ctx)
			select {
			case <-ctx.Done():
				m.stopAll()
				m.tellStats(true)
				return
			case <-t.C:
				m.tellStats(false)
			}
		}
	}()
}

// Close ends the consumers (each leaves its group and commits nothing more) and waits for them.
func (m *Manager) Close() {
	if m.cancel != nil {
		m.cancel()
	}
	m.wg.Wait()
	m.stopAll()
}

// Reconcile makes the consumers the ones the definitions ask for: it starts one for a source that has none, restarts one whose definition changed or that
// ended, and ends one whose source is not asked for any more.
func (m *Manager) Reconcile(ctx context.Context) {
	want, err := m.cfg.Sources(ctx)
	if err != nil {
		if m.cfg.Log != nil && ctx.Err() == nil {
			m.cfg.Log.Warn("kafka: the definitions could not be read; the consumers go on as they are", slog.String("code", string(kernel.CodeOf(err))))
		}
		return
	}
	asked := map[string]ingest.Source{}
	for _, s := range want {
		if s.Adapter == ingest.AdapterKafka && s.Kafka != nil && !s.Disabled {
			asked[s.ID] = s
		}
	}
	// a consumer that is replaced leaves its group before the new one joins it
	for _, e := range m.takeStale(asked) {
		e.cancel()
		<-e.done
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, src := range asked {
		if _, ok := m.running[id]; !ok && ctx.Err() == nil {
			m.startLocked(ctx, id, src)
		}
	}
}

// takeStale takes out the consumers that the definitions do not ask for as they are: the source is gone or changed, or the consumer ended.
func (m *Manager) takeStale(asked map[string]ingest.Source) []*entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	var stale []*entry
	for id, e := range m.running {
		if src, ok := asked[id]; ok && e.print == printOf(src) && !isDone(e.done) {
			continue
		}
		stale = append(stale, e)
		delete(m.running, id)
	}
	return stale
}

func (m *Manager) startLocked(ctx context.Context, id string, src ingest.Source) {
	cctx, cancel := context.WithCancel(ctx)
	e := &entry{print: printOf(src), c: newConsumer(m.cfg, src), cancel: cancel, done: make(chan struct{})}
	m.running[id] = e
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer close(e.done)
		e.c.run(cctx)
	}()
}

func (m *Manager) stopAll() {
	m.mu.Lock()
	es := make([]*entry, 0, len(m.running))
	for id, e := range m.running {
		es = append(es, e)
		delete(m.running, id)
	}
	m.mu.Unlock()
	for _, e := range es {
		e.cancel()
		<-e.done
	}
}

func isDone(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// printOf is what a consumer is made by: the part of the definition that decides which messages it reads and how it signs in. A change of the columns of a
// dataset is not one of them (the stream reads the definition of the dataset itself).
func printOf(s ingest.Source) [32]byte {
	type topic struct{ Dataset, Topic string }
	var topics []topic
	for t, d := range s.KafkaDatasets() {
		topics = append(topics, topic{d.ID, t})
	}
	sort.Slice(topics, func(i, j int) bool { return topics[i].Topic < topics[j].Topic })
	b, _ := json.Marshal(struct {
		Kafka  *ingest.Kafka
		Topics []topic
	}{s.Kafka, topics})
	return sha256.Sum256(b)
}

// Status is the consumer of a source as it is now; false for a source that has none.
func (m *Manager) Status(source string) (ingest.KafkaStatus, bool) {
	m.mu.Lock()
	e := m.running[source]
	m.mu.Unlock()
	if e == nil {
		return ingest.KafkaStatus{}, false
	}
	return e.c.status(), true
}

// Sources are the ids of the sources that have a consumer.
func (m *Manager) Sources() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.running))
	for id := range m.running {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (m *Manager) tellStats(all bool) {
	if m.cfg.Stat == nil {
		return
	}
	m.mu.Lock()
	es := make([]*entry, 0, len(m.running))
	for _, e := range m.running {
		es = append(es, e)
	}
	m.mu.Unlock()
	now := m.cfg.Clock.Now()
	for _, e := range es {
		for _, st := range e.c.takeStats(now, all) {
			m.cfg.Stat(st)
		}
	}
}
