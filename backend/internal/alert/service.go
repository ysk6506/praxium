package alert

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// RuleSource gives the rules of the definitions (the items of the kind alert_rule of the head). One that cannot be read is left out by the source and said in
// its log: the check of a change refuses such a document.
type RuleSource interface {
	Defined(ctx context.Context) ([]Rule, error)
}

// Config is what a Service is made of.
type Config struct {
	Store Store
	// Health is where the transitions are read from (observe.Store).
	Health Health
	// Rules is the rules of the definitions; nil leaves the rules the product brings alone.
	Rules RuleSource
	// Routes says which routes have a place to hand over to; nil means none (no webhook is made, the stream still tells).
	Routes Routes
	// Sender hands messages over; nil means none.
	Sender Sender
	// Publisher is told the change of an issue once it is kept; nil tells nobody.
	Publisher Publisher
	Clock     kernel.Clock
	Log       *slog.Logger
	// Every is how often the work runs without being asked to; zero is DefaultEvery.
	Every time.Duration
	// BeatEvery is how often a heartbeat is sent; zero is DefaultBeatEvery.
	BeatEvery time.Duration
}

// DefaultEvery is how often the alerts read the transitions and hand over what is due, when nothing wakes them (an assumption).
const DefaultEvery = 5 * time.Second

type nopPublisher struct{}

func (nopPublisher) Publish(Notice) {}

// Service is the alerts of the product: the engine that reads the transitions, the hand-over, the heartbeat, and the reads and acts of the routes. It is
// safe for concurrent use.
type Service struct {
	st        Store
	eng       *Engine
	disp      *dispatcher
	rules     RuleSource
	routes    Routes
	sender    Sender
	clock     kernel.Clock
	log       *slog.Logger
	every     time.Duration
	beatEvery time.Duration
	wake      chan struct{}

	mu       sync.Mutex
	stepMu   sync.Mutex
	engineAt time.Time
	engineEr string
	lastBeat time.Time
	started  time.Time
}

// New makes the service.
func New(cfg Config) *Service {
	if cfg.Clock == nil {
		cfg.Clock = kernel.SystemClock{}
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Publisher == nil {
		cfg.Publisher = nopPublisher{}
	}
	if cfg.Every <= 0 {
		cfg.Every = DefaultEvery
	}
	if cfg.BeatEvery <= 0 {
		cfg.BeatEvery = DefaultBeatEvery
	}
	s := &Service{st: cfg.Store, rules: cfg.Rules, routes: cfg.Routes, sender: cfg.Sender, clock: cfg.Clock, log: cfg.Log, every: cfg.Every, beatEvery: cfg.BeatEvery,
		wake: make(chan struct{}, 1), started: cfg.Clock.Now().UTC()}
	s.eng = &Engine{st: cfg.Store, src: cfg.Health, rules: s.Rules, routes: cfg.Routes, pub: cfg.Publisher, clock: cfg.Clock, log: cfg.Log}
	s.disp = &dispatcher{st: cfg.Store, sender: cfg.Sender, clock: cfg.Clock, log: cfg.Log}
	return s
}

// Rules gives the rules in force: the ones the product brings, with the rules of the definitions over them.
func (s *Service) Rules(ctx context.Context) ([]Rule, error) {
	var defined []Rule
	if s.rules != nil {
		var err error
		if defined, err = s.rules.Defined(ctx); err != nil {
			return nil, err
		}
	}
	return Merge(Builtin(), defined), nil
}

// Wake asks the work to run now. It is what core.observe's OnTransition calls; the transitions are read from the cursor whether it is called or not.
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Step reads the transitions after the cursor and hands over what is due, once. It says how many transitions it did.
func (s *Service) Step(ctx context.Context) (int, error) {
	s.stepMu.Lock()
	defer s.stepMu.Unlock()
	n, err := s.eng.Process(ctx)
	s.mu.Lock()
	if err != nil {
		s.engineEr = ReasonStoreUnavailable
	} else {
		s.engineAt, s.engineEr = s.clock.Now().UTC(), ""
	}
	s.mu.Unlock()
	if err != nil {
		return n, err
	}
	_, err = s.disp.run(ctx)
	return n, err
}

// Beat sends one heartbeat to every route now, with the status the engine is in.
func (s *Service) Beat(ctx context.Context) {
	status, reason := s.health()
	s.beat(ctx, status, reason)
}

// health says whether the way alerts go is well: the work ran through lately and the store answered the last time.
func (s *Service) health() (status, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now().UTC()
	switch {
	case s.engineEr != "":
		return BeatDegraded, s.engineEr
	case s.engineAt.IsZero() && now.Sub(s.started) > 3*s.beatEvery, !s.engineAt.IsZero() && now.Sub(s.engineAt) > 3*s.beatEvery:
		return BeatDegraded, ReasonEngineStalled
	}
	return BeatOK, ""
}

// Run does the work until the context ends: the transitions are read and the hand-over is made every Every and whenever Wake is called, and a heartbeat is
// sent every BeatEvery. A failure of one round is said in the log and the next one tries again.
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.Beat(ctx)
		t := time.NewTicker(s.beatEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.Beat(ctx)
			}
		}
	}()
	t := time.NewTicker(s.every)
	defer t.Stop()
loop:
	for {
		if _, err := s.Step(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("the alerts could not be worked through", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			break loop
		case <-t.C:
		case <-s.wake:
		}
	}
	wg.Wait()
}
